package shuttle

import (
	"context"
	"testing"
	"time"

	"smartfactory/pkg/canonical"
)

func newShuttle(t *testing.T) *VirtualShuttle {
	t.Helper()
	ref := canonical.DeviceRef{Site: "S", Zone: "Z", Class: ShuttleClass, ID: "SH1"}
	v, err := NewVirtualShuttle(ref, 0, 0, 1000, 10*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func move(x, y float64) canonical.Command {
	return canonical.Command{CommandID: "c", DeviceID: "SH1", Type: canonical.CmdMove, Params: map[string]any{"x": x, "y": y}}
}

func TestNewVirtualShuttleRejectsBadArgs(t *testing.T) {
	if _, err := NewVirtualShuttle(canonical.DeviceRef{}, 0, 0, 0, time.Second); err == nil {
		t.Error("zero speed accepted")
	}
	if _, err := NewVirtualShuttle(canonical.DeviceRef{}, 0, 0, 1, 0); err == nil {
		t.Error("zero step accepted")
	}
}

func TestMoveReachesTarget(t *testing.T) {
	v := newShuttle(t)
	if err := v.Execute(context.Background(), move(3000, 4000)); err != nil {
		t.Fatal(err)
	}
	if s := v.Snapshot(); s.Status != canonical.StatusBusy || s.Stopped {
		t.Fatalf("after MOVE: %+v", s)
	}
	v.Advance(2500 * time.Millisecond) // 2500 of 5000 mm
	if s := v.Snapshot(); s.XMM < 1499 || s.XMM > 1501 || s.YMM < 1999 || s.YMM > 2001 {
		t.Fatalf("midpoint = (%v,%v)", s.XMM, s.YMM)
	}
	v.Advance(5 * time.Second)
	if s := v.Snapshot(); s.XMM != 3000 || s.YMM != 4000 || s.Status != canonical.StatusIdle || !s.Stopped {
		t.Fatalf("arrival: %+v", s)
	}
}

func TestEmergencyStopLatchesUntilResume(t *testing.T) {
	v := newShuttle(t)
	_ = v.Execute(context.Background(), move(1000, 0))
	v.Advance(500 * time.Millisecond)
	_ = v.EmergencyStop()
	if s := v.Snapshot(); s.Status != canonical.StatusEStop || !s.Stopped || s.XMM != 500 {
		t.Fatalf("after estop: %+v", s)
	}
	v.Advance(time.Second)
	if s := v.Snapshot(); s.XMM != 500 {
		t.Fatalf("moved during estop: %v", s.XMM)
	}
	if err := v.Execute(context.Background(), move(0, 0)); err == nil {
		t.Fatal("MOVE accepted during estop")
	}
	if err := v.Execute(context.Background(), canonical.Command{Type: canonical.CmdResume}); err != nil {
		t.Fatal(err)
	}
	if err := v.Execute(context.Background(), move(0, 0)); err != nil {
		t.Fatalf("MOVE after resume: %v", err)
	}
}

func TestLiftRules(t *testing.T) {
	v := newShuttle(t)
	lift := func(up bool) canonical.Command {
		return canonical.Command{Type: canonical.CmdLift, Params: map[string]any{"up": up}}
	}
	if err := v.Execute(context.Background(), lift(true)); err != nil || !v.Snapshot().Lifted {
		t.Fatalf("lift up failed: %v", err)
	}
	_ = v.Execute(context.Background(), move(100, 0))
	if err := v.Execute(context.Background(), lift(false)); err == nil {
		t.Fatal("lift accepted while moving")
	}
}

func TestStopHaltsMotion(t *testing.T) {
	v := newShuttle(t)
	_ = v.Execute(context.Background(), move(1000, 0))
	v.Advance(100 * time.Millisecond)
	_ = v.Execute(context.Background(), canonical.Command{Type: canonical.CmdStop})
	v.Advance(time.Second)
	if s := v.Snapshot(); s.XMM != 100 || s.Status != canonical.StatusIdle {
		t.Fatalf("after STOP: %+v", s)
	}
}
