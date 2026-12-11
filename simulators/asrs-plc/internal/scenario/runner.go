package scenario

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"gopkg.in/yaml.v3"

	"plc-simulator/internal/plc"
)

// HostBridge defines the simulator operations available to scenario execution.
type HostBridge interface {
	WriteSignal(nameOrID string, value any) error
	ReadSignal(nameOrID string) (any, error)
	SetMode(mode string) error
	SetErrorBit(word string, bit int, on bool) error
	SetWarningBit(word string, bit int, on bool) error
	ResetError()
	SetClockFrozen(freeze bool)
	SetClockWatchdogMode(mode string)
	SetTimeScale(scale float64)
	SetPosition(y, z int32)
	SetCell(row, rack, level int, occupied bool) error
	ResetAll()
	Status() plc.EngineStatus
}

// Runner loads YAML preset scenarios and executes one scenario at a time asynchronously.
type Runner struct {
	mu          sync.RWMutex
	dir         string
	bridge      HostBridge
	cancelCur   context.CancelFunc
	state       RunState
}

// NewRunner creates a scenario runner reading YAML files from dir.
func NewRunner(dir string, bridge HostBridge) *Runner {
	return &Runner{
		dir:    dir,
		bridge: bridge,
		state:  RunState{Result: "idle"},
	}
}

// ListScenarios discovers and parses all *.yaml/*.yml files in the scenarios directory.
func (r *Runner) ListScenarios() ([]Scenario, error) {
	entries, err := os.ReadDir(r.dir)
	if err != nil {
		return nil, fmt.Errorf("read scenarios dir: %w", err)
	}
	var out []Scenario
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		ext := strings.ToLower(filepath.Ext(entry.Name()))
		if ext != ".yaml" && ext != ".yml" {
			continue
		}
		sc, err := r.LoadByFilename(entry.Name())
		if err != nil {
			return nil, fmt.Errorf("parse %s: %w", entry.Name(), err)
		}
		out = append(out, sc)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// LoadByID finds a scenario by its ID or filename.
func (r *Runner) LoadByID(id string) (Scenario, error) {
	list, err := r.ListScenarios()
	if err != nil {
		return Scenario{}, err
	}
	for _, sc := range list {
		if sc.ID == id {
			return sc, nil
		}
	}
	return Scenario{}, fmt.Errorf("scenario %q not found", id)
}

// LoadByFilename parses a specific scenario file from the configured directory.
func (r *Runner) LoadByFilename(filename string) (Scenario, error) {
	raw, err := os.ReadFile(filepath.Join(r.dir, filename))
	if err != nil {
		return Scenario{}, err
	}
	var sc Scenario
	if err := yaml.Unmarshal(raw, &sc); err != nil {
		return Scenario{}, err
	}
	if sc.ID == "" {
		sc.ID = strings.TrimSuffix(filename, filepath.Ext(filename))
	}
	if sc.Name == "" {
		sc.Name = sc.ID
	}
	return sc, nil
}

// Start begins executing scenario id in the background, cancelling any previously running scenario.
func (r *Runner) Start(parent context.Context, id string) error {
	sc, err := r.LoadByID(id)
	if err != nil {
		return err
	}
	return r.StartScenario(parent, sc)
}

// StartScenario executes a provided Scenario struct asynchronously.
func (r *Runner) StartScenario(parent context.Context, sc Scenario) error {
	r.mu.Lock()
	if r.cancelCur != nil {
		r.cancelCur()
	}
	ctx, cancel := context.WithCancel(parent)
	r.cancelCur = cancel
	r.state = RunState{
		Running:    true,
		ScenarioID: sc.ID,
		Name:       sc.Name,
		StepIndex:  0,
		TotalSteps: len(sc.Steps),
		Result:     "running",
		StartedAt:  time.Now().Format("15:04:05.000"),
	}
	r.mu.Unlock()

	go r.execute(ctx, sc)
	return nil
}

// Stop cancels any active scenario execution.
func (r *Runner) Stop() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.cancelCur != nil {
		r.cancelCur()
		r.cancelCur = nil
	}
	if r.state.Running {
		r.state.Running = false
		r.state.Result = "cancelled"
		r.state.FinishedAt = time.Now().Format("15:04:05.000")
	}
}

// State returns current scenario execution progress.
func (r *Runner) State() RunState {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.state
}

