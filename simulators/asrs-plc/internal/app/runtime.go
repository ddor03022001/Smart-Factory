package app

import (
	"context"
	"log/slog"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"plc-simulator/internal/config"
	"plc-simulator/internal/db"
	"plc-simulator/internal/plc"
	"plc-simulator/internal/s7adapter"
	"plc-simulator/internal/scenario"
)

// FullSnapshot captures everything the Web UI / REST API needs in a single consistent frame.
type FullSnapshot struct {
	S7BoundAddr     string            `json:"s7_bound_addr"`
	ReadOnlyDenies  int64             `json:"readonly_denies"`
	AutoEchoClock   bool              `json:"auto_echo_clock"`
	Status          plc.EngineStatus  `json:"status"`
	Warehouse       config.WarehouseLayout `json:"warehouse"`
	FaultCatalog    config.FaultCatalog    `json:"fault_catalog"`
	Signals         []db.SignalState  `json:"signals"`
	Cells           []plc.CellState   `json:"cells"`
	Events          []plc.Event       `json:"events"`
	ScenarioState   scenario.RunState `json:"scenario"`
}

// Runtime orchestrates DB1 memory, S7 server adapter, PLC scan loop, and Scenario runner.
type Runtime struct {
	Bundle *config.Bundle
	Mem    *db.Memory
	S7     *s7adapter.Server
	Engine *plc.Engine
	Runner *scenario.Runner

	logger        *slog.Logger
	tickMu        sync.Mutex
	autoEchoClock atomic.Bool
}

// NewRuntime initializes all PLC simulator subsystems from a config directory.
func NewRuntime(configDir string, s7ListenOverride string, logger *slog.Logger) (*Runtime, error) {
	if logger == nil {
		logger = slog.Default()
	}
	bundle, err := config.LoadBundle(configDir)
	if err != nil {
		return nil, err
	}
	if s7ListenOverride != "" {
		bundle.Simulator.S7.ListenAddr = s7ListenOverride
		bundle.Simulator.S7.FallbackAddr = ""
	}

	mem, err := db.NewMemory(bundle.Layout, bundle.Warehouse, bundle.Simulator.S7.DBSizeBytes)
	if err != nil {
		return nil, err
	}
	s7, err := s7adapter.New(bundle.Simulator.S7, mem, logger)
	if err != nil {
		return nil, err
	}
	engine := plc.NewEngine(bundle.Simulator.PLC, bundle.Warehouse, mem)
	if err := s7.PushAll(); err != nil {
		_ = s7.Close()
		return nil, err
	}

	rt := &Runtime{
		Bundle: bundle,
		Mem:    mem,
		S7:     s7,
		Engine: engine,
		logger: logger,
	}
	rt.Runner = scenario.NewRunner(filepath.Join(configDir, "scenarios"), rt)
	return rt, nil
}

// Start launches the S7 TCP server and the background PLC scan loop until ctx is cancelled.
func (rt *Runtime) Start(ctx context.Context) (string, error) {
	addr, err := rt.S7.Start(ctx)
	if err != nil {
		return "", err
	}
	go rt.runScanLoop(ctx)
	return addr, nil
}

func (rt *Runtime) runScanLoop(ctx context.Context) {
	interval := time.Duration(rt.Bundle.Simulator.PLC.ScanIntervalMS) * time.Millisecond
	if interval <= 0 {
		interval = 50 * time.Millisecond
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	lastTick := time.Now()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			realDT := now.Sub(lastTick)
			lastTick = now
			if realDT <= 0 {
				realDT = interval
			}
			scaled := time.Duration(float64(realDT) * rt.Engine.TimeScale())
			rt.StepOnce(scaled)
		}
	}
}

// StepOnce runs one deterministic PLC scan cycle synchronized with S7 server memory.
func (rt *Runtime) StepOnce(dt time.Duration) {
	rt.tickMu.Lock()
	defer rt.tickMu.Unlock()

	if rt.S7 != nil {
		_ = rt.S7.PullGatewayInputs()
	}
	if rt.autoEchoClock.Load() {
		clk := rt.Mem.GetBool("clock_1hz")
		if rt.S7 != nil {
			_ = rt.S7.WriteSignalFromHost("clock_send_plc", clk)
		} else {
			_ = rt.Mem.SetBool("clock_send_plc", clk)
		}
	}
	rt.Engine.Step(dt)
	if rt.S7 != nil {
		_ = rt.S7.PushPLCOutputs()
	}
}

