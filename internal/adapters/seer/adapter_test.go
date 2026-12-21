package seer

import (
	"context"
	"errors"
	"math"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"smartfactory/pkg/canonical"
)

type fakeTransport struct {
	mu          sync.Mutex
	connected   bool
	onOnline    func(bool)
	status      StatusAll1
	emergency   EmergencyResp
	taskStatus  TaskStatusResp
	moveCalls   []string
	pauseCalls  int
	resumeCalls int
	cancelCalls int
	stopCalls   int
	softCalls   []bool
	taskCalls     int
	emCalls       int
	moveErr       error
	statusErr     error
	onPureFixed   func(target string) error
}

func newFakeTransport() *fakeTransport {
	return &fakeTransport{
		connected: true,
		status: StatusAll1{
			X: 1.5, Y: -2.25, Angle: math.Pi / 2, BatteryLevel: 0.85,
			CurrentStation: "LM1", IsStop: true, TaskStatus: TaskStatusNone,
		},
	}
}

func (f *fakeTransport) Connect(context.Context) error {
	f.mu.Lock()
	f.connected = true
	cb := f.onOnline
	f.mu.Unlock()
	if cb != nil {
		cb(true)
	}
	return nil
}

func (f *fakeTransport) Close() error {
	f.setConnected(false)
	return nil
}

func (f *fakeTransport) IsConnected() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.connected
}

func (f *fakeTransport) OnOnlineChange(fn func(bool)) {
	f.mu.Lock()
	f.onOnline = fn
	f.mu.Unlock()
}

func (f *fakeTransport) setConnected(v bool) {
	f.mu.Lock()
	f.connected = v
	cb := f.onOnline
	f.mu.Unlock()
	if cb != nil {
		cb(v)
	}
}

func (f *fakeTransport) StatusAll1(context.Context) (StatusAll1, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.connected {
		return StatusAll1{}, ErrDisconnected
	}
	if f.statusErr != nil {
		return StatusAll1{}, f.statusErr
	}
	return f.status, nil
}

func (f *fakeTransport) EmergencyStatus(context.Context) (EmergencyResp, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.connected {
		return EmergencyResp{}, ErrDisconnected
	}
	f.emCalls++
	return f.emergency, nil
}

func (f *fakeTransport) TaskStatus(context.Context) (TaskStatusResp, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.connected {
		return TaskStatusResp{}, ErrDisconnected
	}
	f.taskCalls++
	return f.taskStatus, nil
}