// RunSync executes a scenario synchronously and returns an error on failure/timeout.
func (r *Runner) RunSync(ctx context.Context, sc Scenario) error {
	if sc.ResetBeforeRun {
		r.bridge.ResetAll()
	}
	if sc.TimeScale > 0 {
		r.bridge.SetTimeScale(sc.TimeScale)
	}
	if err := r.applyInitialState(sc.InitialState); err != nil {
		return fmt.Errorf("initial_state: %w", err)
	}

	startSim := r.bridge.Status().SimTimeMS
	for idx, step := range sc.Steps {
		r.updateProgress(idx+1, len(sc.Steps), step.Name, r.bridge.Status().SimTimeMS-startSim)

		if step.DelayMS > 0 {
			if err := r.waitSimDelay(ctx, step.DelayMS); err != nil {
				return err
			}
		}
		if step.WaitFor != nil {
			if err := r.waitCondition(ctx, *step.WaitFor); err != nil {
				return fmt.Errorf("step %d (%s): %w", idx+1, step.Name, err)
			}
		}
		for _, act := range step.Actions {
			if err := r.runAction(act); err != nil {
				return fmt.Errorf("step %d (%s) action %s: %w", idx+1, step.Name, act.Type, err)
			}
		}
	}
	return nil
}

func (r *Runner) execute(ctx context.Context, sc Scenario) {
	startSim := r.bridge.Status().SimTimeMS
	err := r.RunSync(ctx, sc)

	r.mu.Lock()
	defer r.mu.Unlock()
	if r.state.ScenarioID != sc.ID {
		return
	}
	r.state.Running = false
	r.state.FinishedAt = time.Now().Format("15:04:05.000")
	r.state.ElapsedSimMS = r.bridge.Status().SimTimeMS - startSim
	switch {
	case err == nil:
		r.state.Result = "passed"
		r.state.Error = ""
	case ctx.Err() != nil:
		r.state.Result = "cancelled"
		r.state.Error = ctx.Err().Error()
	default:
		r.state.Result = "failed"
		r.state.Error = err.Error()
	}
}

func (r *Runner) updateProgress(idx, total int, stepName string, elapsedMS int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.state.StepIndex = idx
	r.state.TotalSteps = total
	r.state.StepName = stepName
	r.state.ElapsedSimMS = elapsedMS
}

func (r *Runner) applyInitialState(init InitialState) error {
	if init.Mode != "" {
		if err := r.bridge.SetMode(init.Mode); err != nil {
			return err
		}
	}
	if init.ClockWatchdogMode != "" {
		r.bridge.SetClockWatchdogMode(init.ClockWatchdogMode)
	}
	if init.ClockFrozen != nil {
		r.bridge.SetClockFrozen(*init.ClockFrozen)
	}
	if init.PositionY != nil || init.PositionZ != nil {
		curY, _ := r.bridge.ReadSignal("position_gantry")
		curZ, _ := r.bridge.ReadSignal("position_lifter")
		y, _ := toInt64Any(curY)
		z, _ := toInt64Any(curZ)
		if init.PositionY != nil {
			y = int64(*init.PositionY)
		}
		if init.PositionZ != nil {
			z = int64(*init.PositionZ)
		}
		r.bridge.SetPosition(int32(y), int32(z))
	}
	for _, c := range init.OccupiedCells {
		if err := r.bridge.SetCell(c.Row, c.Rack, c.Level, true); err != nil {
			return err
		}
	}
	for k, v := range init.Signals {
		if err := r.bridge.WriteSignal(k, v); err != nil {
			return err
		}
	}
	return nil
}