// Close shuts down active scenarios and the S7 TCP server.
func (rt *Runtime) Close() error {
	rt.Runner.Stop()
	if rt.S7 != nil {
		return rt.S7.Close()
	}
	return nil
}

// --- scenario.HostBridge implementation ---

func (rt *Runtime) WriteSignal(nameOrID string, value any) error {
	rt.tickMu.Lock()
	defer rt.tickMu.Unlock()
	if rt.S7 != nil {
		return rt.S7.WriteSignalFromHost(nameOrID, value)
	}
	return rt.Mem.SetValue(nameOrID, value)
}

func (rt *Runtime) ReadSignal(nameOrID string) (any, error) {
	return rt.Mem.GetValue(nameOrID)
}

func (rt *Runtime) SetMode(mode string) error {
	rt.tickMu.Lock()
	defer rt.tickMu.Unlock()
	err := rt.Engine.SetMode(mode)
	if err == nil && rt.S7 != nil {
		_ = rt.S7.PushPLCOutputs()
	}
	return err
}

func (rt *Runtime) SetErrorBit(word string, bit int, on bool) error {
	rt.tickMu.Lock()
	defer rt.tickMu.Unlock()
	err := rt.Engine.SetErrorBit(word, bit, on)
	if err == nil && rt.S7 != nil {
		_ = rt.S7.PushPLCOutputs()
	}
	return err
}

func (rt *Runtime) SetWarningBit(word string, bit int, on bool) error {
	rt.tickMu.Lock()
	defer rt.tickMu.Unlock()
	err := rt.Engine.SetWarningBit(word, bit, on)
	if err == nil && rt.S7 != nil {
		_ = rt.S7.PushPLCOutputs()
	}
	return err
}

func (rt *Runtime) ResetError() {
	rt.tickMu.Lock()
	defer rt.tickMu.Unlock()
	rt.Engine.ResetError()
	if rt.S7 != nil {
		_ = rt.S7.PushPLCOutputs()
	}
}

func (rt *Runtime) SetClockFrozen(freeze bool) {
	rt.Engine.SetClockFrozen(freeze)
}

func (rt *Runtime) SetClockWatchdogMode(mode string) {
	rt.Engine.SetClockWatchdogMode(mode)
}

func (rt *Runtime) SetTimeScale(scale float64) {
	rt.Engine.SetTimeScale(scale)
}

func (rt *Runtime) SetPosition(y, z int32) {
	rt.tickMu.Lock()
	defer rt.tickMu.Unlock()
	rt.Engine.SetPosition(y, z)
	if rt.S7 != nil {
		_ = rt.S7.PushPLCOutputs()
	}
}

func (rt *Runtime) SetCell(row, rack, level int, occupied bool) error {
	return rt.Engine.Inventory().SetOccupied(row, rack, level, occupied)
}

func (rt *Runtime) ResetAll() {
	rt.tickMu.Lock()
	defer rt.tickMu.Unlock()
	rt.Engine.ResetAll()
	if rt.S7 != nil {
		_ = rt.S7.PushAll()
	}
}

func (rt *Runtime) Status() plc.EngineStatus {
	return rt.Engine.Status()
}

// SetAutoEchoClock enables or disables automatic mirroring of Clock 1Hz into Clock Send PLC.
func (rt *Runtime) SetAutoEchoClock(on bool) {
	rt.autoEchoClock.Store(on)
}

// Snapshot gathers a consistent full-state snapshot for API/WebSocket clients.
func (rt *Runtime) Snapshot() FullSnapshot {
	var bound string
	var denies int64
	if rt.S7 != nil {
		bound = rt.S7.BoundAddr()
		denies = rt.S7.ReadOnlyDeniedCount()
	}
	return FullSnapshot{
		S7BoundAddr:    bound,
		ReadOnlyDenies: denies,
		AutoEchoClock:  rt.autoEchoClock.Load(),
		Status:         rt.Engine.Status(),
		Warehouse:      rt.Bundle.Warehouse,
		FaultCatalog:   rt.Bundle.Faults,
		Signals:        rt.Mem.Snapshot(),
		Cells:          rt.Engine.Inventory().Snapshot(),
		Events:         rt.Engine.Events(),
		ScenarioState:  rt.Runner.State(),
	}
}
