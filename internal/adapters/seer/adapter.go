package seer

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"sync"
	"time"

	"smartfactory/pkg/adaptersdk"
	"smartfactory/pkg/canonical"
)

const (
	// DefaultPollInterval defines the periodic status polling cadence (200 ms = 5 Hz).
	DefaultPollInterval = 200 * time.Millisecond
	// DefaultStaleAfter defines the silence duration after which telemetry is flagged Stale=true.
	DefaultStaleAfter = 2 * time.Second

	// velocityZeroEps is the max speed magnitude (m/s or rad/s) considered stationary.
	velocityZeroEps = 1e-3
)

var (
	// ErrDuplicateCommand is returned when a previously processed commandId is re-submitted.
	ErrDuplicateCommand = errors.New("seer: duplicate commandId already processed")
	// ErrCommandDeliveryUnknown indicates the adapter crashed, timed out, or lost TCP
	// after write-ahead recording a motion commandId and before receiving the robot's reply.
	// Operators/core must inspect robot task status (1110) rather than resending the same commandId.
	ErrCommandDeliveryUnknown = errors.New("seer: command delivery to robot uncertain (UNKNOWN)")
)

// AdapterConfig configures one SEER AMR canonical adapter instance.
type AdapterConfig struct {
	Ref          canonical.DeviceRef
	PollInterval time.Duration // Default: DefaultPollInterval (200 ms = 5 Hz)
	StaleAfter   time.Duration // Default: DefaultStaleAfter (2000 ms)
}

// Adapter bridges one SEER/RBK AMR controller to adaptersdk.Adapter.
//
// Safety notice: SEER command 6004 (soft_emc) is a software E-Stop latch in the
// robot controller ONLY — it is NOT a safety-rated (SIL/PLe) hardware emergency stop.
// Hardware E-Stop release is never assumed and is always verified via 1012 (ReqEmergency).
type Adapter struct {
	cfg      AdapterConfig
	client   Transport
	bindings StationResolver
	state    *StateStore
	log      *slog.Logger
	now      func() time.Time

	mu           sync.Mutex
	hasSnap      bool
	snap         StatusAll1
	lastPollOK   time.Time
	wasConnected bool
	lastTask     TaskStatusResp
	hasTask      bool
	presenceCb   func(bool)
}

var (
	_ adaptersdk.Adapter         = (*Adapter)(nil)
	_ adaptersdk.PresenceSource  = (*Adapter)(nil)
	_ adaptersdk.PriorityAdapter = (*Adapter)(nil)
)

// NewAdapter validates dependencies and wires a SEER AMR adapter.
// Note: state must be opened via OpenStateStore (which defaults to fail-safe latched on missing/corrupt files).
func NewAdapter(cfg AdapterConfig, client Transport, bindings StationResolver, state *StateStore, log *slog.Logger) (*Adapter, error) {
	if err := cfg.Ref.Validate(); err != nil {
		return nil, err
	}
	if client == nil {
		return nil, errors.New("seer: transport client is required")
	}
	if bindings == nil {
		return nil, errors.New("seer: bindings resolver is required")
	}
	if state == nil {
		return nil, errors.New("seer: state store is required")
	}
	if cfg.PollInterval <= 0 {
		cfg.PollInterval = DefaultPollInterval
	}
	if cfg.StaleAfter <= 0 {
		cfg.StaleAfter = DefaultStaleAfter
	}
	if log == nil {
		log = slog.Default()
	}
	a := &Adapter{
		cfg:      cfg,
		client:   client,
		bindings: bindings,
		state:    state,
		log:      log.With("device", cfg.Ref.ID),
		now:      time.Now,
	}
	client.OnOnlineChange(a.handleOnlineChange)
	return a, nil
}

// Ref implements adaptersdk.Adapter.
func (a *Adapter) Ref() canonical.DeviceRef { return a.cfg.Ref }

// PriorityControl implements adaptersdk.PriorityAdapter so Runner isolates normal
// commands from priority ESTOP/STOP/CANCEL/PAUSE commands.
func (a *Adapter) PriorityControl() bool { return true }

// Online implements adaptersdk.PresenceSource.
func (a *Adapter) Online() bool { return a.client.IsConnected() }