func (f *fakeTransport) PureFixedPath(_ context.Context, _, target string) error {
	f.mu.Lock()
	hook := f.onPureFixed
	f.mu.Unlock()
	if hook != nil {
		if err := hook(target); err != nil {
			return err
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.connected {
		return ErrDisconnected
	}
	if f.moveErr != nil {
		return f.moveErr
	}
	f.moveCalls = append(f.moveCalls, target)
	f.status.TaskStatus = TaskStatusRunning
	f.status.TargetID = target
	f.status.IsStop = false
	f.status.VX = 0.5
	f.taskStatus.Package.TaskStatusList = []TaskStatusItem{{TaskID: "nav_1", Status: TaskStatusRunning}}
	return nil
}

func (f *fakeTransport) PauseNavigation(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pauseCalls++
	f.status.TaskStatus = TaskStatusSuspended
	f.status.IsStop = true
	f.status.VX = 0
	return nil
}

func (f *fakeTransport) ResumeNavigation(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.resumeCalls++
	f.status.TaskStatus = TaskStatusRunning
	f.status.IsStop = false
	f.status.VX = 0.5
	return nil
}

func (f *fakeTransport) CancelNavigation(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cancelCalls++
	f.status.TaskStatus = TaskStatusCanceled
	f.status.IsStop = true
	f.status.VX = 0
	f.taskStatus.Package.TaskStatusList = nil
	return nil
}

func (f *fakeTransport) StopRobot(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stopCalls++
	f.status.IsStop = true
	f.status.VX, f.status.VY, f.status.W = 0, 0, 0
	return nil
}

func (f *fakeTransport) SoftEmergency(_ context.Context, active bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.softCalls = append(f.softCalls, active)
	f.emergency.SoftEmc = active
	f.status.SoftEmc = active
	if active {
		f.status.IsStop = true
		f.status.VX, f.status.VY, f.status.W = 0, 0, 0
	}
	return nil
}

func (f *fakeTransport) PreemptControl(context.Context, string) error { return nil }

func testAdapter(t *testing.T, tr *fakeTransport, statePath string, bindings *BindingsStore) *Adapter {
	t.Helper()
	st, _ := OpenStateStore(statePath)
	ad, err := NewAdapter(AdapterConfig{
		Ref:          canonical.DeviceRef{Site: "SITE01", Zone: "ZONE_A", Class: "amr", ID: "VAMR-001"},
		PollInterval: 50 * time.Millisecond,
		StaleAfter:   500 * time.Millisecond,
	}, tr, bindings, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	return ad
}

func TestAdapterFailSafeStartupLatchAndHardwareEStopResumeCheck(t *testing.T) {
	dir := t.TempDir()
	statePath := filepath.Join(dir, "state.json") // missing initially -> starts latched!
	bindings, _ := NewStaticBindings(map[string]string{"LOC-A": "LM1", "LOC-B": "LM17"})
	tr := newFakeTransport()
	ad := testAdapter(t, tr, statePath, bindings)
	ctx := context.Background()
	ad.PollOnce(ctx)

	// Missing state file -> starts latched -> MOVE rejected until explicit RESUME!
	if err := ad.Execute(ctx, canonical.Command{CommandID: "m0", DeviceID: "VAMR-001", Type: canonical.CmdMove, Params: map[string]any{"locationId": "LOC-B"}}); err == nil {
		t.Fatal("expected MOVE rejected when starting latched from missing state file")
	}

	// Simulate hardware E-Stop active on robot (1012 returns emergency=true): RESUME must NOT clear latch!
	tr.mu.Lock()
	tr.emergency.Emergency = true
	tr.status.Emergency = true
	tr.mu.Unlock()
	if err := ad.Execute(ctx, canonical.Command{CommandID: "r1", DeviceID: "VAMR-001", Type: canonical.CmdResume}); err == nil || !strings.Contains(err.Error(), "hardware emergency stop") {
		t.Fatalf("RESUME with active hardware E-Stop err = %v, want hardware emergency stop rejection", err)
	}
	if !ad.state.SoftEStopLatched() {
		t.Fatal("latch must remain active when 1012 reports hardware E-Stop")
	}

	// Clear physical E-Stop -> RESUME releases 6004(false), checks 1012, clears latch -> MOVE succeeds!
	tr.mu.Lock()
	tr.emergency.Emergency = false
	tr.status.Emergency = false
	tr.mu.Unlock()
	if err := ad.Execute(ctx, canonical.Command{CommandID: "r2", DeviceID: "VAMR-001", Type: canonical.CmdResume}); err != nil {
		t.Fatalf("RESUME after hardware E-Stop cleared: %v", err)
	}
	if err := ad.Execute(ctx, canonical.Command{CommandID: "m1", DeviceID: "VAMR-001", Type: canonical.CmdMove, Params: map[string]any{"locationId": "LOC-B"}}); err != nil {
		t.Fatalf("MOVE after RESUME: %v", err)
	}
	if len(tr.moveCalls) != 1 || tr.moveCalls[0] != "LM17" {
		t.Fatalf("moveCalls = %v, want [LM17]", tr.moveCalls)
	}
}

func TestAdapterDuplicateCommandPersistsAcrossRestartAndUnknownLocationRejected(t *testing.T) {
	dir := t.TempDir()
	statePath := filepath.Join(dir, "state.json")
	bindings, _ := NewStaticBindings(map[string]string{"LOC-A": "LM1", "LOC-B": "LM17"})
	tr := newFakeTransport()
	ad := testAdapter(t, tr, statePath, bindings)
	ctx := context.Background()
	ad.PollOnce(ctx)
	_ = ad.Execute(ctx, canonical.Command{CommandID: "r0", DeviceID: "VAMR-001", Type: canonical.CmdResume})

	// Unknown locationId rejected without calling robot.
	if err := ad.Execute(ctx, canonical.Command{CommandID: "badloc", DeviceID: "VAMR-001", Type: canonical.CmdMove, Params: map[string]any{"locationId": "NO_SUCH_LOC"}}); !errors.Is(err, ErrUnknownLocation) {
		t.Fatalf("unknown loc err = %v, want ErrUnknownLocation", err)
	}

	// Valid MOVE accepted & persisted.
	if err := ad.Execute(ctx, canonical.Command{CommandID: "cmd-dup", DeviceID: "VAMR-001", Type: canonical.CmdMove, Params: map[string]any{"locationId": "LOC-B"}}); err != nil {
		t.Fatalf("first MOVE: %v", err)
	}
	// Mark robot idle again so only persisted commandId blocks a duplicate.
	_ = ad.Execute(ctx, canonical.Command{CommandID: "can1", DeviceID: "VAMR-001", Type: canonical.CmdCancel})

	// Restart adapter from the SAME statePath -> duplicate commandId MUST still be rejected and NEVER re-sent!
	ad2 := testAdapter(t, tr, statePath, bindings)
	ad2.PollOnce(ctx)
	if err := ad2.Execute(ctx, canonical.Command{CommandID: "cmd-dup", DeviceID: "VAMR-001", Type: canonical.CmdMove, Params: map[string]any{"locationId": "LOC-B"}}); !errors.Is(err, ErrDuplicateCommand) {
		t.Fatalf("duplicate across restart err = %v, want ErrDuplicateCommand", err)
	}
	if len(tr.moveCalls) != 1 {
		t.Fatalf("duplicate command sent second 3051: moveCalls=%v", tr.moveCalls)
	}

	// Non-zero ret_code from robot propagates error with code.
	tr.mu.Lock()
	tr.moveErr = &RobotError{ReqID: ReqPureFixedPath, RetCode: 40011, ErrMsg: "no path"}
	tr.mu.Unlock()
	err := ad2.Execute(ctx, canonical.Command{CommandID: "cmd-ret", DeviceID: "VAMR-001", Type: canonical.CmdMove, Params: map[string]any{"locationId": "LOC-B"}})
	if err == nil || !strings.Contains(err.Error(), "40011") {
		t.Fatalf("robot error = %v, want ret_code 40011", err)
	}
}

func TestAdapterStoppedStrictRuleStaleTelemetryAndReconnectQueries1110(t *testing.T) {
	dir := t.TempDir()
	statePath := filepath.Join(dir, "state.json")
	bindings, _ := NewStaticBindings(map[string]string{"LOC-A": "LM1"})
	tr := newFakeTransport()
	ad := testAdapter(t, tr, statePath, bindings)
	fakeNow := time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC)
	ad.now = func() time.Time { return fakeNow }
	ctx := context.Background()

	ad.PollOnce(ctx)
	_ = ad.Execute(ctx, canonical.Command{CommandID: "r0", DeviceID: "VAMR-001", Type: canonical.CmdResume})

	// 1. Fresh, connected, is_stop=true, zero speed -> local coords in mm & Stopped=true.
	snap := ad.Snapshot()
	if snap.XMM != 1500 || snap.YMM != -2250 || math.Abs(snap.HeadingDeg-90) > 1e-6 || snap.Battery != 85 || snap.CurrentLocation != "LOC-A" || !snap.Stopped {
		t.Fatalf("fresh snapshot = %+v", snap)
	}

	// 2. is_stop=true BUT non-zero velocity -> Stopped MUST be false!
	tr.mu.Lock()
	tr.status.IsStop = true
	tr.status.VX = 0.12
	tr.mu.Unlock()
	ad.PollOnce(ctx)
	if snap := ad.Snapshot(); snap.Stopped {
		t.Fatalf("Stopped must be false when velocity != 0: %+v", snap)
	}

	// Reset zero velocity -> Stopped=true again.
	tr.mu.Lock()
	tr.status.VX = 0
	tr.mu.Unlock()
	ad.PollOnce(ctx)
	if !ad.Snapshot().Stopped {
		t.Fatal("expected Stopped=true when stationary")
	}

	// 3. Advance clock past StaleAfter without fresh poll -> Stale=true & Stopped=false!
	fakeNow = fakeNow.Add(time.Second)
	staleSnap := ad.Snapshot()
	if !staleSnap.Stale || staleSnap.Stopped || staleSnap.ErrorCode != "TELEMETRY_STALE" {
		t.Fatalf("stale snapshot = %+v", staleSnap)
	}

	// 4. Latch soft E-Stop, disconnect, reconnect -> 1110 queried, latch preserved, NO move resent!
	_ = ad.EmergencyStop()
	tr.setConnected(false)
	if offSnap := ad.Snapshot(); offSnap.Stopped || offSnap.ErrorCode != "ROBOT_DISCONNECTED" {
		t.Fatalf("offline snapshot = %+v", offSnap)
	}
	beforeTaskCalls := tr.taskCalls
	tr.setConnected(true)
	ad.PollOnce(ctx)
	if tr.taskCalls <= beforeTaskCalls {
		t.Fatal("expected TaskStatus(1110) queried on reconnect")
	}
	if !ad.state.SoftEStopLatched() {
		t.Fatal("soft E-Stop latch must NOT auto-clear on reconnect")
	}
	if len(tr.moveCalls) != 0 {
		t.Fatalf("reconnect must NOT auto-resend motion: %v", tr.moveCalls)
	}
}

func TestAdapterWriteAheadCommandPersistedBeforeSendAndMarksUnknownOnDisconnect(t *testing.T) {
	dir := t.TempDir()
	statePath := filepath.Join(dir, "state.json")
	bindings, _ := NewStaticBindings(map[string]string{"LOC-A": "LM1", "LOC-B": "LM17"})
	tr := newFakeTransport()
	ad := testAdapter(t, tr, statePath, bindings)
	ctx := context.Background()
	ad.PollOnce(ctx)
	if err := ad.Execute(ctx, canonical.Command{CommandID: "r0", DeviceID: "VAMR-001", Type: canonical.CmdResume}); err != nil {
		t.Fatalf("RESUME: %v", err)
	}

	// Hook verifies commandId is ALREADY synced on disk as UNKNOWN BEFORE PureFixedPath returns,
	// and simulates a mid-dispatch TCP drop so delivery is uncertain.
	sawWALOnDisk := false
	tr.onPureFixed = func(target string) error {
		reloaded, err := OpenStateStore(statePath)
		if err != nil {
			t.Errorf("reload state during 3051 dispatch: %v", err)
			return ErrDisconnected
		}
		entry, ok := reloaded.HasCommand("cmd-wal-drop")
		if ok && entry.Outcome == OutcomeUnknown && entry.TargetStation == target {
			sawWALOnDisk = true
		}
		return ErrDisconnected
	}

	err := ad.Execute(ctx, canonical.Command{
		CommandID: "cmd-wal-drop",
		DeviceID:  "VAMR-001",
		Type:      canonical.CmdMove,
		Params:    map[string]any{"locationId": "LOC-B"},
	})
	if !errors.Is(err, ErrCommandDeliveryUnknown) {
		t.Fatalf("mid-dispatch drop err = %v, want ErrCommandDeliveryUnknown", err)
	}
	if !sawWALOnDisk {
		t.Fatal("expected commandId to be persisted as OutcomeUnknown BEFORE sending 3051")
	}

	// Restart adapter from the same state file while robot is IDLE (ambiguous):
	// 1) Snapshot MUST surface UNKNOWN alert to Core (Status=ERROR, ErrorCode=COMMAND_DELIVERY_UNKNOWN).
	// 2) Re-submitting cmd-wal-drop MUST NOT send 3051 and returns ErrCommandDeliveryUnknown + ErrDuplicateCommand.
	// 3) Submitting ANY NEW MOVE (different commandId & target) MUST ALSO be rejected with ErrCommandDeliveryUnknown after reading 1110!
	tr.onPureFixed = nil
	ad2 := testAdapter(t, tr, statePath, bindings)
	ad2.PollOnce(ctx)
	if snap := ad2.Snapshot(); snap.Status != canonical.StatusError || snap.ErrorCode != "COMMAND_DELIVERY_UNKNOWN" || snap.JobState != "UNKNOWN" {
		t.Fatalf("unresolved UNKNOWN snapshot = %+v, want Status=ERROR ErrorCode=COMMAND_DELIVERY_UNKNOWN JobState=UNKNOWN", snap)
	}
	err = ad2.Execute(ctx, canonical.Command{
		CommandID: "cmd-wal-drop",
		DeviceID:  "VAMR-001",
		Type:      canonical.CmdMove,
		Params:    map[string]any{"locationId": "LOC-B"},
	})
	if !errors.Is(err, ErrCommandDeliveryUnknown) || !errors.Is(err, ErrDuplicateCommand) {
		t.Fatalf("retry after unknown delivery err = %v, want ErrCommandDeliveryUnknown + ErrDuplicateCommand", err)
	}
	taskCallsBefore := tr.taskCalls
	err = ad2.Execute(ctx, canonical.Command{
		CommandID: "cmd-brand-new-while-unknown",
		DeviceID:  "VAMR-001",
		Type:      canonical.CmdMove,
		Params:    map[string]any{"locationId": "LOC-A"},
	})
	if !errors.Is(err, ErrCommandDeliveryUnknown) {
		t.Fatalf("new MOVE while UNKNOWN unresolved err = %v, want ErrCommandDeliveryUnknown", err)
	}
	if tr.taskCalls <= taskCallsBefore {
		t.Fatal("expected 1110 TaskStatus query before rejecting new MOVE")
	}
	if len(tr.moveCalls) != 0 {
		t.Fatalf("new/retry MOVE blindly dispatched 3051: moveCalls=%v", tr.moveCalls)
	}

	// Explicit CANCEL reconciles ambiguous idle UNKNOWN so new commands can proceed,
	// while retaining cmd-wal-drop in duplicate history.
	if err := ad2.Execute(ctx, canonical.Command{CommandID: "cancel-reconcile", DeviceID: "VAMR-001", Type: canonical.CmdCancel}); err != nil {
		t.Fatalf("CANCEL to reconcile UNKNOWN: %v", err)
	}
	if snap := ad2.Snapshot(); snap.ErrorCode == "COMMAND_DELIVERY_UNKNOWN" {
		t.Fatalf("UNKNOWN alert should clear after explicit CANCEL: %+v", snap)
	}
	if err := ad2.Execute(ctx, canonical.Command{
		CommandID: "cmd-wal-drop",
		DeviceID:  "VAMR-001",
		Type:      canonical.CmdMove,
		Params:    map[string]any{"locationId": "LOC-B"},
	}); !errors.Is(err, ErrDuplicateCommand) {
		t.Fatalf("re-submitting reconciled old commandId err = %v, want ErrDuplicateCommand", err)
	}

	// Explicit robot rejection (non-zero ret_code) records OutcomeRejected (not UNKNOWN).
	tr.mu.Lock()
	tr.moveErr = &RobotError{ReqID: ReqPureFixedPath, RetCode: 40011, ErrMsg: "unreachable"}
	tr.mu.Unlock()
	if err := ad2.Execute(ctx, canonical.Command{
		CommandID: "cmd-rejected",
		DeviceID:  "VAMR-001",
		Type:      canonical.CmdMove,
		Params:    map[string]any{"locationId": "LOC-B"},
	}); err == nil {
		t.Fatal("expected robot rejection")
	}
	reloaded, err := OpenStateStore(statePath)
	if err != nil {
		t.Fatalf("reopen state: %v", err)
	}
	if entry, ok := reloaded.HasCommand("cmd-rejected"); !ok || entry.Outcome != OutcomeRejected {
		t.Fatalf("rejected entry = %+v (ok=%v), want OutcomeRejected", entry, ok)
	}
}

func TestAdapterReconcilesUnknownAutomaticallyWhen1110ConfirmsRunningTarget(t *testing.T) {
	dir := t.TempDir()
	statePath := filepath.Join(dir, "state.json")
	stInit, _ := OpenStateStore(statePath)
	if err := stInit.SetSoftEStopLatched(false); err != nil {
		t.Fatal(err)
	}
	if err := stInit.RecordPending("cmd-uncertain-17", string(canonical.CmdMove), "LM17"); err != nil {
		t.Fatal(err)
	}

	bindings, _ := NewStaticBindings(map[string]string{"LOC-A": "LM1", "LOC-B": "LM17"})
	tr := newFakeTransport()
	// Robot actually received 3051 and 1110 confirms active navigation to LM17!
	tr.status.TaskStatus = TaskStatusRunning
	tr.status.TargetID = "LM17"
	tr.status.IsStop = false
	tr.status.VX = 0.5
	tr.taskStatus.Package.TargetName = "LM17"
	tr.taskStatus.Package.TaskStatusList = []TaskStatusItem{{TaskID: "nav-17", Status: TaskStatusRunning}}

	ad := testAdapter(t, tr, statePath, bindings)
	ad.PollOnce(context.Background())

	if _, hasUnk := ad.state.PendingUnknown(); hasUnk {
		t.Fatal("expected UNKNOWN to reconcile to ACCEPTED once 1110 confirms LM17 is running")
	}
	entry, ok := ad.state.HasCommand("cmd-uncertain-17")
	if !ok || entry.Outcome != OutcomeAccepted {
		t.Fatalf("reconciled entry = %+v (ok=%v), want OutcomeAccepted", entry, ok)
	}
	if snap := ad.Snapshot(); snap.Status != canonical.StatusBusy || snap.ErrorCode != "" || snap.Stopped {
		t.Fatalf("snapshot after 1110 reconciliation = %+v, want Status=BUSY ErrorCode='' Stopped=false", snap)
	}
}

func TestAdapterRestartWhileRobotRunningReportsStoppedFalseAndIssuesZeroCommands(t *testing.T) {
	dir := t.TempDir()
	bindings, _ := NewStaticBindings(map[string]string{"LOC-A": "LM1", "LOC-B": "LM17"})
	ctx := context.Background()

	// Prepare a valid unlatched state file from an earlier run.
	unlatchedPath := filepath.Join(dir, "unlatched.json")
	stInit, _ := OpenStateStore(unlatchedPath)
	if err := stInit.SetSoftEStopLatched(false); err != nil {
		t.Fatal(err)
	}

	// Robot is actively executing a mission while the adapter restarts!
	tr := newFakeTransport()
	tr.status.TaskStatus = TaskStatusRunning
	tr.status.TargetID = "LM17"
	tr.status.IsStop = false
	tr.status.VX = 0.65
	tr.taskStatus.Package.TaskStatusList = []TaskStatusItem{{TaskID: "nav_running", Status: TaskStatusRunning}}

	// Case A: Restart with unlatched state file -> honest Stopped=false, Status=BUSY, ZERO commands sent.
	adUnlatched := testAdapter(t, tr, unlatchedPath, bindings)
	adUnlatched.PollOnce(ctx)
	snap := adUnlatched.Snapshot()
	if snap.Stopped || snap.Status != canonical.StatusBusy || snap.JobState != "RUNNING" {
		t.Fatalf("unlatched restart snapshot = %+v, want Stopped=false Status=BUSY JobState=RUNNING", snap)
	}
	if len(tr.moveCalls) != 0 || tr.stopCalls != 0 || tr.cancelCalls != 0 || tr.pauseCalls != 0 || len(tr.softCalls) != 0 {
		t.Fatalf("restart must issue ZERO commands: moves=%v stop=%d cancel=%d pause=%d soft=%v",
			tr.moveCalls, tr.stopCalls, tr.cancelCalls, tr.pauseCalls, tr.softCalls)
	}

	// Case B: Restart with missing/latched state file -> still honest Stopped=false, latched, ZERO auto-commands!
	missingPath := filepath.Join(dir, "missing.json")
	adLatched := testAdapter(t, tr, missingPath, bindings)
	adLatched.PollOnce(ctx)
	snapLatched := adLatched.Snapshot()
	if snapLatched.Stopped {
		t.Fatalf("latched restart while robot moving MUST report Stopped=false, got %+v", snapLatched)
	}
	if !adLatched.state.SoftEStopLatched() {
		t.Fatal("missing state file must remain latched")
	}
	if len(tr.moveCalls) != 0 || tr.stopCalls != 0 || tr.cancelCalls != 0 || tr.pauseCalls != 0 || len(tr.softCalls) != 0 {
		t.Fatalf("latched restart must issue ZERO auto-commands: moves=%v stop=%d cancel=%d pause=%d soft=%v",
			tr.moveCalls, tr.stopCalls, tr.cancelCalls, tr.pauseCalls, tr.softCalls)
	}
}
