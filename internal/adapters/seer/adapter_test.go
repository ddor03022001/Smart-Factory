package seer

import (
	"context"
	"errors"
	"log/slog"
	"math"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"smartfactory/pkg/canonical"
	"smartfactory/test/testutil"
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
	moveErr     error
	statusErr   error
	emErr       error
	onPureFixed func(target string) error
	onCancel    func(ctx context.Context) error
	onTaskRead  func()
	callOrder   []string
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
	if f.emErr != nil {
		return EmergencyResp{}, f.emErr
	}
	return f.emergency, nil
}

func (f *fakeTransport) TaskStatus(context.Context) (TaskStatusResp, error) {
	f.mu.Lock()
	hook := f.onTaskRead
	f.mu.Unlock()
	if hook != nil {
		hook()
	}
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

func (f *fakeTransport) CancelNavigation(ctx context.Context) error {
	f.mu.Lock()
	hook := f.onCancel
	f.mu.Unlock()
	if hook != nil {
		if err := hook(ctx); err != nil {
			f.mu.Lock()
			f.cancelCalls++
			f.callOrder = append(f.callOrder, "3003")
			f.mu.Unlock()
			return err
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cancelCalls++
	f.callOrder = append(f.callOrder, "3003")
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
	f.callOrder = append(f.callOrder, "2000")
	f.status.IsStop = true
	f.status.VX, f.status.VY, f.status.W = 0, 0, 0
	if f.status.TaskStatus == TaskStatusWaiting || f.status.TaskStatus == TaskStatusRunning || f.status.TaskStatus == TaskStatusSuspended {
		f.status.TaskStatus = TaskStatusCanceled
	}
	return nil
}

func (f *fakeTransport) SoftEmergency(_ context.Context, active bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.softCalls = append(f.softCalls, active)
	if active {
		f.callOrder = append(f.callOrder, "6004")
	}
	f.emergency.SoftEmc = active
	f.status.SoftEmc = active
	// Mirror real SEER 1100 combined emergency flag (s.Emergency || s.SoftEmc).
	f.status.Emergency = f.emergency.Emergency || active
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
	t.Cleanup(func() { _ = ad.Close() })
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

func TestAdapterMoveAfterCancelEStopCompletedFailedAndBlockedWhileActive(t *testing.T) {
	dir := t.TempDir()
	statePath := filepath.Join(dir, "state.json")
	bindings, _ := NewStaticBindings(map[string]string{"LOC-A": "LM2", "LOC-B": "LM7"})
	tr := newFakeTransport()
	ad := testAdapter(t, tr, statePath, bindings)
	ctx := context.Background()
	ad.PollOnce(ctx)
	if err := ad.Execute(ctx, canonical.Command{CommandID: "res0", DeviceID: "VAMR-001", Type: canonical.CmdResume}); err != nil {
		t.Fatalf("RESUME: %v", err)
	}

	// (a) MOVE -> CANCEL -> new MOVE accepted.
	if err := ad.Execute(ctx, canonical.Command{CommandID: "m-a1", DeviceID: "VAMR-001", Type: canonical.CmdMove, Params: map[string]any{"locationId": "LOC-B"}}); err != nil {
		t.Fatalf("MOVE a1: %v", err)
	}
	if err := ad.Execute(ctx, canonical.Command{CommandID: "can-a", DeviceID: "VAMR-001", Type: canonical.CmdCancel}); err != nil {
		t.Fatalf("CANCEL a: %v", err)
	}
	if err := ad.Execute(ctx, canonical.Command{CommandID: "m-a2", DeviceID: "VAMR-001", Type: canonical.CmdMove, Params: map[string]any{"locationId": "LOC-A"}}); err != nil {
		t.Fatalf("MOVE after CANCEL rejected: %v", err)
	}

	// (c) MOVE while RUNNING(2), SUSPENDED(3), or WAITING(1) MUST be rejected.
	if err := ad.Execute(ctx, canonical.Command{CommandID: "m-c-run", DeviceID: "VAMR-001", Type: canonical.CmdMove, Params: map[string]any{"locationId": "LOC-B"}}); err == nil {
		t.Fatal("expected MOVE rejected while RUNNING(2)")
	}
	if err := ad.Execute(ctx, canonical.Command{CommandID: "pause-c", DeviceID: "VAMR-001", Type: canonical.CmdPause}); err != nil {
		t.Fatalf("PAUSE: %v", err)
	}
	if err := ad.Execute(ctx, canonical.Command{CommandID: "m-c-pause", DeviceID: "VAMR-001", Type: canonical.CmdMove, Params: map[string]any{"locationId": "LOC-B"}}); err == nil {
		t.Fatal("expected MOVE rejected while SUSPENDED(3)")
	}
	tr.mu.Lock()
	tr.status.TaskStatus = TaskStatusWaiting
	tr.mu.Unlock()
	if err := ad.Execute(ctx, canonical.Command{CommandID: "m-c-wait", DeviceID: "VAMR-001", Type: canonical.CmdMove, Params: map[string]any{"locationId": "LOC-B"}}); err == nil {
		t.Fatal("expected MOVE rejected while WAITING(1)")
	}

	// (b) E-Stop -> RESUME -> new MOVE accepted.
	tr.mu.Lock()
	tr.status.TaskStatus = TaskStatusRunning
	tr.status.IsStop = false
	tr.status.VX = 0.5
	tr.taskStatus.Package.TaskStatusList = []TaskStatusItem{{TaskID: "nav_b", Status: TaskStatusRunning}}
	tr.mu.Unlock()
	if err := ad.EmergencyStop(); err != nil {
		t.Fatalf("EmergencyStop: %v", err)
	}
	if err := ad.Execute(ctx, canonical.Command{CommandID: "res-b", DeviceID: "VAMR-001", Type: canonical.CmdResume}); err != nil {
		t.Fatalf("RESUME after E-Stop: %v", err)
	}
	if err := ad.Execute(ctx, canonical.Command{CommandID: "m-b", DeviceID: "VAMR-001", Type: canonical.CmdMove, Params: map[string]any{"locationId": "LOC-B"}}); err != nil {
		t.Fatalf("MOVE after E-Stop + RESUME rejected: %v", err)
	}

	// (d) MOVE accepted after COMPLETED(4) and after FAILED(5).
	tr.mu.Lock()
	tr.status.TaskStatus = TaskStatusCompleted
	tr.status.IsStop = true
	tr.status.VX = 0
	tr.taskStatus.Package.TaskStatusList = []TaskStatusItem{{TaskID: "nav_b", Status: TaskStatusCompleted}}
	tr.mu.Unlock()
	if err := ad.Execute(ctx, canonical.Command{CommandID: "m-d-done", DeviceID: "VAMR-001", Type: canonical.CmdMove, Params: map[string]any{"locationId": "LOC-A"}}); err != nil {
		t.Fatalf("MOVE after COMPLETED(4) rejected: %v", err)
	}

	tr.mu.Lock()
	tr.status.TaskStatus = TaskStatusFailed
	tr.status.IsStop = true
	tr.status.VX = 0
	tr.taskStatus.Package.TaskStatusList = []TaskStatusItem{{TaskID: "nav_f", Status: TaskStatusFailed}}
	tr.mu.Unlock()
	if err := ad.Execute(ctx, canonical.Command{CommandID: "m-d-fail", DeviceID: "VAMR-001", Type: canonical.CmdMove, Params: map[string]any{"locationId": "LOC-B"}}); err != nil {
		t.Fatalf("MOVE after FAILED(5) rejected: %v", err)
	}
}

func TestAdapter1100vs1110MismatchCleanupAndRejectWhenUncleanable(t *testing.T) {
	dir := t.TempDir()
	statePath := filepath.Join(dir, "state.json")
	bindings, _ := NewStaticBindings(map[string]string{"LOC-B": "LM7"})
	tr := newFakeTransport()
	ad := testAdapter(t, tr, statePath, bindings)
	ctx := context.Background()
	ad.PollOnce(ctx)
	_ = ad.Execute(ctx, canonical.Command{CommandID: "res0", DeviceID: "VAMR-001", Type: canonical.CmdResume})

	// Case 1: 1100 reports Canceled(6) + is_stop=true, while 1110 retains stale leg Running(2).
	// Adapter MUST send 3003, re-read until both clear + is_stop=true, and accept MOVE!
	tr.mu.Lock()
	tr.status.TaskStatus = TaskStatusCanceled
	tr.status.TargetID = "LM7"
	tr.status.IsStop = true
	tr.taskStatus.Package.TaskStatusList = []TaskStatusItem{{TaskID: "stale-leg", Status: TaskStatusRunning}}
	tr.mu.Unlock()

	if err := ad.Execute(ctx, canonical.Command{CommandID: "m-cleanable", DeviceID: "VAMR-001", Type: canonical.CmdMove, Params: map[string]any{"locationId": "LOC-B"}}); err != nil {
		t.Fatalf("MOVE with cleanable 1100/1110 mismatch failed: %v", err)
	}
	if tr.cancelCalls != 1 {
		t.Fatalf("expected 1 CancelNavigation(3003) cleanup call, got %d", tr.cancelCalls)
	}

	// Case 2: Sticky mismatch where 3003 does NOT clear 1110 active leg -> MUST reject with BOTH 1100 and 1110 statuses!
	tr.mu.Lock()
	tr.status.TaskStatus = TaskStatusCanceled
	tr.status.TargetID = "LM7"
	tr.status.IsStop = true
	tr.taskStatus.Package.TaskStatusList = []TaskStatusItem{{TaskID: "sticky-leg", Status: TaskStatusRunning}}
	tr.onCancel = func(context.Context) error {
		// Simulate controller returning ret_code=0 to 3003 but failing to clear task_status_list!
		return nil
	}
	tr.mu.Unlock()
	// Override CancelNavigation side-effect by restoring sticky leg on task read.
	tr.mu.Lock()
	tr.onTaskRead = func() {
		tr.mu.Lock()
		tr.taskStatus.Package.TaskStatusList = []TaskStatusItem{{TaskID: "sticky-leg", Status: TaskStatusRunning}}
		tr.mu.Unlock()
	}
	tr.mu.Unlock()

	err := ad.Execute(ctx, canonical.Command{CommandID: "m-sticky", DeviceID: "VAMR-001", Type: canonical.CmdMove, Params: map[string]any{"locationId": "LOC-B"}})
	if err == nil || !strings.Contains(err.Error(), "1100:") || !strings.Contains(err.Error(), "1110:") {
		t.Fatalf("sticky mismatch err = %v, want rejection containing both 1100 and 1110 states", err)
	}
	if len(tr.moveCalls) != 1 {
		t.Fatalf("sticky mismatch must not send 3051: moveCalls=%v", tr.moveCalls)
	}

	// Case 3: 3003 clears 1110 leg, but robot still reports is_stop=false -> MUST reject!
	tr.mu.Lock()
	tr.onTaskRead = nil
	tr.onCancel = func(context.Context) error {
		tr.mu.Lock()
		tr.status.TaskStatus = TaskStatusCanceled
		tr.status.IsStop = false // still moving!
		tr.taskStatus.Package.TaskStatusList = nil
		tr.mu.Unlock()
		return errors.New("keep moving")
	}
	tr.status.TaskStatus = TaskStatusCanceled
	tr.status.IsStop = false
	tr.taskStatus.Package.TaskStatusList = []TaskStatusItem{{TaskID: "moving-leg", Status: TaskStatusRunning}}
	tr.mu.Unlock()
	err = ad.Execute(ctx, canonical.Command{CommandID: "m-still-moving", DeviceID: "VAMR-001", Type: canonical.CmdMove, Params: map[string]any{"locationId": "LOC-B"}})
	if err == nil || !strings.Contains(err.Error(), "1100:") || !strings.Contains(err.Error(), "1110:") {
		t.Fatalf("still-moving mismatch err = %v, want rejection with both statuses", err)
	}
}

func TestAdapterEmergencyStopOrderAndNonBlocking3003Failure(t *testing.T) {
	dir := t.TempDir()
	statePath := filepath.Join(dir, "state.json")
	bindings, _ := NewStaticBindings(map[string]string{"LOC-B": "LM7"})
	tr := newFakeTransport()
	tr.status.TaskStatus = TaskStatusRunning
	tr.status.IsStop = false
	tr.status.VX = 0.7

	cancelStarted := make(chan struct{}, 1)
	releaseCancel := make(chan struct{})
	tr.onCancel = func(context.Context) error {
		select {
		case cancelStarted <- struct{}{}:
		default:
		}
		<-releaseCancel
		return errors.New("simulated 3003 failure")
	}

	ad := testAdapter(t, tr, statePath, bindings)
	ad.PollOnce(context.Background())

	// EmergencyStop MUST send 6004 & 2000 first and return immediately without waiting for blocked/failing 3003!
	if err := ad.EmergencyStop(); err != nil {
		t.Fatalf("EmergencyStop err = %v, want nil despite failing 3003", err)
	}
	if snap := ad.Snapshot(); !snap.Stopped {
		t.Fatalf("Stopped must be true immediately after 6004+2000 even while 3003 is blocked: %+v", snap)
	}

	select {
	case <-cancelStarted:
	case <-time.After(time.Second):
		t.Fatal("expected async 3003 to be invoked after 6004+2000")
	}
	close(releaseCancel)

	testutil.Eventually(t, time.Second, func() bool {
		tr.mu.Lock()
		defer tr.mu.Unlock()
		return len(tr.callOrder) == 3
	}, "3003 completes after 6004 and 2000")

	tr.mu.Lock()
	order := append([]string(nil), tr.callOrder...)
	tr.mu.Unlock()
	if len(order) != 3 || order[0] != "6004" || order[1] != "2000" || order[2] != "3003" {
		t.Fatalf("EmergencyStop call order = %v, want [6004 2000 3003]", order)
	}
	if snap := ad.Snapshot(); !snap.Stopped {
		t.Fatalf("3003 error must NOT alter Stopped=true: %+v", snap)
	}
}

type capturedLog struct {
	level slog.Level
	msg   string
	attrs map[string]any
}

// sharedCaptureHandler preserves one slice across WithAttrs children (like log.With("device", ...)).
type sharedCaptureHandler struct {
	mu      *sync.Mutex
	records *[]capturedLog
	base    []slog.Attr
}

func newSharedCaptureHandler() *sharedCaptureHandler {
	return &sharedCaptureHandler{mu: &sync.Mutex{}, records: &[]capturedLog{}}
}
func (h *sharedCaptureHandler) Enabled(context.Context, slog.Level) bool { return true }
func (h *sharedCaptureHandler) Handle(_ context.Context, r slog.Record) error {
	attrs := map[string]any{}
	for _, a := range h.base {
		attrs[a.Key] = a.Value.Any()
	}
	r.Attrs(func(a slog.Attr) bool {
		attrs[a.Key] = a.Value.Any()
		return true
	})
	h.mu.Lock()
	*h.records = append(*h.records, capturedLog{level: r.Level, msg: r.Message, attrs: attrs})
	h.mu.Unlock()
	return nil
}
func (h *sharedCaptureHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return &sharedCaptureHandler{mu: h.mu, records: h.records, base: append(append([]slog.Attr(nil), h.base...), attrs...)}
}
func (h *sharedCaptureHandler) WithGroup(string) slog.Handler { return h }
func (h *sharedCaptureHandler) snapshot() []capturedLog {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]capturedLog(nil), (*h.records)...)
}
func (h *sharedCaptureHandler) reset() {
	h.mu.Lock()
	*h.records = nil
	h.mu.Unlock()
}

func TestAdapterStructuredLoggingCommandsAndOnlineTransitionsNoPollSpam(t *testing.T) {
	dir := t.TempDir()
	statePath := filepath.Join(dir, "state.json")
	bindings, _ := NewStaticBindings(map[string]string{"LOC-B": "LM7"})
	tr := newFakeTransport()
	capH := newSharedCaptureHandler()
	st, _ := OpenStateStore(statePath)
	ad, err := NewAdapter(AdapterConfig{
		Ref:          canonical.DeviceRef{Site: "SITE01", Zone: "ZONE_A", Class: "amr", ID: "VAMR-001"},
		PollInterval: 50 * time.Millisecond,
		StaleAfter:   500 * time.Millisecond,
	}, tr, bindings, st, slog.New(capH))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ad.Close() })

	ctx := context.Background()
	ad.PollOnce(ctx)
	capH.reset()

	// 1. Steady-state status polling MUST produce ZERO log records!
	for i := 0; i < 5; i++ {
		ad.PollOnce(ctx)
	}
	if recs := capH.snapshot(); len(recs) != 0 {
		t.Fatalf("expected 0 logs during steady status polling, got %+v", recs)
	}

	// 2. Commands emit INFO log with commandId, type, accepted, and reason (on reject).
	_ = ad.Execute(ctx, canonical.Command{CommandID: "cmd-res-log", DeviceID: "VAMR-001", Type: canonical.CmdResume})
	_ = ad.Execute(ctx, canonical.Command{CommandID: "cmd-bad-loc", DeviceID: "VAMR-001", Type: canonical.CmdMove, Params: map[string]any{"locationId": "UNKNOWN"}})

	var sawAccepted, sawRejected bool
	for _, r := range capH.snapshot() {
		if r.level != slog.LevelInfo || r.msg != "SEER command processed" {
			continue
		}
		if r.attrs["commandId"] == "cmd-res-log" && r.attrs["type"] == "RESUME" && r.attrs["accepted"] == true {
			sawAccepted = true
		}
		if r.attrs["commandId"] == "cmd-bad-loc" && r.attrs["type"] == "MOVE" && r.attrs["accepted"] == false && r.attrs["reason"] != "" {
			sawRejected = true
		}
	}
	if !sawAccepted || !sawRejected {
		t.Fatalf("missing expected command INFO logs: accepted=%v rejected=%v records=%+v", sawAccepted, sawRejected, capH.snapshot())
	}

	// 3. Offline -> Online transitions emit INFO logs.
	capH.reset()
	tr.setConnected(false)
	tr.setConnected(true)
	var sawOffline, sawOnline bool
	for _, r := range capH.snapshot() {
		if r.level == slog.LevelInfo && r.msg == "SEER robot connection state changed" {
			if r.attrs["state"] == "offline" {
				sawOffline = true
			}
			if r.attrs["state"] == "online" {
				sawOnline = true
			}
		}
	}
	if !sawOffline || !sawOnline {
		t.Fatalf("missing offline/online transition INFO logs: offline=%v online=%v records=%+v", sawOffline, sawOnline, capH.snapshot())
	}
}