// OnPresenceChange implements adaptersdk.PresenceSource.
func (a *Adapter) OnPresenceChange(fn func(online bool)) {
	a.mu.Lock()
	a.presenceCb = fn
	a.mu.Unlock()
}

func (a *Adapter) handleOnlineChange(online bool) {
	a.mu.Lock()
	cb := a.presenceCb
	if !online {
		a.wasConnected = false
	}
	a.mu.Unlock()
	if cb != nil {
		cb(online)
	}
}

// Connect performs an initial connection attempt (non-fatal if robot is currently offline),
// synchronizes robot task status (1110) without auto-resending motion, and starts the
// periodic polling loop (at cfg.PollInterval, default 200 ms = 5 Hz).
func (a *Adapter) Connect(ctx context.Context) error {
	if err := a.client.Connect(ctx); err != nil {
		a.log.Warn("initial SEER connect failed; will retry with backoff", "err", err)
	} else {
		a.syncOnConnect(ctx)
	}
	go a.pollLoop(ctx)
	return nil
}

func (a *Adapter) pollLoop(ctx context.Context) {
	ticker := time.NewTicker(a.cfg.PollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			a.PollOnce(ctx)
		}
	}
}

// PollOnce runs one status poll cycle (StatusAll1 = 1100). On reconnect transitions it
// queries TaskStatus (1110) first and never auto-resends prior motion commands.
func (a *Adapter) PollOnce(ctx context.Context) {
	a.mu.Lock()
	wasConn := a.wasConnected
	a.mu.Unlock()

	if !wasConn {
		// On reconnect (or initial recovery): read 1110 TaskStatus FIRST, never auto-resend motion,
		// and preserve soft E-Stop latch if active.
		a.syncOnConnect(ctx)
		return
	}

	st, err := a.client.StatusAll1(ctx)
	if err != nil {
		if !errors.Is(err, ErrBackoffWait) {
			a.log.Warn("SEER status poll failed", "err", err)
		}
		if !a.client.IsConnected() {
			a.mu.Lock()
			a.wasConnected = false
			a.mu.Unlock()
		}
		return
	}
	a.recordStatus(st)

	// If an unresolved UNKNOWN command exists, query 1110 (TaskStatus) to reconcile.
	if _, hasUnk := a.state.PendingUnknown(); hasUnk {
		if ts, err := a.client.TaskStatus(ctx); err == nil {
			a.mu.Lock()
			a.lastTask = ts
			a.hasTask = true
			a.mu.Unlock()
			a.reconcileUnknown(ts, st)
		}
	}
}

func (a *Adapter) syncOnConnect(ctx context.Context) {
	// 1. Read robot task status (1110) FIRST on (re)connect; NEVER auto-resend motion.
	ts, err := a.client.TaskStatus(ctx)
	if err != nil {
		if !errors.Is(err, ErrBackoffWait) {
			a.log.Warn("SEER reconnect TaskStatus(1110) failed", "err", err)
		}
		return
	}
	st, err := a.client.StatusAll1(ctx)
	if err != nil {
		a.log.Warn("SEER reconnect StatusAll1(1100) failed", "err", err)
		return
	}
	a.mu.Lock()
	a.lastTask = ts
	a.hasTask = true
	a.snap = st
	a.hasSnap = true
	a.lastPollOK = a.now()
	a.wasConnected = true
	a.mu.Unlock()

	// Reconcile any unresolved write-ahead UNKNOWN command against 1110 before allowing new MOVE.
	a.reconcileUnknown(ts, st)

	// 2. Reconnect is strictly read-only: NEVER auto-issue motion or control commands when
	//    reconnecting to a running robot. Soft E-Stop latch remains latched in the adapter
	//    (blocking new MOVE commands until explicit RESUME) and Snapshot() reports Stopped=false
	//    honestly if the robot is currently moving.
	if a.state.SoftEStopLatched() {
		a.log.Warn("SEER connected while software E-Stop is latched (NOT safety-rated hardware E-Stop); no command auto-issued, awaiting explicit RESUME")
	}
}

