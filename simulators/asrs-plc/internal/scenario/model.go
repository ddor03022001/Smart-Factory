package scenario

import "plc-simulator/internal/config"

// Scenario defines a complete PLC simulation test script loaded from YAML.
type Scenario struct {
	ID             string       `yaml:"id" json:"id"`
	Name           string       `yaml:"name" json:"name"`
	Description    string       `yaml:"description" json:"description"`
	ResetBeforeRun bool         `yaml:"reset_before_run" json:"reset_before_run"`
	TimeScale      float64      `yaml:"time_scale" json:"time_scale"`
	InitialState   InitialState `yaml:"initial_state" json:"initial_state"`
	Steps          []Step       `yaml:"steps" json:"steps"`
}

// InitialState sets up mode, coordinates, sensors, and occupied slots before Step 1.
type InitialState struct {
	Mode              string             `yaml:"mode" json:"mode"`
	PositionY         *int32             `yaml:"position_y" json:"position_y"`
	PositionZ         *int32             `yaml:"position_z" json:"position_z"`
	ClockWatchdogMode string             `yaml:"clock_watchdog_mode" json:"clock_watchdog_mode"`
	ClockFrozen       *bool              `yaml:"clock_frozen" json:"clock_frozen"`
	Signals           map[string]any     `yaml:"signals" json:"signals"`
	OccupiedCells     []config.CellCoord `yaml:"occupied_cells" json:"occupied_cells"`
}

// Step represents one timed or condition-triggered stage in a scenario.
type Step struct {
	Name    string     `yaml:"name" json:"name"`
	DelayMS int64      `yaml:"delay_ms" json:"delay_ms"`
	WaitFor *Condition `yaml:"wait_for" json:"wait_for"`
	Actions []Action   `yaml:"actions" json:"actions"`
}

// Condition waits for or asserts a signal value, phase, or watchdog state.
type Condition struct {
	Signal    string `yaml:"signal" json:"signal"`
	Equals    any    `yaml:"equals" json:"equals"`
	GT        *int64 `yaml:"gt" json:"gt"`
	GTE       *int64 `yaml:"gte" json:"gte"`
	LT        *int64 `yaml:"lt" json:"lt"`
	LTE       *int64 `yaml:"lte" json:"lte"`
	Phase     string `yaml:"phase" json:"phase"`
	CommLost  *bool  `yaml:"comm_lost" json:"comm_lost"`
	TimeoutMS int64  `yaml:"timeout_ms" json:"timeout_ms"`
}

// Action mutates PLC state or asserts expectations inside a scenario step.
type Action struct {
	Type     string     `yaml:"type" json:"type"` // set_signal | set_mode | set_error_bit | set_warning_bit | reset_error | freeze_clock | set_watchdog_mode | set_cell | assert
	Signal   string     `yaml:"signal" json:"signal"`
	Value    any        `yaml:"value" json:"value"`
	Word     string     `yaml:"word" json:"word"`
	Bit      int        `yaml:"bit" json:"bit"`
	On       bool       `yaml:"on" json:"on"`
	Mode     string     `yaml:"mode" json:"mode"`
	Row      int        `yaml:"row" json:"row"`
	Rack     int        `yaml:"rack" json:"rack"`
	Level    int        `yaml:"level" json:"level"`
	Occupied bool       `yaml:"occupied" json:"occupied"`
	Assert   *Condition `yaml:"assert" json:"assert"`
}

// RunState exposes live execution progress of the currently running or last finished scenario.
type RunState struct {
	Running     bool   `json:"running"`
	ScenarioID  string `json:"scenario_id"`
	Name        string `json:"name"`
	StepIndex   int    `json:"step_index"`
	TotalSteps  int    `json:"total_steps"`
	StepName    string `json:"step_name"`
	Result      string `json:"result"` // idle | running | passed | failed | cancelled
	Error       string `json:"error,omitempty"`
	StartedAt   string `json:"started_at,omitempty"`
	FinishedAt  string `json:"finished_at,omitempty"`
	ElapsedSimMS int64 `json:"elapsed_sim_ms"`
}