func TestAdapterEmergencyClassificationAll6CasesAndSlow1012Poll(t *testing.T) {
	dir := t.TempDir()
	statePath := filepath.Join(dir, "state.json")
	bindings, _ := NewStaticBindings(map[string]string{"LOC-B": "LM7"})
	tr := newFakeTransport()
	ad := testAdapter(t, tr, statePath, bindings)
	fakeNow := time.Date(2026, 12, 22, 9, 0, 0, 0, time.UTC)
	ad.now = func() time.Time { return fakeNow }
	ctx := context.Background()

	// --- Case 1: Soft E-Stop ONLY (startup latch AND after EmergencyStop 6004+2000) ---
	ad.PollOnce(ctx)
	if snap := ad.Snapshot(); snap.Status != canonical.StatusEStop || snap.ErrorCode != "SOFT_ESTOP" {
		t.Fatalf("case 1a (startup latch) snapshot = %+v, want ESTOP / SOFT_ESTOP", snap)
	}
	if err := ad.Execute(ctx, canonical.Command{CommandID: "r1", DeviceID: "VAMR-001", Type: canonical.CmdResume}); err != nil {
		t.Fatalf("RESUME startup latch: %v", err)
	}
	if err := ad.EmergencyStop(); err != nil {
		t.Fatalf("EmergencyStop: %v", err)
	}
	// Note: tr.SoftEmergency sets 1100 status.Emergency=true (combined!) while 1012 has emergency=false, soft_emc=true.
	if snap := ad.Snapshot(); snap.Status != canonical.StatusEStop || snap.ErrorCode != "SOFT_ESTOP" {
		t.Fatalf("case 1b (after 6004+2000) snapshot = %+v, want ESTOP / SOFT_ESTOP (not HARDWARE_ESTOP)", snap)
	}

	// --- Case 6a: No flicker during soft E-Stop across repeated polls & concurrent Snapshot() reads ---
	stopSample := make(chan struct{})
	flickerCh := make(chan string, 1)
	var sampleWg sync.WaitGroup
	sampleWg.Add(1)
	go func() {
		defer sampleWg.Done()
		for {
			select {
			case <-stopSample:
				return
			default:
				if code := ad.Snapshot().ErrorCode; code != "SOFT_ESTOP" {
					select {
					case flickerCh <- code:
					default:
					}
				}
			}
		}
	}()
	for i := 0; i < 20; i++ {
		ad.PollOnce(ctx)
	}
	close(stopSample)
	sampleWg.Wait()
	select {
	case bad := <-flickerCh:
		t.Fatalf("case 6a: label flickered during soft E-Stop: got %q, want always SOFT_ESTOP", bad)
	default:
	}

	// --- Case 3: Both soft latched AND hardware E-Stop active -> HARDWARE_ESTOP wins ---
	tr.mu.Lock()
	tr.emergency.Emergency = true
	tr.status.Emergency = true
	tr.mu.Unlock()
	ad.PollOnce(ctx)
	if snap := ad.Snapshot(); snap.Status != canonical.StatusEStop || snap.ErrorCode != "HARDWARE_ESTOP" {
		t.Fatalf("case 3 (both soft+hard) snapshot = %+v, want ESTOP / HARDWARE_ESTOP", snap)
	}

	// --- Case 5a: RESUME rejected while hardware E-Stop is active (when also latched soft) ---
	if err := ad.Execute(ctx, canonical.Command{CommandID: "r-hw-both", DeviceID: "VAMR-001", Type: canonical.CmdResume}); err == nil || !strings.Contains(err.Error(), "hardware emergency stop") {
		t.Fatalf("case 5a RESUME err = %v, want hardware emergency stop rejection", err)
	}

	// --- Case 6b: No flicker during hardware E-Stop ---
	for i := 0; i < 15; i++ {
		ad.PollOnce(ctx)
		if snap := ad.Snapshot(); snap.ErrorCode != "HARDWARE_ESTOP" {
			t.Fatalf("case 6b: label flickered during hardware E-Stop at poll %d: %+v", i, snap)
		}
	}

	// Clear hardware E-Stop and release soft E-Stop -> back to IDLE.
	tr.mu.Lock()
	tr.emergency.Emergency = false
	tr.status.Emergency = tr.emergency.SoftEmc
	tr.mu.Unlock()
	if err := ad.Execute(ctx, canonical.Command{CommandID: "r-clear", DeviceID: "VAMR-001", Type: canonical.CmdResume}); err != nil {
		t.Fatalf("RESUME after hw cleared: %v", err)
	}
	if snap := ad.Snapshot(); snap.Status != canonical.StatusIdle || snap.ErrorCode != "" {
		t.Fatalf("after RESUME clear snapshot = %+v, want IDLE", snap)
	}

	// --- Slow ~1s periodic 1012 poll even when 1100 reports nothing ---
	tr.mu.Lock()
	emBefore := tr.emCalls
	tr.mu.Unlock()
	for i := 0; i < 4; i++ {
		fakeNow = fakeNow.Add(200 * time.Millisecond) // total +800ms < 1s
		ad.PollOnce(ctx)
	}
	tr.mu.Lock()
	emMid := tr.emCalls
	tr.mu.Unlock()
	if emMid != emBefore {
		t.Fatalf("expected no extra 1012 calls before 1s interval: before=%d mid=%d", emBefore, emMid)
	}

	// --- Case 2: Hardware E-Stop ONLY while NOT latched soft (even if 1100 reports nothing yet!) ---
	tr.mu.Lock()
	tr.emergency.Emergency = true
	tr.status.Emergency = false // simulate 1100 reporting nothing; slow 1s 1012 poll MUST still catch it!
	tr.mu.Unlock()
	fakeNow = fakeNow.Add(250 * time.Millisecond) // total +1050ms >= 1s
	ad.PollOnce(ctx)
	tr.mu.Lock()
	emAfter := tr.emCalls
	tr.mu.Unlock()
	if emAfter != emBefore+1 {
		t.Fatalf("expected 1 slow periodic 1012 call at >=1s: before=%d after=%d", emBefore, emAfter)
	}
	if snap := ad.Snapshot(); snap.Status != canonical.StatusEStop || snap.ErrorCode != "HARDWARE_ESTOP" {
		t.Fatalf("case 2 (hard only, unlatched) snapshot = %+v, want ESTOP / HARDWARE_ESTOP", snap)
	}

	// --- Case 5b: RESUME rejected with clear hardware reason even when NOT latched soft ---
	if err := ad.Execute(ctx, canonical.Command{CommandID: "r-hw-only", DeviceID: "VAMR-001", Type: canonical.CmdResume}); err == nil || !strings.Contains(err.Error(), "hardware emergency stop") {
		t.Fatalf("case 5b RESUME (unlatched + hard E-Stop) err = %v, want hardware emergency stop rejection", err)
	}

	// Clear physical emergency -> stays latched in SOFT_ESTOP until explicit RESUME -> then IDLE!
	tr.mu.Lock()
	tr.emergency.Emergency = false
	tr.status.Emergency = false
	tr.mu.Unlock()
	fakeNow = fakeNow.Add(1100 * time.Millisecond)
	ad.PollOnce(ctx)
	if snap := ad.Snapshot(); snap.Status != canonical.StatusEStop || snap.ErrorCode != "SOFT_ESTOP" {
		t.Fatalf("after hardware E-Stop cleared must stay latched in SOFT_ESTOP: %+v", snap)
	}
	if err := ad.Execute(ctx, canonical.Command{CommandID: "r-after-hw-only", DeviceID: "VAMR-001", Type: canonical.CmdResume}); err != nil {
		t.Fatalf("RESUME after hardware E-Stop cleared: %v", err)
	}
	if snap := ad.Snapshot(); snap.Status != canonical.StatusIdle {
		t.Fatalf("expected IDLE after explicit RESUME: %+v", snap)
	}

	// --- Case 4: 1012 read error OR expiry -> NEVER reports SOFT_ESTOP; reports ESTOP_STATUS_UNKNOWN & rejects RESUME ---
	if err := ad.EmergencyStop(); err != nil {
		t.Fatalf("EmergencyStop for case 4: %v", err)
	}
	// 4a: 1012 returns an error on poll -> ESTOP_STATUS_UNKNOWN (never SOFT_ESTOP) and RESUME rejected!
	tr.mu.Lock()
	tr.emErr = errors.New("1012 read timeout")
	tr.mu.Unlock()
	ad.PollOnce(ctx)
	if snap := ad.Snapshot(); snap.Status != canonical.StatusEStop || snap.ErrorCode != "ESTOP_STATUS_UNKNOWN" {
		t.Fatalf("case 4a (1012 read error) snapshot = %+v, want ESTOP / ESTOP_STATUS_UNKNOWN", snap)
	}
	if err := ad.Execute(ctx, canonical.Command{CommandID: "r-1012-err", DeviceID: "VAMR-001", Type: canonical.CmdResume}); err == nil || !strings.Contains(err.Error(), "1012") {
		t.Fatalf("case 4a RESUME while 1012 failing err = %v, want rejection citing 1012", err)
	}

	// 4b: Recover 1012 -> SOFT_ESTOP; then expire 1012 timestamp while keeping 1100 fresh -> ESTOP_STATUS_UNKNOWN!
	tr.mu.Lock()
	tr.emErr = nil
	tr.mu.Unlock()
	ad.PollOnce(ctx)
	if snap := ad.Snapshot(); snap.ErrorCode != "SOFT_ESTOP" {
		t.Fatalf("expected SOFT_ESTOP after 1012 recovery: %+v", snap)
	}
	// Simulate 1012 having expired (> emergencyStaleAfter) while 1100 is fresh.
	ad.mu.Lock()
	ad.lastEmOK = fakeNow.Add(-ad.emergencyStaleAfter() - time.Millisecond)
	ad.mu.Unlock()
	if snap := ad.Snapshot(); snap.ErrorCode != "ESTOP_STATUS_UNKNOWN" {
		t.Fatalf("case 4b (1012 expired) snapshot = %+v, want ESTOP_STATUS_UNKNOWN (never SOFT_ESTOP)", snap)
	}
}