// reconcileUnknown cross-checks any unresolved OutcomeUnknown command against live 1110 TaskStatus.
// Only when 1110 positively confirms the robot is actively executing that exact target station
// does it promote UNKNOWN -> ACCEPTED. Otherwise UNKNOWN remains active, blocking all new MOVE
// commands and surfacing a COMMAND_DELIVERY_UNKNOWN alert to Core until explicitly reconciled.
func (a *Adapter) reconcileUnknown(ts TaskStatusResp, st StatusAll1) {
	unk, hasUnk := a.state.PendingUnknown()
	if !hasUnk {
		return
	}
	matches1110 := ts.HasActiveTask() && unk.TargetStation != "" && ts.Package.TargetName == unk.TargetStation
	matches1100 := isTaskBusy(st.TaskStatus) && unk.TargetStation != "" && st.TargetID == unk.TargetStation
	if matches1110 || matches1100 {
		if err := a.state.SetCommandOutcome(unk.CommandID, OutcomeAccepted); err != nil {
			a.log.Error("failed to promote reconciled UNKNOWN commandId", "commandId", unk.CommandID, "err", err)
			return
		}
		a.log.Info("reconciled UNKNOWN commandId via 1110 TaskStatus: robot is executing target station",
			"commandId", unk.CommandID, "targetStation", unk.TargetStation, "taskStatus", st.TaskStatus)
		return
	}
	a.log.Warn("unresolved UNKNOWN command remains after 1110 check; blocking new MOVE and alerting Core",
		"commandId", unk.CommandID,
		"targetStation", unk.TargetStation,
		"robotTaskStatus", st.TaskStatus,
		"robotTarget", ts.Package.TargetName,
	)
}

func (a *Adapter) recordStatus(st StatusAll1) {
	a.mu.Lock()
	a.snap = st
	a.hasSnap = true
	a.lastPollOK = a.now()
	a.wasConnected = true
	a.mu.Unlock()
}

// EmergencyStop implements adaptersdk.Adapter.
// Persists the software E-Stop latch atomically (with fsync) and sends SEER 6004(true)
// + 2000(StopRobot) on priority channels.
// NOTE: This triggers controller software E-Stop (soft_emc), NOT a safety-rated SIL/PLe hardware stop.
func (a *Adapter) EmergencyStop() error {
	a.log.Warn("triggering SEER software E-Stop (6004 soft_emc + 2000 stop) — NOT a safety-rated hardware E-Stop")
	persistErr := a.state.SetSoftEStopLatched(true)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	var softErr, stopErr error
	if a.client.IsConnected() {
		softErr = a.client.SoftEmergency(ctx, true)
		stopErr = a.client.StopRobot(ctx)
		if st, err := a.client.StatusAll1(ctx); err == nil {
			a.recordStatus(st)
		}
	}
	return errors.Join(persistErr, softErr, stopErr)
}

// Execute implements adaptersdk.Adapter for canonical commands (MOVE, PAUSE, RESUME, CANCEL, STOP).
func (a *Adapter) Execute(ctx context.Context, cmd canonical.Command) error {
	switch cmd.Type {
	case canonical.CmdResume:
		return a.execResume(ctx)
	case canonical.CmdStop:
		return a.execStop(ctx)
	case canonical.CmdCancel:
		return a.execCancel(ctx)
	case canonical.CmdPause:
		return a.execPause(ctx)
	case canonical.CmdMove:
		return a.execMove(ctx, cmd)
	default:
		return fmt.Errorf("seer: unsupported command type %s", cmd.Type)
	}
}

func (a *Adapter) execStop(ctx context.Context) error {
	if !a.client.IsConnected() {
		return ErrDisconnected
	}
	if err := a.client.StopRobot(ctx); err != nil {
		return err
	}
	if err := a.state.ResolveAllUnknown(OutcomeReconciled); err != nil {
		a.log.Error("failed to mark UNKNOWN commands reconciled after STOP", "err", err)
	}
	if st, err := a.client.StatusAll1(ctx); err == nil {
		a.recordStatus(st)
	}
	return nil
}

