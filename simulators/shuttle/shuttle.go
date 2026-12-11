// Package shuttle provides a goroutine-driven 4-way shuttle simulator
// implementing adaptersdk.Adapter for development and automated tests.
package shuttle

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sync"
	"time"

	"smartfactory/pkg/canonical"
)

// ShuttleClass is the device class segment used by virtual shuttles.
const ShuttleClass = "shuttle"

// VirtualShuttle is a 4-way shuttle model: it moves in straight lines at a
// constant speed and can lift. Physics are advanced by Advance (deterministic
// in tests) or by the background loop started in Connect.
type VirtualShuttle struct {
	ref     canonical.DeviceRef
	speed   float64 // mm/s
	step    time.Duration
	mu      sync.Mutex
	x, y    float64
	tx, ty  float64
	moving  bool
	lifted  bool
	estop   bool
	battery int
}

// NewVirtualShuttle places a shuttle at (x, y) mm. speedMMPerSec must be > 0.
func NewVirtualShuttle(ref canonical.DeviceRef, x, y, speedMMPerSec float64, step time.Duration) (*VirtualShuttle, error) {
	if speedMMPerSec <= 0 || step <= 0 {
		return nil, errors.New("simulator: speed and step must be > 0")
	}
	return &VirtualShuttle{ref: ref, speed: speedMMPerSec, step: step, x: x, y: y, tx: x, ty: y, battery: 100}, nil
}

// Ref implements adaptersdk.Adapter.
func (v *VirtualShuttle) Ref() canonical.DeviceRef { return v.ref }

// Connect starts the physics loop until ctx is cancelled.
func (v *VirtualShuttle) Connect(ctx context.Context) error {
	go func() {
		t := time.NewTicker(v.step)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				v.Advance(v.step)
			}
		}
	}()
	return nil
}

// Execute implements adaptersdk.Adapter.
func (v *VirtualShuttle) Execute(_ context.Context, c canonical.Command) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	if c.Type == canonical.CmdResume {
		v.estop = false
		return nil
	}
	if v.estop {
		return errors.New("device in emergency stop; send RESUME")
	}
	switch c.Type {
	case canonical.CmdMove:
		v.tx, _ = c.Float("x")
		v.ty, _ = c.Float("y")
		v.moving = v.tx != v.x || v.ty != v.y
	case canonical.CmdLift:
		if v.moving {
			return errors.New("cannot lift while moving")
		}
		v.lifted, _ = c.Bool("up")
	case canonical.CmdStop:
		v.tx, v.ty, v.moving = v.x, v.y, false
	default:
		return fmt.Errorf("unsupported command %s", c.Type)
	}
	return nil
}

// EmergencyStop halts motion immediately and latches until RESUME.
func (v *VirtualShuttle) EmergencyStop() error {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.estop, v.moving = true, false
	v.tx, v.ty = v.x, v.y
	return nil
}

// Advance moves the shuttle for dt of simulated time.
func (v *VirtualShuttle) Advance(dt time.Duration) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if !v.moving {
		return
	}
	dx, dy := v.tx-v.x, v.ty-v.y
	dist := math.Hypot(dx, dy)
	reach := v.speed * dt.Seconds()
	if dist <= reach {
		v.x, v.y, v.moving = v.tx, v.ty, false
		return
	}
	v.x += dx / dist * reach
	v.y += dy / dist * reach
}

// Snapshot implements adaptersdk.Adapter.
func (v *VirtualShuttle) Snapshot() canonical.Telemetry {
	v.mu.Lock()
	defer v.mu.Unlock()
	st := canonical.StatusIdle
	switch {
	case v.estop:
		st = canonical.StatusEStop
	case v.moving:
		st = canonical.StatusBusy
	}
	return canonical.Telemetry{
		DeviceID: v.ref.ID, Status: st, XMM: v.x, YMM: v.y,
		Lifted: v.lifted, Battery: v.battery, Stopped: !v.moving,
	}
}

// Close implements adaptersdk.Adapter.
func (v *VirtualShuttle) Close() error { return nil }