func TestAdapterHardwareEStopAutoLatchRestartMidTaskFlickerAndStrictResume(t *testing.T) {
	dir := t.TempDir()
	statePath := filepath.Join(dir, "state.json")
	bindings, _ := NewStaticBindings(map[string]string{"LOC-B": "LM7"})
	tr := newFakeTransport()
	capH := newSharedCaptureHandler()

	st0, _ := OpenStateStore(statePath)
	_ = st0.SetSoftEStopLatched(false)

	makeAdapter := func(path string) *Adapter {
		st, _ := OpenStateStore(path)
		ad, err := NewAdapter(AdapterConfig{
			Ref:                   canonical.DeviceRef{Site: "SITE01", Zone: "ZONE_A", Class: "amr", ID: "VAMR-001"},
			PollInterval:          50 * time.Millisecond,
			EmergencyPollInterval: 50 * time.Millisecond,
			StaleAfter:            500 * time.Millisecond,
		}, tr, bindings, st, slog.New(capH))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = ad.Close() })
		return ad
	}

	ad := makeAdapter(statePath)
	ctx := context.Background()
	ad.PollOnce(ctx)
	if snap := ad.Snapshot(); snap.Status != canonical.StatusIdle {
		t.Fatalf("initial snapshot = %+v, want IDLE", snap)
	}

	// --- (a) Hardware E-Stop ON then OFF while unlatched -> latches internally (NO 6004 sent!),
	//         stays SOFT_ESTOP (never auto-IDLE), persists trace & logs, then RESUME succeeds ---
	tr.mu.Lock()
	tr.emergency.DriverEmc = true
	tr.status.DriverEmc = true
	tr.mu.Unlock()
	ad.PollOnce(ctx)
	if snap := ad.Snapshot(); snap.Status != canonical.StatusEStop || snap.ErrorCode != "HARDWARE_ESTOP" {
		t.Fatalf("(a) during driver_emc=true snapshot = %+v, want HARDWARE_ESTOP", snap)
	}
	if len(tr.softCalls) != 0 {
		t.Fatalf("(a) hardware E-Stop auto-latch must NOT send 6004: softCalls=%v", tr.softCalls)
	}

	tr.mu.Lock()
	tr.emergency.DriverEmc = false
	tr.status.DriverEmc = false
	tr.mu.Unlock()
	ad.PollOnce(ctx)
	if snap := ad.Snapshot(); snap.Status != canonical.StatusEStop || snap.ErrorCode != "SOFT_ESTOP" {
		t.Fatalf("(a) after driver_emc=false must stay SOFT_ESTOP (not IDLE): %+v", snap)
	}

	// Verify durable state trace & INFO logs for DETECTED + CLEARED.
	reloaded, err := OpenStateStore(statePath)
	if err != nil {
		t.Fatalf("reopen state: %v", err)
	}
	if !reloaded.SoftEStopLatched() || !reloaded.HardwareEStopPending() || reloaded.LastHardwareEStopAt() == nil {
		t.Fatalf("expected durable latch + hardware E-Stop pending trace, got latched=%v pending=%v at=%v",
			reloaded.SoftEStopLatched(), reloaded.HardwareEStopPending(), reloaded.LastHardwareEStopAt())
	}
	var sawDetectedLog, sawClearedLog bool
	for _, r := range capH.snapshot() {
		if r.level == slog.LevelInfo && r.attrs["event"] == "HARDWARE_ESTOP_DETECTED" {
			sawDetectedLog = true
		}
		if r.level == slog.LevelInfo && r.attrs["event"] == "HARDWARE_ESTOP_CLEARED" {
			sawClearedLog = true
		}
	}
	if !sawDetectedLog || !sawClearedLog {
		t.Fatalf("expected INFO logs for DETECTED and CLEARED: detected=%v cleared=%v", sawDetectedLog, sawClearedLog)
	}

	// --- (b1) Restart adapter right AFTER hardware E-Stop cleared -> still latched & remembers trace ---
	adAfterClear := makeAdapter(statePath)
	adAfterClear.PollOnce(ctx)
	if snap := adAfterClear.Snapshot(); snap.Status != canonical.StatusEStop || snap.ErrorCode != "SOFT_ESTOP" {
		t.Fatalf("(b1) restart after hw clear snapshot = %+v, want SOFT_ESTOP", snap)
	}
	if !adAfterClear.state.HardwareEStopPending() || len(adAfterClear.state.HardwareEStopEvents()) < 2 {
		t.Fatalf("(b1) durable hw E-Stop trace lost across restart: events=%+v", adAfterClear.state.HardwareEStopEvents())
	}
	if err := adAfterClear.Execute(ctx, canonical.Command{CommandID: "res-a", DeviceID: "VAMR-001", Type: canonical.CmdResume}); err != nil {
		t.Fatalf("(a) RESUME after hw clear: %v", err)
	}
	if snap := adAfterClear.Snapshot(); snap.Status != canonical.StatusIdle {
		t.Fatalf("(a) after RESUME snapshot = %+v, want IDLE", snap)
	}
	if len(tr.softCalls) != 0 {
		t.Fatalf("internal latch RESUME should not send unnecessary 6004 when soft_emc=false: softCalls=%v", tr.softCalls)
	}

	// --- (b2) Restart adapter WHILE hardware E-Stop is active (starting from unlatched file) ---
	tr.mu.Lock()
	tr.emergency.Emergency = true
	tr.status.Emergency = true
	tr.mu.Unlock()
	adDuringHW := makeAdapter(statePath)
	adDuringHW.PollOnce(ctx)
	if !adDuringHW.state.SoftEStopLatched() || !adDuringHW.state.HardwareEStopPending() {
		t.Fatal("(b2) restart while hw E-Stop active must auto-latch durably")
	}
	tr.mu.Lock()
	tr.emergency.Emergency = false
	tr.status.Emergency = false
	tr.mu.Unlock()
	adDuringHW.PollOnce(ctx)
	if snap := adDuringHW.Snapshot(); snap.ErrorCode != "SOFT_ESTOP" {
		t.Fatalf("(b2) after clearing hw E-Stop must remain latched SOFT_ESTOP: %+v", snap)
	}
	_ = adDuringHW.Execute(ctx, canonical.Command{CommandID: "res-b2", DeviceID: "VAMR-001", Type: canonical.CmdResume})

	// --- (c) Hardware E-Stop ON then OFF mid-mission -> cancels active mission via 3003,
	//         logs + persists TASK_CANCELED, mission does NOT resume ---
	capH.reset()
	if err := adDuringHW.Execute(ctx, canonical.Command{CommandID: "m-c", DeviceID: "VAMR-001", Type: canonical.CmdMove, Params: map[string]any{"locationId": "LOC-B"}}); err != nil {
		t.Fatalf("(c) MOVE: %v", err)
	}
	tr.mu.Lock()
	cancelsBefore := tr.cancelCalls
	tr.emergency.DriverEmc = true
	tr.status.DriverEmc = true
	tr.status.IsStop = true
	tr.status.VX = 0
	tr.mu.Unlock()
	adDuringHW.PollOnce(ctx)

	if tr.cancelCalls <= cancelsBefore {
		t.Fatal("(c) expected adapter to send 3003 CancelNavigation when hardware E-Stop detected mid-mission")
	}
	var sawTaskCanceledLog bool
	for _, r := range capH.snapshot() {
		if r.level == slog.LevelInfo && r.attrs["event"] == "HARDWARE_ESTOP_TASK_CANCELED" {
			sawTaskCanceledLog = true
		}
	}
	if !sawTaskCanceledLog {
		t.Fatalf("(c) expected INFO log for HARDWARE_ESTOP_TASK_CANCELED, got %+v", capH.snapshot())
	}
	reloadedC, _ := OpenStateStore(statePath)
	foundCanceledTrace := false
	for _, ev := range reloadedC.HardwareEStopEvents() {
		if ev.Event == "TASK_CANCELED" && ev.CanceledTarget == "LM7" {
			foundCanceledTrace = true
		}
	}
	if !foundCanceledTrace {
		t.Fatalf("(c) expected durable TASK_CANCELED trace for LM7, got %+v", reloadedC.HardwareEStopEvents())
	}

	// Release hardware E-Stop -> mission stays CANCELED (not RUNNING), adapter stays SOFT_ESTOP!
	tr.mu.Lock()
	tr.emergency.DriverEmc = false
	tr.status.DriverEmc = false
	tr.mu.Unlock()
	adDuringHW.PollOnce(ctx)
	if snap := adDuringHW.Snapshot(); snap.ErrorCode != "SOFT_ESTOP" || snap.JobState == "RUNNING" || !snap.Stopped {
		t.Fatalf("(c) after hw release mid-task snapshot = %+v, want SOFT_ESTOP + not RUNNING + Stopped=true", snap)
	}
	_ = adDuringHW.Execute(ctx, canonical.Command{CommandID: "res-c", DeviceID: "VAMR-001", Type: canonical.CmdResume})

	// --- (d) Flickering hardware E-Stop (ON for 1 poll, OFF immediately on next poll) still latches ---
	tr.mu.Lock()
	tr.emergency.DriverEmc = true
	tr.status.DriverEmc = true
	tr.mu.Unlock()
	adDuringHW.PollOnce(ctx)
	tr.mu.Lock()
	tr.emergency.DriverEmc = false
	tr.status.DriverEmc = false
	tr.mu.Unlock()
	adDuringHW.PollOnce(ctx)
	if snap := adDuringHW.Snapshot(); snap.Status != canonical.StatusEStop || snap.ErrorCode != "SOFT_ESTOP" {
		t.Fatalf("(d) flickering hw E-Stop must remain latched SOFT_ESTOP: %+v", snap)
	}

	// --- Strict RESUME checks: (1) cleans residual 1100/1110 task or rejects with both statuses;
	//     (3) reads FRESH 1012 right before releasing latch ---
	// First: sticky residual task -> RESUME MUST reject citing BOTH 1100 and 1110 and preserve latch!
	tr.mu.Lock()
	tr.status.TaskStatus = TaskStatusRunning
	tr.status.TargetID = "LM7"
	tr.status.IsStop = false
	tr.taskStatus.Package.TaskStatusList = []TaskStatusItem{{TaskID: "sticky-res", Status: TaskStatusRunning}}
	tr.onTaskRead = func() {
		tr.mu.Lock()
		tr.status.TaskStatus = TaskStatusRunning
		tr.status.IsStop = false
		tr.taskStatus.Package.TaskStatusList = []TaskStatusItem{{TaskID: "sticky-res", Status: TaskStatusRunning}}
		tr.mu.Unlock()
	}
	tr.mu.Unlock()
	err = adDuringHW.Execute(ctx, canonical.Command{CommandID: "res-sticky", DeviceID: "VAMR-001", Type: canonical.CmdResume})
	if err == nil || !strings.Contains(err.Error(), "1100:") || !strings.Contains(err.Error(), "1110:") {
		t.Fatalf("RESUME with uncleanable residual task err = %v, want rejection citing 1100 and 1110", err)
	}
	if !adDuringHW.state.SoftEStopLatched() {
		t.Fatal("latch must remain set when RESUME cannot clear residual task")
	}

	// Second: cleanable residual task -> RESUME sends 3003, verifies 1100+1110 clean & is_stop=true,
	// AND if fresh 1012 right before release reports driver_emc=true -> rejects RESUME & preserves latch!
	tr.mu.Lock()
	tr.onTaskRead = nil
	tr.status.TaskStatus = TaskStatusRunning
	tr.status.IsStop = false
	tr.taskStatus.Package.TaskStatusList = []TaskStatusItem{{TaskID: "res-clean", Status: TaskStatusRunning}}
	tr.onCancel = func(context.Context) error {
		// Hardware E-Stop re-triggers RIGHT AFTER 3003 cleanup, before final 1012 read!
		tr.mu.Lock()
		tr.emergency.DriverEmc = true
		tr.status.DriverEmc = true
		tr.mu.Unlock()
		return nil
	}
	tr.mu.Unlock()
	err = adDuringHW.Execute(ctx, canonical.Command{CommandID: "res-fresh-1012-fail", DeviceID: "VAMR-001", Type: canonical.CmdResume})
	if err == nil || !strings.Contains(err.Error(), "hardware emergency stop") {
		t.Fatalf("RESUME when fresh pre-release 1012 detects hw E-Stop err = %v, want hardware E-Stop rejection", err)
	}
	if !adDuringHW.state.SoftEStopLatched() {
		t.Fatal("latch must remain set when fresh 1012 right before release detects hardware E-Stop")
	}

	// Clear hardware E-Stop & hook -> RESUME now cleans & releases cleanly!
	tr.mu.Lock()
	tr.onCancel = nil
	tr.emergency.DriverEmc = false
	tr.status.DriverEmc = false
	tr.mu.Unlock()
	if err := adDuringHW.Execute(ctx, canonical.Command{CommandID: "res-final-ok", DeviceID: "VAMR-001", Type: canonical.CmdResume}); err != nil {
		t.Fatalf("final RESUME failed: %v", err)
	}
	if snap := adDuringHW.Snapshot(); snap.Status != canonical.StatusIdle {
		t.Fatalf("final snapshot = %+v, want IDLE", snap)
	}
}