func (a *Adapter) execCancel(ctx context.Context) error {
	if !a.client.IsConnected() {
		return ErrDisconnected
	}
	if err := a.client.CancelNavigation(ctx); err != nil {
		return err
	}
	if err := a.state.ResolveAllUnknown(OutcomeReconciled); err != nil {
		a.log.Error("failed to mark UNKNOWN commands reconciled after CANCEL", "err", err)
	}
	if st, err := a.client.StatusAll1(ctx); err == nil {
		a.recordStatus(st)
	}
	return nil
}

func (a *Adapter) execPause(ctx context.Context) error {
	if a.state.SoftEStopLatched() {
		return errors.New("seer: device latched in software E-Stop; send RESUME")
	}
	if !a.client.IsConnected() {
		return ErrDisconnected
	}
	// Check latest known task status (avoid stalling on ChanStatus if status poll is slow).
	a.mu.Lock()
	hasSnap, snap := a.hasSnap, a.snap
	a.mu.Unlock()
	if !hasSnap || snap.TaskStatus != TaskStatusRunning {
		// Verify via quick fresh read only if we didn't already know it's running.
		st, err := a.client.StatusAll1(ctx)
		if err != nil {
			return err
		}
		a.recordStatus(st)
		if st.TaskStatus != TaskStatusRunning {
			return errors.New("seer: no active navigation task to pause")
		}
	}
	if err := a.client.PauseNavigation(ctx); err != nil {
		return err
	}
	if st, err := a.client.StatusAll1(ctx); err == nil {
		a.recordStatus(st)
	}
	return nil
}

func (a *Adapter) execResume(ctx context.Context) error {
	if !a.client.IsConnected() {
		return ErrDisconnected
	}
	a.mu.Lock()
	snapSoft := a.hasSnap && a.snap.SoftEmc
	a.mu.Unlock()

	if a.state.SoftEStopLatched() || snapSoft {
		// Release ONLY software E-Stop (6004 false), then explicitly query 1012 (ReqEmergency)
		// and NEVER assume hardware E-Stop has been cleared!
		if err := a.client.SoftEmergency(ctx, false); err != nil {
			return err
		}
		em, err := a.client.EmergencyStatus(ctx)
		if err != nil {
			return fmt.Errorf("seer: verify emergency status (1012) after soft E-Stop release: %w", err)
		}
		if em.HardwareEStopActive() {
			return fmt.Errorf("seer: hardware emergency stop still active (1012: emergency=%v driver_emc=%v); clear physical E-Stop before RESUME", em.Emergency, em.DriverEmc)
		}
		if em.SoftEmc {
			return errors.New("seer: robot soft_emc remained active after 6004(false)")
		}
		if err := a.state.SetSoftEStopLatched(false); err != nil {
			return fmt.Errorf("seer: persist E-Stop clear: %w", err)
		}
		if st, err := a.client.StatusAll1(ctx); err == nil {
			a.recordStatus(st)
		}
		return nil
	}

	// Not in E-Stop: check if a paused navigation task can be resumed (3002).
	st, err := a.client.StatusAll1(ctx)
	if err != nil {
		return err
	}
	a.recordStatus(st)
	if st.TaskStatus != TaskStatusSuspended {
		return errors.New("seer: robot is neither in E-Stop nor paused")
	}
	if err := a.client.ResumeNavigation(ctx); err != nil {
		return err
	}
	if st2, err := a.client.StatusAll1(ctx); err == nil {
		a.recordStatus(st2)
	}
	return nil
}