func (r *Runner) waitSimDelay(ctx context.Context, delayMS int64) error {
	targetSim := r.bridge.Status().SimTimeMS + delayMS
	ticker := time.NewTicker(15 * time.Millisecond)
	defer ticker.Stop()
	for {
		if r.bridge.Status().SimTimeMS >= targetSim {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func (r *Runner) waitCondition(ctx context.Context, cond Condition) error {
	timeoutMS := cond.TimeoutMS
	if timeoutMS <= 0 {
		timeoutMS = 15000
	}
	deadlineSim := r.bridge.Status().SimTimeMS + timeoutMS
	ticker := time.NewTicker(15 * time.Millisecond)
	defer ticker.Stop()

	for {
		ok, err := r.evalCondition(cond)
		if err != nil {
			return err
		}
		if ok {
			return nil
		}
		if r.bridge.Status().SimTimeMS >= deadlineSim {
			return fmt.Errorf("timeout after %dms waiting for condition %+v", timeoutMS, cond)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func (r *Runner) evalCondition(cond Condition) (bool, error) {
	st := r.bridge.Status()
	if cond.Phase != "" && string(st.Phase) != cond.Phase {
		return false, nil
	}
	if cond.CommLost != nil && st.CommLost != *cond.CommLost {
		return false, nil
	}
	if cond.Signal == "" {
		return true, nil
	}
	val, err := r.bridge.ReadSignal(cond.Signal)
	if err != nil {
		return false, err
	}
	if cond.Equals != nil {
		return valuesEqual(val, cond.Equals), nil
	}
	num, ok := toInt64Any(val)
	if !ok {
		return false, fmt.Errorf("signal %s value %v is not numeric", cond.Signal, val)
	}
	if cond.GT != nil && !(num > *cond.GT) {
		return false, nil
	}
	if cond.GTE != nil && !(num >= *cond.GTE) {
		return false, nil
	}
	if cond.LT != nil && !(num < *cond.LT) {
		return false, nil
	}
	if cond.LTE != nil && !(num <= *cond.LTE) {
		return false, nil
	}
	return true, nil
}

func (r *Runner) runAction(act Action) error {
	switch act.Type {
	case "set_signal":
		return r.bridge.WriteSignal(act.Signal, act.Value)
	case "set_mode":
		mode, _ := act.Value.(string)
		if mode == "" {
			mode = act.Mode
		}
		return r.bridge.SetMode(mode)
	case "set_error_bit":
		return r.bridge.SetErrorBit(act.Word, act.Bit, act.On)
	case "set_warning_bit":
		return r.bridge.SetWarningBit(act.Word, act.Bit, act.On)
	case "reset_error":
		r.bridge.ResetError()
		return nil
	case "freeze_clock":
		r.bridge.SetClockFrozen(act.On)
		return nil
	case "set_watchdog_mode":
		r.bridge.SetClockWatchdogMode(act.Mode)
		return nil
	case "set_cell":
		return r.bridge.SetCell(act.Row, act.Rack, act.Level, act.Occupied)
	case "assert":
		if act.Assert == nil {
			return fmt.Errorf("assert action missing assert condition")
		}
		ok, err := r.evalCondition(*act.Assert)
		if err != nil {
			return err
		}
		if !ok {
			var cur any
			if act.Assert.Signal != "" {
				cur, _ = r.bridge.ReadSignal(act.Assert.Signal)
			}
			return fmt.Errorf("assertion failed: cond=%+v actual=%v phase=%s", *act.Assert, cur, r.bridge.Status().Phase)
		}
		return nil
	default:
		return fmt.Errorf("unknown action type %q", act.Type)
	}
}

func valuesEqual(actual, expected any) bool {
	if bAct, ok := actual.(bool); ok {
		bExp, okExp := toBoolAny(expected)
		return okExp && bAct == bExp
	}
	if nAct, ok := toInt64Any(actual); ok {
		nExp, okExp := toInt64Any(expected)
		return okExp && nAct == nExp
	}
	return fmt.Sprintf("%v", actual) == fmt.Sprintf("%v", expected)
}

func toBoolAny(v any) (bool, bool) {
	switch t := v.(type) {
	case bool:
		return t, true
	case int:
		return t != 0, true
	case int64:
		return t != 0, true
	case float64:
		return t != 0, true
	case string:
		s := strings.ToLower(strings.TrimSpace(t))
		if s == "true" || s == "1" {
			return true, true
		}
		if s == "false" || s == "0" {
			return false, true
		}
	}
	return false, false
}

func toInt64Any(v any) (int64, bool) {
	switch t := v.(type) {
	case int:
		return int64(t), true
	case int16:
		return int64(t), true
	case int32:
		return int64(t), true
	case int64:
		return t, true
	case uint16:
		return int64(t), true
	case uint32:
		return int64(t), true
	case float64:
		return int64(t), true
	case string:
		n, err := strconv.ParseInt(strings.TrimSpace(t), 0, 64)
		return n, err == nil
	}
	return 0, false
}
