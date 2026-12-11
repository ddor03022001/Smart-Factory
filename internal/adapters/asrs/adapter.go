package asrs

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"smartfactory/pkg/canonical"
)

// Config configures the AS/RS Gantry canonical adapter.
type Config struct {
	Ref            canonical.DeviceRef
	PollInterval   time.Duration
	ReconnectDelay time.Duration
	ClockTimeout   time.Duration
}

// Adapter bridges one AS/RS Gantry PLC (DB999) to adaptersdk.Adapter.
type Adapter struct {
	cfg Config
	plc Transport
	log *slog.Logger

	mu             sync.Mutex
	hasSnap        bool
	snap           Snapshot
	moving         bool
	estop          bool
	hbInitialized  bool
	hbLastClock    bool
	hbLastEdgeTime time.Time
	hbAlive        bool
}

// NewAdapter validates cfg and binds it to plc.
func NewAdapter(cfg Config, plc Transport, log *slog.Logger) (*Adapter, error) {
	if err := cfg.Ref.Validate(); err != nil {
		return nil, err
	}
	if plc == nil {
		return nil, errors.New("asrs: transport is required")
	}
	if cfg.PollInterval <= 0 {
		cfg.PollInterval = 200 * time.Millisecond
	}
	if cfg.ReconnectDelay <= 0 {
		cfg.ReconnectDelay = 2 * time.Second
	}
	if cfg.ClockTimeout <= 0 {
		cfg.ClockTimeout = 1500 * time.Millisecond
	}
	if log == nil {
		log = slog.Default()
	}
	return &Adapter{cfg: cfg, plc: plc, log: log.With("device", cfg.Ref.ID)}, nil
}

// Ref implements adaptersdk.Adapter.
func (a *Adapter) Ref() canonical.DeviceRef { return a.cfg.Ref }

// Connect tries an initial PLC dial (non-fatal if offline) and runs the poll/reconnect loop until ctx is cancelled.
func (a *Adapter) Connect(ctx context.Context) error {
	if err := a.plc.Connect(ctx); err != nil {
		a.log.Warn("initial PLC connect failed; will retry", "err", err)
	} else {
		a.StepOnce(time.Now())
	}
	go a.loop(ctx)
	return nil
}

func (a *Adapter) loop(ctx context.Context) {
	t := time.NewTicker(a.cfg.PollInterval)
	defer t.Stop()
	var lastDial time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			if !a.plc.IsConnected() {
				if now.Sub(lastDial) < a.cfg.ReconnectDelay {
					continue
				}
				lastDial = now
				if err := a.plc.Connect(ctx); err != nil {
					a.resetHeartbeat()
					continue
				}
				a.resetHeartbeat()
			}
			a.StepOnce(now)
		}
	}
}

// StepOnce runs one deterministic poll, Clock 1Hz echo, and Ack-clear cycle.
func (a *Adapter) StepOnce(now time.Time) {
	snap, err := a.plc.ReadSnapshot()
	if err != nil {
		a.resetHeartbeat()
		return
	}

	var needEcho, echoVal bool
	var clearIn, clearOut, clearCancel bool

	a.mu.Lock()
	if a.hasSnap {
		a.moving = snap.PositionGantryMM != a.snap.PositionGantryMM || snap.PositionLifterMM != a.snap.PositionLifterMM
	} else {
		a.moving = false
	}
	a.snap = snap
	a.hasSnap = true

	// 1. Clock 1Hz watchdog & echo.
	if !a.hbInitialized {
		a.hbInitialized = true
		a.hbLastClock = snap.Clock1Hz
		a.hbLastEdgeTime = now
		a.hbAlive = true
		needEcho, echoVal = true, snap.Clock1Hz
	} else if snap.Clock1Hz != a.hbLastClock {
		a.hbLastClock = snap.Clock1Hz
		a.hbLastEdgeTime = now
		a.hbAlive = true
		needEcho, echoVal = true, snap.Clock1Hz
	} else if a.hbAlive && now.Sub(a.hbLastEdgeTime) > a.cfg.ClockTimeout {
		a.hbAlive = false
	}

	// 2. Drop Group I request bits after PLC Ack or fault.
	clearIn = snap.GroupI.StorageInRequest && (snap.StorageInAck || !snap.GantryReady)
	clearOut = snap.GroupI.StorageOutRequest && (snap.StorageOutAck || !snap.GantryReady)
	clearCancel = snap.GroupI.CancelRequest && (snap.CancelAck || !snap.GantryReady)
	a.mu.Unlock()

	if needEcho || clearIn || clearOut || clearCancel {
		if err := a.plc.WriteGroupI(func(g *GroupI) {
			if needEcho {
				g.ClockSendPLC = echoVal
			}
			if clearIn {
				g.StorageInRequest = false
			}
			if clearOut {
				g.StorageOutRequest = false
			}
			if clearCancel {
				g.CancelRequest = false
			}
		}); err != nil {
			a.log.Warn("PLC GroupI update failed", "err", err)
		}
	}
}

func (a *Adapter) resetHeartbeat() {
	a.mu.Lock()
	a.hbInitialized, a.hbAlive, a.moving = false, false, false
	a.mu.Unlock()
}