func (a *Adapter) execMove(ctx context.Context, cmd canonical.Command) error {
	if a.state.SoftEStopLatched() {
		return errors.New("seer: device latched in software E-Stop; send RESUME")
	}
	locID, ok := cmd.String("locationId")
	if !ok {
		return errors.New("seer: MOVE requires locationId")
	}
	stationID, err := a.bindings.Resolve(locID)
	if err != nil {
		return err
	}
	if !a.client.IsConnected() {
		return ErrDisconnected
	}

	// Always read live robot task + status BEFORE deciding to issue or skip a move.
	ts, err := a.client.TaskStatus(ctx)
	if err != nil {
		return fmt.Errorf("seer: read task status (1110) before MOVE: %w", err)
	}
	st, err := a.client.StatusAll1(ctx)
	if err != nil {
		return fmt.Errorf("seer: read status (1100) before MOVE: %w", err)
	}
	a.mu.Lock()
	a.lastTask = ts
	a.hasTask = true
	a.mu.Unlock()
	a.recordStatus(st)

	// Reconcile any unresolved UNKNOWN command against 1110 before checking duplicates or new MOVE.
	a.reconcileUnknown(ts, st)

	// Durable idempotency check BEFORE sending motion: never create a second mission.
	if prev, dup := a.state.HasCommand(cmd.CommandID); dup {
		if prev.Outcome == OutcomeUnknown {
			return fmt.Errorf("%w: %w: %s (target=%s, robotTaskStatus=%d)",
				ErrCommandDeliveryUnknown, ErrDuplicateCommand, prev.CommandID, prev.TargetStation, st.TaskStatus)
		}
		return fmt.Errorf("%w: %s (outcome=%s, target=%s, robotTaskStatus=%d)",
			ErrDuplicateCommand, prev.CommandID, prev.Outcome, prev.TargetStation, st.TaskStatus)
	}

	// Safety gate: while ANY unresolved UNKNOWN command exists, reject ALL new MOVE commands!
	if unk, hasUnk := a.state.PendingUnknown(); hasUnk {
		return fmt.Errorf("%w: unresolved prior command %s (target=%s, robotTaskStatus=%d, robotTarget=%q); reconcile via 1110 or send explicit CANCEL/STOP before new MOVE",
			ErrCommandDeliveryUnknown, unk.CommandID, unk.TargetStation, st.TaskStatus, ts.Package.TargetName)
	}

	// Verify hardware & software E-Stop flags via 1012 before dispatching motion.
	em, err := a.client.EmergencyStatus(ctx)
	if err != nil {
		return fmt.Errorf("seer: read emergency status (1012) before MOVE: %w", err)
	}
	if em.HardwareEStopActive() || em.SoftEmc {
		return fmt.Errorf("seer: robot emergency stop active (emergency=%v driver_emc=%v soft_emc=%v)", em.Emergency, em.DriverEmc, em.SoftEmc)
	}
	if ts.HasActiveTask() || isTaskBusy(st.TaskStatus) {
		return fmt.Errorf("seer: robot already has active task (task_status=%d target=%q)", st.TaskStatus, st.TargetID)
	}

	// Write-ahead persistence BEFORE sending 3051: records OutcomeUnknown with fsync so a
	// crash/disconnect mid-dispatch never causes a blind duplicate retry after restart.
	if err := a.state.RecordPending(cmd.CommandID, string(cmd.Type), stationID); err != nil {
		return fmt.Errorf("seer: persist pending commandId before MOVE: %w", err)
	}

	if err := a.client.PureFixedPath(ctx, "SELF_POSITION", stationID); err != nil {
		var robotErr *RobotError
		if errors.As(err, &robotErr) {
			// Robot explicitly rejected the request -> delivery outcome is known (REJECTED).
			if setErr := a.state.SetCommandOutcome(cmd.CommandID, OutcomeRejected); setErr != nil {
				a.log.Error("failed to mark rejected commandId", "commandId", cmd.CommandID, "err", setErr)
			}
			return err
		}
		// Transport error/timeout/disconnect -> leave persisted state as OutcomeUnknown!
		return fmt.Errorf("%w: %v", ErrCommandDeliveryUnknown, err)
	}
	if err := a.state.SetCommandOutcome(cmd.CommandID, OutcomeAccepted); err != nil {
		a.log.Error("failed to mark accepted commandId", "commandId", cmd.CommandID, "err", err)
	}
	if st2, err := a.client.StatusAll1(ctx); err == nil {
		a.recordStatus(st2)
	}
	return nil
}

