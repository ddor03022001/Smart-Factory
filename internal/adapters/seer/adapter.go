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
	// DefaultEmergencyPollInterval defines the slow periodic 1012 (ReqEmergency) read cadence
	// even when 1100 reports no emergency flag (1 s = 1 Hz).
	DefaultEmergencyPollInterval = 1 * time.Second
	// DefaultStaleAfter defines the silence duration after which telemetry is flagged Stale=true.
	DefaultStaleAfter = 2 * time.Second

	// velocityZeroEps is the max speed magnitude (m/s or rad/s) considered stationary.
	velocityZeroEps = 1e-3

	// maxTaskCleanupReads bounds immediate 1110/1100 re-reads after sending 3003 to resolve a mismatch.
	maxTaskCleanupReads = 5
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
	Ref                   canonical.DeviceRef
	PollInterval          time.Duration // Default: DefaultPollInterval (200 ms = 5 Hz)
	EmergencyPollInterval time.Duration // Default: DefaultEmergencyPollInterval (1000 ms = 1 Hz)
	StaleAfter            time.Duration // Default: DefaultStaleAfter (2000 ms)
}

// Adapter bridges one SEER/RBK AMR controller to adaptersdk.Adapter.
//
// Safety notice: SEER command 6004 (soft_emc) is a software E-Stop latch in the
// robot controller ONLY — it is NOT a safety-rated (SIL/PLe) hardware emergency stop.
// Hardware E-Stop release is never assumed and is always verified via 1012 (ReqEmergency).
type Adapter struct {
	cfg         AdapterConfig
	client      Transport
	bindings    StationResolver
	state       *StateStore
	log         *slog.Logger
	now         func() time.Time
	closeCtx    context.Context
	closeCancel context.CancelFunc
	bgWg        sync.WaitGroup

	mu             sync.Mutex
	hasSnap        bool
	snap           StatusAll1
	lastPollOK     time.Time
	hasEm          bool
	emValid        bool
	em             EmergencyResp
	lastEmOK       time.Time
	lastEmAttempt  time.Time
	hwEStopActive  bool
	wasConnected   bool
	hasOnlineState bool
	lastOnline     bool
	lastTask       TaskStatusResp
	hasTask        bool
	presenceCb     func(bool)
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
	if cfg.EmergencyPollInterval <= 0 {
		cfg.EmergencyPollInterval = DefaultEmergencyPollInterval
	}
	if cfg.StaleAfter <= 0 {
		cfg.StaleAfter = DefaultStaleAfter
	}
	if log == nil {
		log = slog.Default()
	}
	closeCtx, closeCancel := context.WithCancel(context.Background())
	a := &Adapter{
		cfg:         cfg,
		client:      client,
		bindings:    bindings,
		state:       state,
		log:         log.With("device", cfg.Ref.ID),
		now:         time.Now,
		closeCtx:    closeCtx,
		closeCancel: closeCancel,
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
	changed := !a.hasOnlineState || a.lastOnline != online
	hadState := a.hasOnlineState
	prevOnline := a.lastOnline
	a.hasOnlineState = true
	a.lastOnline = online
	if !online {
		a.wasConnected = false
	}
	a.mu.Unlock()

	if changed {
		state := "offline"
		if online {
			state = "online"
		}
		if hadState {
			a.log.Info("SEER robot connection state changed", "state", state, "previousOnline", prevOnline)
		} else {
			a.log.Info("SEER robot connection state changed", "state", state)
		}
	}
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

	// Read 1012 (ReqEmergency) whenever:
	//  - emergency status is unknown/failed/expired, OR
	//  - any E-Stop flag is active on 1100 or adapter latch (keeps 1100+1012 atomic -> zero flicker), OR
	//  - the slow periodic interval (~1 s) has elapsed even when 1100 reports nothing.
	now := a.now()
	latched := a.state.SoftEStopLatched()
	a.mu.Lock()
	emFresh := a.hasEm && a.emValid && now.Sub(a.lastEmOK) <= a.emergencyStaleAfter()
	needEm := !emFresh || st.Emergency || st.DriverEmc || latched || a.lastEmAttempt.IsZero() || now.Sub(a.lastEmAttempt) >= a.cfg.EmergencyPollInterval
	a.mu.Unlock()

	if needEm {
		em, emErr := a.client.EmergencyStatus(ctx)
		if emErr != nil && !errors.Is(emErr, ErrBackoffWait) {
			a.log.Warn("SEER emergency status (1012) poll failed", "err", emErr)
		}
		a.recordStatusAndEmergency(st, em, emErr)
		a.observeHardwareEStop(ctx, st, true, em, emErr == nil)
	} else {
		a.recordStatus(st)
		if st.DriverEmc {
			a.observeHardwareEStop(ctx, st, true, EmergencyResp{}, false)
		}
	}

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
	// 1. Read robot task status (1110), full status (1100), and emergency breakdown (1012)
	//    on (re)connect; NEVER auto-resend motion.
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
	em, emErr := a.client.EmergencyStatus(ctx)
	if emErr != nil {
		a.log.Warn("SEER reconnect EmergencyStatus(1012) failed", "err", emErr)
	}

	now := a.now()
	a.mu.Lock()
	a.lastTask = ts
	a.hasTask = true
	a.snap = st
	a.hasSnap = true
	a.lastPollOK = now
	a.wasConnected = true
	a.lastEmAttempt = now
	if emErr == nil {
		a.em = em
		a.hasEm = true
		a.emValid = true
		a.lastEmOK = now
	} else {
		a.emValid = false
	}
	a.mu.Unlock()

	// Observe hardware E-Stop state (auto-latches internally without sending 6004 and
	// cancels any active mission so releasing physical E-Stop never auto-resumes driving).
	a.observeHardwareEStop(ctx, st, true, em, emErr == nil)

	// Reconcile any unresolved write-ahead UNKNOWN command against 1110 before allowing new MOVE.
	a.reconcileUnknown(ts, st)

	// 2. Normal reconnect (no hardware E-Stop) is strictly read-only: NEVER auto-issue motion
	//    or control commands when reconnecting to a running robot. Soft E-Stop latch remains
	//    latched in the adapter (blocking new MOVE commands until explicit RESUME) and Snapshot()
	//    reports Stopped=false honestly if the robot is currently moving.
	if a.state.SoftEStopLatched() {
		a.log.Warn("SEER connected while software E-Stop is latched (NOT safety-rated hardware E-Stop); no command auto-issued, awaiting explicit RESUME",
			"hardwareEstopPending", a.state.HardwareEStopPending())
	}
}

// observeHardwareEStop latches internal E-Stop (persisted to disk, WITHOUT sending 6004)
// whenever hardware E-Stop (1012.emergency or driver_emc) is detected, cancels any active
// mission via 3003 so releasing the button never auto-resumes driving, and logs + persists
// DETECTED, TASK_CANCELED, and CLEARED trace events.
func (a *Adapter) observeHardwareEStop(ctx context.Context, st StatusAll1, hasSt bool, em EmergencyResp, emValid bool) {
	hwNow := (emValid && em.HardwareEStopActive()) || (hasSt && st.DriverEmc)

	a.mu.Lock()
	wasHW := a.hwEStopActive
	if hwNow {
		a.hwEStopActive = true
	} else if emValid {
		a.hwEStopActive = false
	}
	cachedTask, hasCachedTask := a.lastTask, a.hasTask
	a.mu.Unlock()

	if hwNow {
		emFlag := emValid && em.Emergency
		drvFlag := (emValid && em.DriverEmc) || (hasSt && st.DriverEmc)
		if !wasHW || !a.state.SoftEStopLatched() || !a.state.HardwareEStopPending() {
			if err := a.state.RecordHardwareEStopDetected(emFlag, drvFlag); err != nil {
				a.log.Error("failed to persist hardware E-Stop internal latch", "err", err)
			}
			a.log.Info("SEER hardware E-Stop detected; internal E-Stop latched (no 6004 sent)",
				"event", "HARDWARE_ESTOP_DETECTED",
				"emergency", emFlag,
				"driverEmc", drvFlag,
			)
		}

		// If the robot still has an active/unfinished task while in hardware E-Stop,
		// cancel it via 3003 so releasing the hardware button NEVER causes autonomous motion!
		hasActive := (hasSt && isTaskBusy(st.TaskStatus)) || (hasCachedTask && cachedTask.HasActiveTask())
		if !hasActive {
			if ts, err := a.client.TaskStatus(ctx); err == nil {
				a.mu.Lock()
				a.lastTask = ts
				a.hasTask = true
				a.mu.Unlock()
				cachedTask = ts
				hasActive = ts.HasActiveTask()
			}
		} else if !hasCachedTask || !cachedTask.HasActiveTask() {
			if ts, err := a.client.TaskStatus(ctx); err == nil {
				a.mu.Lock()
				a.lastTask = ts
				a.hasTask = true
				a.mu.Unlock()
				cachedTask = ts
			}
		}

		if hasActive {
			target := cachedTask.Package.TargetName
			if target == "" && hasSt {
				target = st.TargetID
			}
			taskIDs := cachedTask.ActiveTaskIDs()
			if err := a.client.CancelNavigation(ctx); err != nil {
				a.log.Warn("SEER failed to cancel active task during hardware E-Stop (will re-check on RESUME)",
					"target", target, "taskIds", taskIDs, "err", err)
				return
			}
			if err := a.state.RecordHardwareEStopTaskCanceled(target, taskIDs); err != nil {
				a.log.Error("failed to persist hardware E-Stop canceled task trace", "err", err)
			}
			a.log.Info("SEER canceled active task during hardware E-Stop",
				"event", "HARDWARE_ESTOP_TASK_CANCELED",
				"target", target,
				"taskIds", taskIDs,
			)
			if ts2, err := a.client.TaskStatus(ctx); err == nil {
				a.mu.Lock()
				a.lastTask = ts2
				a.hasTask = true
				a.mu.Unlock()
			}
			if st2, err := a.client.StatusAll1(ctx); err == nil {
				if em2, emErr2 := a.client.EmergencyStatus(ctx); emErr2 == nil {
					a.recordStatusAndEmergency(st2, em2, nil)
				} else {
					a.recordStatus(st2)
				}
			}
		}
		return
	}

	if wasHW && emValid {
		if err := a.state.RecordHardwareEStopCleared(); err != nil {
			a.log.Error("failed to persist hardware E-Stop cleared trace", "err", err)
		}
		a.log.Info("SEER hardware E-Stop cleared on robot; keeping internal E-Stop latch until explicit RESUME",
			"event", "HARDWARE_ESTOP_CLEARED",
			"softEstopLatched", a.state.SoftEStopLatched(),
		)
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

func (a *Adapter) recordEmergency(em EmergencyResp, emErr error) {
	now := a.now()
	a.mu.Lock()
	a.lastEmAttempt = now
	if emErr == nil {
		a.em = em
		a.hasEm = true
		a.emValid = true
		a.lastEmOK = now
	} else {
		a.emValid = false
	}
	a.mu.Unlock()
}

// recordStatusAndEmergency commits 1100 and 1012 atomically under one lock so Snapshot()
// never observes a new 1100 combined emergency flag paired with a stale 1012 snapshot (zero flicker).
func (a *Adapter) recordStatusAndEmergency(st StatusAll1, em EmergencyResp, emErr error) {
	now := a.now()
	a.mu.Lock()
	a.snap = st
	a.hasSnap = true
	a.lastPollOK = now
	a.wasConnected = true
	a.lastEmAttempt = now
	if emErr == nil {
		a.em = em
		a.hasEm = true
		a.emValid = true
		a.lastEmOK = now
	} else {
		a.emValid = false
	}
	a.mu.Unlock()
}

func (a *Adapter) emergencyStaleAfter() time.Duration {
	minWindow := 2 * a.cfg.EmergencyPollInterval
	if a.cfg.StaleAfter > minWindow {
		return a.cfg.StaleAfter
	}
	return minWindow
}

// EmergencyStop implements adaptersdk.Adapter.
// Persists the software E-Stop latch atomically (with fsync), sends SEER 6004(true)
// and 2000(StopRobot) immediately first, refreshes 1100 so Stopped is reported without delay,
// and then dispatches 3003(CancelNavigation) asynchronously on the priority channel so a slow
// or failing 3003 never slows down or alters Stopped confirmation.
// NOTE: This triggers controller software E-Stop (soft_emc), NOT a safety-rated SIL/PLe hardware stop.
func (a *Adapter) EmergencyStop() error {
	a.log.Warn("triggering SEER software E-Stop (6004 soft_emc + 2000 stop, followed by priority 3003 cancel) — NOT a safety-rated hardware E-Stop")
	persistErr := a.state.SetSoftEStopLatched(true)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	var softErr, stopErr error
	if a.client.IsConnected() {
		softErr = a.client.SoftEmergency(ctx, true)
		stopErr = a.client.StopRobot(ctx)
		// Read 1100 and 1012 together and commit atomically so the very first post-E-Stop
		// Snapshot() reports SOFT_ESTOP (not HARDWARE_ESTOP) with zero flicker, while 3003
		// runs asynchronously on the priority channel.
		st, stErr := a.client.StatusAll1(ctx)
		em, emErr := a.client.EmergencyStatus(ctx)
		if stErr == nil {
			a.recordStatusAndEmergency(st, em, emErr)
		} else {
			a.recordEmergency(em, emErr)
		}
		a.bgWg.Add(1)
		go a.cancelAfterEStop()
	}
	err := errors.Join(persistErr, softErr, stopErr)
	a.logCommandResult("", canonical.CmdEStop, err)
	return err
}

func (a *Adapter) cancelAfterEStop() {
	defer a.bgWg.Done()
	ctx, cancel := context.WithTimeout(a.closeCtx, time.Second)
	defer cancel()
	if err := a.client.CancelNavigation(ctx); err != nil {
		a.log.Warn("SEER post-E-Stop CancelNavigation(3003) failed (Stopped unaffected)", "err", err)
	}
}

// Execute implements adaptersdk.Adapter for canonical commands (MOVE, PAUSE, RESUME, CANCEL, STOP).
func (a *Adapter) Execute(ctx context.Context, cmd canonical.Command) error {
	var err error
	switch cmd.Type {
	case canonical.CmdResume:
		err = a.execResume(ctx)
	case canonical.CmdStop:
		err = a.execStop(ctx)
	case canonical.CmdCancel:
		err = a.execCancel(ctx)
	case canonical.CmdPause:
		err = a.execPause(ctx)
	case canonical.CmdMove:
		err = a.execMove(ctx, cmd)
	default:
		err = fmt.Errorf("seer: unsupported command type %s", cmd.Type)
	}
	a.logCommandResult(cmd.CommandID, cmd.Type, err)
	return err
}

func (a *Adapter) logCommandResult(commandID string, cmdType canonical.CommandType, err error) {
	if err != nil {
		a.log.Info("SEER command processed",
			"commandId", commandID,
			"type", string(cmdType),
			"accepted", false,
			"reason", err.Error(),
		)
		return
	}
	a.log.Info("SEER command processed",
		"commandId", commandID,
		"type", string(cmdType),
		"accepted", true,
	)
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

	// 1. Query fresh 1012 (ReqEmergency) first.
	em, err := a.client.EmergencyStatus(ctx)
	a.recordEmergency(em, err)
	if err != nil {
		return fmt.Errorf("seer: cannot verify emergency status (1012); RESUME rejected until 1012 succeeds: %w", err)
	}
	if em.HardwareEStopActive() {
		a.observeHardwareEStop(ctx, StatusAll1{}, false, em, true)
		return fmt.Errorf("seer: hardware emergency stop still active (1012: emergency=%v driver_emc=%v); clear physical E-Stop before RESUME", em.Emergency, em.DriverEmc)
	}

	if a.state.SoftEStopLatched() || em.SoftEmc {
		// Release controller 6004(false) only if robot soft_emc is actually active.
		if em.SoftEmc {
			if err := a.client.SoftEmergency(ctx, false); err != nil {
				return err
			}
		}

		// 2. Verify BOTH 1100 and 1110 are clear of unfinished tasks and is_stop==true before
		//    releasing the latch; if any residual task remains (e.g. harsh robot after hardware
		//    E-Stop release), send 3003 and re-read until both agree clean and stationary.
		ts, err := a.client.TaskStatus(ctx)
		if err != nil {
			return fmt.Errorf("seer: read task status (1110) before releasing E-Stop latch: %w", err)
		}
		st, err := a.client.StatusAll1(ctx)
		if err != nil {
			return fmt.Errorf("seer: read status (1100) before releasing E-Stop latch: %w", err)
		}
		a.mu.Lock()
		a.lastTask = ts
		a.hasTask = true
		a.mu.Unlock()
		a.recordStatus(st)

		if isTaskBusy(st.TaskStatus) || ts.HasActiveTask() {
			target := ts.Package.TargetName
			if target == "" {
				target = st.TargetID
			}
			taskIDs := ts.ActiveTaskIDs()
			if err := a.client.CancelNavigation(ctx); err != nil {
				return fmt.Errorf("seer: RESUME failed to cancel residual task via 3003 (1100: task_status=%d is_stop=%v target=%q; 1110: active_legs=%v): %w",
					st.TaskStatus, st.IsStop, st.TargetID, ts.ActiveLegStatuses(), err)
			}
			if a.state.HardwareEStopPending() {
				if err := a.state.RecordHardwareEStopTaskCanceled(target, taskIDs); err != nil {
					a.log.Error("failed to persist RESUME canceled task trace", "err", err)
				}
			}
			a.log.Info("SEER canceled residual task during RESUME",
				"event", "HARDWARE_ESTOP_TASK_CANCELED",
				"target", target,
				"taskIds", taskIDs,
			)
			for i := 0; i < maxTaskCleanupReads; i++ {
				if ctx.Err() != nil {
					break
				}
				ts2, err := a.client.TaskStatus(ctx)
				if err != nil {
					return fmt.Errorf("seer: re-read 1110 during RESUME cleanup (1100: task_status=%d is_stop=%v; 1110: active_legs=%v): %w",
						st.TaskStatus, st.IsStop, ts.ActiveLegStatuses(), err)
				}
				st2, err := a.client.StatusAll1(ctx)
				if err != nil {
					return fmt.Errorf("seer: re-read 1100 during RESUME cleanup (1100: task_status=%d is_stop=%v; 1110: active_legs=%v): %w",
						st.TaskStatus, st.IsStop, ts2.ActiveLegStatuses(), err)
				}
				ts, st = ts2, st2
				a.mu.Lock()
				a.lastTask = ts
				a.hasTask = true
				a.mu.Unlock()
				a.recordStatus(st)
				if !ts.HasActiveTask() && !isTaskBusy(st.TaskStatus) && st.IsStop {
					break
				}
			}
		}
		if ts.HasActiveTask() || isTaskBusy(st.TaskStatus) || !st.IsStop {
			return fmt.Errorf("seer: cannot release E-Stop latch while robot has unfinished task or is moving (1100: task_status=%d is_stop=%v target=%q; 1110: active_legs=%v)",
				st.TaskStatus, st.IsStop, st.TargetID, ts.ActiveLegStatuses())
		}

		// 3. Re-read FRESH 1012 RIGHT BEFORE releasing the durable latch (never rely on cached value).
		emFinal, err := a.client.EmergencyStatus(ctx)
		a.recordEmergency(emFinal, err)
		if err != nil {
			return fmt.Errorf("seer: verify fresh emergency status (1012) before releasing latch: %w", err)
		}
		if emFinal.HardwareEStopActive() {
			a.observeHardwareEStop(ctx, st, true, emFinal, true)
			return fmt.Errorf("seer: hardware emergency stop still active (1012: emergency=%v driver_emc=%v); clear physical E-Stop before RESUME", emFinal.Emergency, emFinal.DriverEmc)
		}
		if emFinal.SoftEmc {
			return errors.New("seer: robot soft_emc remained active after 6004(false)")
		}

		// Observe hardware E-Stop clearance if this RESUME caught the transition before PollOnce.
		a.observeHardwareEStop(ctx, st, true, emFinal, true)

		if err := a.state.SetSoftEStopLatched(false); err != nil {
			return fmt.Errorf("seer: persist E-Stop clear: %w", err)
		}
		if stFinal, err := a.client.StatusAll1(ctx); err == nil {
			a.recordStatusAndEmergency(stFinal, emFinal, nil)
		} else {
			a.recordStatusAndEmergency(st, emFinal, nil)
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
	a.recordEmergency(em, err)
	if err != nil {
		return fmt.Errorf("seer: read emergency status (1012) before MOVE: %w", err)
	}
	if em.HardwareEStopActive() {
		a.observeHardwareEStop(ctx, st, true, em, true)
		return fmt.Errorf("seer: robot emergency stop active (emergency=%v driver_emc=%v soft_emc=%v)", em.Emergency, em.DriverEmc, em.SoftEmc)
	}
	if em.SoftEmc {
		return fmt.Errorf("seer: robot emergency stop active (emergency=%v driver_emc=%v soft_emc=%v)", em.Emergency, em.DriverEmc, em.SoftEmc)
	}
	if isTaskBusy(st.TaskStatus) {
		return fmt.Errorf("seer: robot already has active task (1100: task_status=%d is_stop=%v target=%q; 1110: active_legs=%v)",
			st.TaskStatus, st.IsStop, st.TargetID, ts.ActiveLegStatuses())
	}
	if ts.HasActiveTask() {
		// 1100 reports a terminal/idle state while 1110 still shows active leg(s):
		// NEVER ignore the contradiction. Send 3003 to clear residual task state and re-read
		// until BOTH 1100 and 1110 confirm no active task AND is_stop==true.
		a.log.Warn("SEER 1100/1110 task status mismatch; sending 3003 to clear residual task",
			"status1100", st.TaskStatus,
			"isStop", st.IsStop,
			"activeLegs1110", ts.ActiveLegStatuses(),
		)
		if err := a.client.CancelNavigation(ctx); err != nil {
			return fmt.Errorf("seer: 1100/1110 mismatch cleanup via 3003 failed (1100: task_status=%d is_stop=%v; 1110: active_legs=%v): %w",
				st.TaskStatus, st.IsStop, ts.ActiveLegStatuses(), err)
		}
		for i := 0; i < maxTaskCleanupReads; i++ {
			if ctx.Err() != nil {
				break
			}
			ts2, err := a.client.TaskStatus(ctx)
			if err != nil {
				return fmt.Errorf("seer: re-read 1110 after 3003 cleanup (1100: task_status=%d is_stop=%v; 1110: active_legs=%v): %w",
					st.TaskStatus, st.IsStop, ts.ActiveLegStatuses(), err)
			}
			st2, err := a.client.StatusAll1(ctx)
			if err != nil {
				return fmt.Errorf("seer: re-read 1100 after 3003 cleanup (1100: task_status=%d is_stop=%v; 1110: active_legs=%v): %w",
					st.TaskStatus, st.IsStop, ts2.ActiveLegStatuses(), err)
			}
			ts, st = ts2, st2
			a.mu.Lock()
			a.lastTask = ts
			a.hasTask = true
			a.mu.Unlock()
			a.recordStatus(st)
			if !ts.HasActiveTask() && !isTaskBusy(st.TaskStatus) && st.IsStop {
				break
			}
		}
		if ts.HasActiveTask() || isTaskBusy(st.TaskStatus) || !st.IsStop {
			return fmt.Errorf("seer: unable to clear mismatched task after 3003 (1100: task_status=%d is_stop=%v target=%q; 1110: active_legs=%v)",
				st.TaskStatus, st.IsStop, st.TargetID, ts.ActiveLegStatuses())
		}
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
	hasEm, emValid, em, lastEmOK := a.hasEm, a.emValid, a.em, a.lastEmOK
	a.mu.Unlock()

	now := a.now()
	stale := hasSnap && now.Sub(lastPoll) > a.cfg.StaleAfter
	emFresh := hasEm && emValid && now.Sub(lastEmOK) <= a.emergencyStaleAfter()

	// Emergency classification uses 1012 (ReqEmergency) as authoritative source because
	// 1100 combines hardware emergency and software soft_emc into one "emergency" bit.
	// Priority: HARDWARE_ESTOP (emergency or driver_emc) > ESTOP_STATUS_UNKNOWN (1012 failed/expired) > SOFT_ESTOP.
	hwEStop := (emFresh && em.HardwareEStopActive()) || snap.DriverEmc
	softEStop := latched || (emFresh && em.SoftEmc)
	anyEStopSignal := latched || snap.Emergency || snap.DriverEmc || (emFresh && (em.HardwareEStopActive() || em.SoftEmc))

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
	case hwEStop:
		t.Status = canonical.StatusEStop
		t.ErrorCode = "HARDWARE_ESTOP"
	case !emFresh:
		// 1012 read failed or expired -> NEVER falsely report SOFT_ESTOP!
		if anyEStopSignal {
			t.Status = canonical.StatusEStop
		} else {
			t.Status = canonical.StatusError
		}
		t.ErrorCode = "ESTOP_STATUS_UNKNOWN"
	case softEStop:
		t.Status = canonical.StatusEStop
		t.ErrorCode = "SOFT_ESTOP"
	case snap.Emergency:
		// 1100 reports emergency=true while fresh 1012 reports all false (contradictory).
		t.Status = canonical.StatusEStop
		t.ErrorCode = "ESTOP_STATUS_UNKNOWN"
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

// Close cancels background post-E-Stop cleanup, closes the SEER TCP client, and waits for cleanup exit.
func (a *Adapter) Close() error {
	a.closeCancel()
	err := a.client.Close()
	a.bgWg.Wait()
	return err
}

func isZeroVelocity(s StatusAll1) bool {
	return math.Abs(s.VX) <= velocityZeroEps &&
		math.Abs(s.VY) <= velocityZeroEps &&
		math.Abs(s.W) <= velocityZeroEps
}

func isTaskBusy(taskStatus int) bool {
	return !IsTaskTerminal(taskStatus)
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