// Execute implements adaptersdk.Adapter.
func (a *Adapter) Execute(_ context.Context, c canonical.Command) error {
	a.mu.Lock()
	if c.Type == canonical.CmdResume {
		a.estop = false
		a.mu.Unlock()
		return nil
	}
	if a.estop {
		a.mu.Unlock()
		return errors.New("device in emergency stop; send RESUME")
	}
	hasSnap, snap, hbAlive := a.hasSnap, a.snap, a.hbAlive
	a.mu.Unlock()

	if !a.plc.IsConnected() {
		return errors.New("PLC_DISCONNECTED")
	}
	if !hasSnap {
		return errors.New("PLC_NO_SNAPSHOT")
	}
	if !hbAlive {
		return errors.New("PLC_CLOCK_TIMEOUT")
	}
	if !snap.GantryReady {
		return errors.New("PLC_NOT_READY")
	}
	if !snap.AutoMode || snap.ManualMode || !snap.AutoRunning {
		return errors.New("PLC_NOT_AUTO")
	}

	switch c.Type {
	case canonical.CmdInbound:
		if snap.Busy() {
			return errors.New("PLC_BUSY")
		}
		row, _ := c.Int("row")
		rack, _ := c.Int("rack")
		level, _ := c.Int("level")
		if err := validateBounds(row, rack, level, snap); err != nil {
			return err
		}
		return a.plc.WriteGroupI(func(g *GroupI) {
			g.StorageInRow = int16(row)
			g.StorageInRack = int16(rack)
			g.StorageInLevel = int16(level)
			g.StorageInRequest = true
		})

	case canonical.CmdOutbound:
		if snap.Busy() {
			return errors.New("PLC_BUSY")
		}
		row, _ := c.Int("row")
		rack, _ := c.Int("rack")
		level, _ := c.Int("level")
		area, _ := c.Int("area")
		if err := validateBounds(row, rack, level, snap); err != nil {
			return err
		}
		return a.plc.WriteGroupI(func(g *GroupI) {
			g.StorageOutRow = int16(row)
			g.StorageOutRack = int16(rack)
			g.StorageOutLevel = int16(level)
			g.StorageOutArea = int16(area)
			g.StorageOutRequest = true
		})

	case canonical.CmdCancel, canonical.CmdStop:
		if !snap.StorageInActive && !snap.StorageOutActive {
			return errors.New("NO_ACTIVE_JOB")
		}
		return a.plc.WriteGroupI(func(g *GroupI) {
			g.CancelRequest = true
		})

	default:
		return fmt.Errorf("unsupported command %s for AS/RS gantry", c.Type)
	}
}

// EmergencyStop latches the adapter in E-Stop (blocking all new jobs until RESUME)
// and immediately asserts CancelRequest on the PLC if a job is currently active.
func (a *Adapter) EmergencyStop() error {
	a.mu.Lock()
	a.estop = true
	snap, hasSnap := a.snap, a.hasSnap
	a.mu.Unlock()

	if !a.plc.IsConnected() {
		return nil
	}
	shouldCancel := hasSnap && (snap.StorageInActive || snap.StorageOutActive)
	clearReqs := hasSnap && (snap.GroupI.StorageInRequest || snap.GroupI.StorageOutRequest)
	if !shouldCancel && !clearReqs {
		return nil
	}
	return a.plc.WriteGroupI(func(g *GroupI) {
		g.StorageInRequest = false
		g.StorageOutRequest = false
		if shouldCancel {
			g.CancelRequest = true
		}
	})
}

// Snapshot implements adaptersdk.Adapter.
func (a *Adapter) Snapshot() canonical.Telemetry {
	connected := a.plc.IsConnected()
	a.mu.Lock()
	hasSnap, snap, moving, estop, hbAlive := a.hasSnap, a.snap, a.moving, a.estop, a.hbAlive
	a.mu.Unlock()

	t := canonical.Telemetry{
		DeviceID: a.cfg.Ref.ID,
		Battery:  100, // mains-powered AS/RS crane
	}
	if hasSnap {
		t.YMM = float64(snap.PositionGantryMM)
		t.ZMM = float64(snap.PositionLifterMM)
		t.Lifted = snap.CraneProductPresent
		t.JobState = snap.JobState()
	}

	switch {
	case estop:
		t.Status = canonical.StatusEStop
		t.Stopped = connected && hasSnap && !moving && !snap.Busy()
	case !connected:
		t.Status = canonical.StatusError
		t.ErrorCode = "PLC_DISCONNECTED"
		t.Stopped = false
	case !hasSnap:
		t.Status = canonical.StatusError
		t.ErrorCode = "PLC_NO_SNAPSHOT"
		t.Stopped = false
	case !hbAlive:
		t.Status = canonical.StatusError
		t.ErrorCode = "PLC_CLOCK_TIMEOUT"
		t.Stopped = false
	case !snap.GantryReady:
		t.Status = canonical.StatusError
		t.ErrorCode = snap.FirstErrorCode()
		if t.ErrorCode == "" {
			t.ErrorCode = "PLC_NOT_READY"
		}
		t.Stopped = !moving && !snap.Busy()
	case moving || snap.Busy():
		t.Status = canonical.StatusBusy
		t.Stopped = false
	default:
		t.Status = canonical.StatusIdle
		t.Stopped = true
	}
	return t
}

// Close closes the underlying PLC connection.
func (a *Adapter) Close() error { return a.plc.Close() }

func validateBounds(row, rack, level int, s Snapshot) error {
	if s.NumberRow > 0 && (row < 1 || row > int(s.NumberRow)) {
		return fmt.Errorf("row %d out of range 1..%d", row, s.NumberRow)
	}
	if rack != 1 && rack != 2 {
		return fmt.Errorf("rack %d must be 1 or 2", rack)
	}
	if s.NumberLevel > 0 && (level < 1 || level > int(s.NumberLevel)) {
		return fmt.Errorf("level %d out of range 1..%d", level, s.NumberLevel)
	}
	return nil
}