// Snapshot implements adaptersdk.Adapter.
// Reports robot-local coordinates in millimeters (meters * 1000) without calling spatial-engine.
// Stopped is true ONLY when connected, fresh (not stale), robot reports is_stop==true, AND velocity is zero.
func (a *Adapter) Snapshot() canonical.Telemetry {
	connected := a.client.IsConnected()
	latched := a.state.SoftEStopLatched()
	_, hasUnresolvedUnknown := a.state.PendingUnknown()

	a.mu.Lock()
	hasSnap, snap, lastPoll := a.hasSnap, a.snap, a.lastPollOK
	a.mu.Unlock()

	now := a.now()
	stale := hasSnap && now.Sub(lastPoll) > a.cfg.StaleAfter

	t := canonical.Telemetry{
		DeviceID: a.cfg.Ref.ID,
	}
	if hasSnap {
		t.XMM = MetersToMM(snap.X)
		t.YMM = MetersToMM(snap.Y)
		t.HeadingDeg = RadToDeg(snap.Angle)
		t.Battery = BatteryToPercent(snap.BatteryLevel)
		t.Lifted = snap.JackIsFull
		t.JobState = taskStatusLabel(snap.TaskStatus)
		if snap.CurrentStation != "" {
			if loc, ok := a.bindings.LocationForStation(snap.CurrentStation); ok {
				t.CurrentLocation = loc
			} else {
				t.CurrentLocation = snap.CurrentStation
			}
		}
	}

	// Strict Stopped rule: ONLY true when connected, fresh, robot reports is_stop=true AND speed==0.
	confirmedStopped := connected && hasSnap && !stale && snap.IsStop && isZeroVelocity(snap)
	t.Stopped = confirmedStopped
	if stale {
		t.Stale = true
	}

	switch {
	case !connected:
		t.Stopped = false
		if latched {
			t.Status = canonical.StatusEStop
		} else {
			t.Status = canonical.StatusError
		}
		t.ErrorCode = "ROBOT_DISCONNECTED"
	case !hasSnap:
		t.Stopped = false
		if latched {
			t.Status = canonical.StatusEStop
		} else {
			t.Status = canonical.StatusError
		}
		t.ErrorCode = "ROBOT_NO_SNAPSHOT"
	case stale:
		t.Stale = true
		t.Stopped = false
		t.Status = canonical.StatusError
		t.ErrorCode = "TELEMETRY_STALE"
	case latched || snap.Emergency || snap.DriverEmc || snap.SoftEmc:
		t.Status = canonical.StatusEStop
		if snap.Emergency || snap.DriverEmc {
			t.ErrorCode = "HARDWARE_ESTOP"
		} else {
			t.ErrorCode = "SOFT_ESTOP"
		}
	case len(snap.Fatals) > 0 || len(snap.Errors) > 0:
		t.Status = canonical.StatusError
		t.ErrorCode = snap.FirstAlarmCode()
		if t.ErrorCode == "" {
			t.ErrorCode = "ROBOT_ALARM"
		}
	case snap.TaskStatus == TaskStatusFailed:
		t.Status = canonical.StatusError
		t.ErrorCode = "NAV_TASK_FAILED"
	case snap.Blocked:
		t.Status = canonical.StatusError
		t.ErrorCode = "ROBOT_BLOCKED"
	case hasUnresolvedUnknown:
		t.Status = canonical.StatusError
		t.ErrorCode = "COMMAND_DELIVERY_UNKNOWN"
		t.JobState = "UNKNOWN"
	case isTaskBusy(snap.TaskStatus) || !isZeroVelocity(snap):
		t.Status = canonical.StatusBusy
	default:
		t.Status = canonical.StatusIdle
	}
	return t
}

// Close closes the underlying SEER TCP client.
func (a *Adapter) Close() error { return a.client.Close() }

func isZeroVelocity(s StatusAll1) bool {
	return math.Abs(s.VX) <= velocityZeroEps &&
		math.Abs(s.VY) <= velocityZeroEps &&
		math.Abs(s.W) <= velocityZeroEps
}

func isTaskBusy(taskStatus int) bool {
	return taskStatus == TaskStatusWaiting || taskStatus == TaskStatusRunning || taskStatus == TaskStatusSuspended
}

func taskStatusLabel(taskStatus int) string {
	switch taskStatus {
	case TaskStatusWaiting:
		return "WAITING"
	case TaskStatusRunning:
		return "RUNNING"
	case TaskStatusSuspended:
		return "PAUSED"
	case TaskStatusCompleted:
		return "COMPLETED"
	case TaskStatusFailed:
		return "FAILED"
	case TaskStatusCanceled:
		return "CANCELED"
	default:
		return "IDLE"
	}
}
