package asrs

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"smartfactory/pkg/canonical"
)

type fakePLC struct {
	mu        sync.Mutex
	connected bool
	snap      Snapshot
	readErr   error
	writeErr  error
}

func readyPLC() *fakePLC {
	return &fakePLC{
		connected: true,
		snap: Snapshot{
			AutoMode: true, AutoRunning: true, GantryReady: true,
			NumberRow: 10, NumberLevel: 5,
		},
	}
}

func (f *fakePLC) Connect(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.connected = true
	return nil
}

func (f *fakePLC) IsConnected() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.connected
}

func (f *fakePLC) ReadSnapshot() (Snapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.connected {
		return Snapshot{}, errors.New("disconnected")
	}
	if f.readErr != nil {
		return Snapshot{}, f.readErr
	}
	return f.snap, nil
}

func (f *fakePLC) WriteGroupI(mutate func(g *GroupI)) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.connected {
		return errors.New("disconnected")
	}
	if f.writeErr != nil {
		return f.writeErr
	}
	mutate(&f.snap.GroupI)
	return nil
}

func (f *fakePLC) Close() error { return nil }

func newTestAdapter(t *testing.T, p *fakePLC) *Adapter {
	t.Helper()
	ref := canonical.DeviceRef{Site: "S", Zone: "Z", Class: "asrs", ID: "GANTRY_001"}
	a, err := NewAdapter(Config{Ref: ref, PollInterval: 50 * time.Millisecond, ClockTimeout: 1500 * time.Millisecond}, p, nil)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func TestClockEchoAndTimeout(t *testing.T) {
	p := readyPLC()
	a := newTestAdapter(t, p)
	t0 := time.Unix(1000, 0)

	p.snap.Clock1Hz = true
	a.StepOnce(t0)
	if !p.snap.GroupI.ClockSendPLC {
		t.Fatal("ClockSendPLC not echoed on first poll")
	}
	if s := a.Snapshot(); s.Status != canonical.StatusIdle || !s.Stopped {
		t.Fatalf("unexpected initial snapshot: %+v", s)
	}

	// Freeze clock past timeout.
	a.StepOnce(t0.Add(2 * time.Second))
	if s := a.Snapshot(); s.Status != canonical.StatusError || s.ErrorCode != "PLC_CLOCK_TIMEOUT" || s.Stopped {
		t.Fatalf("expected PLC_CLOCK_TIMEOUT, got %+v", s)
	}
	if err := a.Execute(context.Background(), canonical.Command{
		CommandID: "c1", DeviceID: "GANTRY_001", Type: canonical.CmdInbound,
		Params: map[string]any{"row": 1, "rack": 1, "level": 1},
	}); err == nil {
		t.Fatal("command accepted during clock timeout")
	}

	// Resume clock edge -> recovers.
	p.snap.Clock1Hz = false
	a.StepOnce(t0.Add(2100 * time.Millisecond))
	if p.snap.GroupI.ClockSendPLC {
		t.Fatal("ClockSendPLC did not toggle to false")
	}
	if s := a.Snapshot(); s.Status != canonical.StatusIdle {
		t.Fatalf("did not recover after clock edge: %+v", s)
	}
}

func TestInboundOutboundCancelAndAckClear(t *testing.T) {
	p := readyPLC()
	a := newTestAdapter(t, p)
	t0 := time.Unix(1000, 0)
	a.StepOnce(t0)

	// Inbound
	if err := a.Execute(context.Background(), canonical.Command{
		CommandID: "in1", DeviceID: "GANTRY_001", Type: canonical.CmdInbound,
		Params: map[string]any{"row": 3, "rack": 2, "level": 4},
	}); err != nil {
		t.Fatalf("inbound: %v", err)
	}
	if !p.snap.GroupI.StorageInRequest || p.snap.GroupI.StorageInRow != 3 || p.snap.GroupI.StorageInRack != 2 || p.snap.GroupI.StorageInLevel != 4 {
		t.Fatalf("GroupI inbound wrong: %+v", p.snap.GroupI)
	}

	// PLC raises Ack + Active -> adapter clears request bit & reports BUSY.
	p.snap.StorageInAck = true
	p.snap.StorageInActive = true
	p.snap.PositionGantryMM = 1200
	p.snap.PositionLifterMM = 800
	a.StepOnce(t0.Add(100 * time.Millisecond))
	if p.snap.GroupI.StorageInRequest {
		t.Fatal("StorageInRequest not cleared after Ack")
	}
	if s := a.Snapshot(); s.Status != canonical.StatusBusy || s.Stopped || s.YMM != 1200 || s.ZMM != 800 || s.JobState != "INBOUND_ACTIVE" {
		t.Fatalf("busy snapshot: %+v", s)
	}

	// Reject second job while busy.
	if err := a.Execute(context.Background(), canonical.Command{
		CommandID: "out1", DeviceID: "GANTRY_001", Type: canonical.CmdOutbound,
		Params: map[string]any{"row": 1, "rack": 1, "level": 1},
	}); err == nil {
		t.Fatal("outbound accepted while busy")
	}

	// Cancel active job.
	if err := a.Execute(context.Background(), canonical.Command{
		CommandID: "can1", DeviceID: "GANTRY_001", Type: canonical.CmdCancel,
	}); err != nil {
		t.Fatalf("cancel: %v", err)
	}
	if !p.snap.GroupI.CancelRequest {
		t.Fatal("CancelRequest not set")
	}
	p.snap.CancelAck = true
	p.snap.StorageInActive = false
	a.StepOnce(t0.Add(200 * time.Millisecond))
	if p.snap.GroupI.CancelRequest {
		t.Fatal("CancelRequest not cleared after CancelAck")
	}

	// Outbound bounds check + success.
	if err := a.Execute(context.Background(), canonical.Command{
		CommandID: "oob", DeviceID: "GANTRY_001", Type: canonical.CmdOutbound,
		Params: map[string]any{"row": 99, "rack": 1, "level": 1},
	}); err == nil {
		t.Fatal("out-of-range row accepted")
	}
	if err := a.Execute(context.Background(), canonical.Command{
		CommandID: "out2", DeviceID: "GANTRY_001", Type: canonical.CmdOutbound,
		Params: map[string]any{"row": 2, "rack": 1, "level": 5, "area": 1},
	}); err != nil {
		t.Fatalf("outbound: %v", err)
	}
	if !p.snap.GroupI.StorageOutRequest || p.snap.GroupI.StorageOutArea != 1 {
		t.Fatalf("GroupI outbound wrong: %+v", p.snap.GroupI)
	}
}

func TestEmergencyStopCancelsActiveJobAndLatches(t *testing.T) {
	p := readyPLC()
	a := newTestAdapter(t, p)
	t0 := time.Unix(1000, 0)
	p.snap.StorageInActive = true
	a.StepOnce(t0)

	if err := a.EmergencyStop(); err != nil {
		t.Fatal(err)
	}
	if !p.snap.GroupI.CancelRequest {
		t.Fatal("EmergencyStop did not assert CancelRequest on active job")
	}
	// Still busy -> Stopped must honestly be false!
	if s := a.Snapshot(); s.Status != canonical.StatusEStop || s.Stopped {
		t.Fatalf("expected ESTOP with Stopped=false while PLC still active: %+v", s)
	}
	// PLC finishes halting -> Stopped becomes true while still latched in ESTOP.
	p.snap.StorageInActive = false
	a.StepOnce(t0.Add(100 * time.Millisecond))
	if s := a.Snapshot(); s.Status != canonical.StatusEStop || !s.Stopped {
		t.Fatalf("expected ESTOP with Stopped=true once PLC idle: %+v", s)
	}
	// Latched: new INBOUND rejected until RESUME.
	if err := a.Execute(context.Background(), canonical.Command{
		CommandID: "in", DeviceID: "GANTRY_001", Type: canonical.CmdInbound,
		Params: map[string]any{"row": 1, "rack": 1, "level": 1},
	}); err == nil {
		t.Fatal("INBOUND accepted during E-Stop latch")
	}
	if err := a.Execute(context.Background(), canonical.Command{
		CommandID: "res", DeviceID: "GANTRY_001", Type: canonical.CmdResume,
	}); err != nil {
		t.Fatalf("RESUME: %v", err)
	}
	if s := a.Snapshot(); s.Status != canonical.StatusIdle {
		t.Fatalf("expected IDLE after RESUME: %+v", s)
	}
}

func TestFaultErrorCodeSurfaced(t *testing.T) {
	p := readyPLC()
	a := newTestAdapter(t, p)
	p.snap.GantryReady = false
	p.snap.ErrorWords[0] = 1 << 1 // Error_02
	a.StepOnce(time.Unix(1000, 0))
	if s := a.Snapshot(); s.Status != canonical.StatusError || s.ErrorCode != "Error_02" {
		t.Fatalf("fault snapshot: %+v", s)
	}
}
