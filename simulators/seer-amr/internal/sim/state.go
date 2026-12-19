package sim

import (
	"encoding/json"
	"time"

	"virtual_amr/internal/lidar"
)

// Navigation task_status enum values matching SEER/RBK protocol.
const (
	TaskStatusNone      = 0
	TaskStatusWaiting   = 1
	TaskStatusRunning   = 2
	TaskStatusSuspended = 3
	TaskStatusCompleted = 4
	TaskStatusFailed    = 5
	TaskStatusCanceled  = 6
)

// Navigation task_type enum values.
const (
	TaskTypeNone      = 0
	TaskTypeFreePoint = 1
	TaskTypeFreeSite  = 2
	TaskTypePathSite  = 3
	TaskTypeRotation  = 7
)

// Localization reloc_status enum values.
const (
	RelocStatusFailed    = 0
	RelocStatusCompleted = 1
	RelocStatusRelocing  = 2
	RelocStatusSuccess   = 3
)

// Loadmap status enum values.
const (
	LoadmapFailed  = 0
	LoadmapSuccess = 1
	LoadmapLoading = 2
)

// MotionMode describes what motion primitive is currently active.
type MotionMode string

const (
	ModeIdle          MotionMode = "IDLE"
	ModePath          MotionMode = "PATH"
	ModeOpenLoop      MotionMode = "OPEN_LOOP"
	ModeRotation      MotionMode = "ROTATION"
	ModeFixedDistance MotionMode = "FIXED_DISTANCE"
	ModeCircular      MotionMode = "CIRCULAR"
)

// AlarmRecord marshals to SEER's exact dynamic-key alarm JSON format:
// {"52900": 1700000000, "desc": "...", "times": 1}
type AlarmRecord struct {
	Code      string `json:"code"`
	Timestamp int64  `json:"timestamp"`
	Desc      string `json:"desc"`
	Describe  string `json:"describe,omitempty"`
	Method    string `json:"method,omitempty"`
	Reason    string `json:"reason,omitempty"`
	Times     int    `json:"times"`
}

// MarshalJSON formats AlarmRecord using the alarm code as a dynamic key, matching real SEER robots.
func (a AlarmRecord) MarshalJSON() ([]byte, error) {
	m := map[string]interface{}{
		"desc":  a.Desc,
		"times": a.Times,
	}
	if a.Describe != "" {
		m["describe"] = a.Describe
	}
	if a.Method != "" {
		m["method"] = a.Method
	}
	if a.Reason != "" {
		m["reason"] = a.Reason
	}
	if a.Code != "" {
		m[a.Code] = a.Timestamp
	} else {
		m["timestamp"] = a.Timestamp
	}
	return json.Marshal(m)
}

// TaskLegState tracks an individual move task inside DesignatedNavigation or PureFixedPath.
type TaskLegState struct {
	TaskID     string  `json:"task_id"`
	SourceID   string  `json:"source_id"`
	TargetID   string  `json:"target_id"`
	Status     int     `json:"status"`
	Type       int     `json:"type"`
	StartDist  float64 `json:"-"`
	EndDist    float64 `json:"-"`
	Operation  string  `json:"operation,omitempty"`
	JackHeight float64 `json:"jack_height,omitempty"`
}

// LockState records which controller currently holds control preemption.
type LockState struct {
	Locked   bool   `json:"locked"`
	NickName string `json:"nick_name"`
	IP       string `json:"ip"`
	Time     int64  `json:"time"`
}

// DesignatedTaskInput mirrors designated_navigate_model.MoveTask.
type DesignatedTaskInput struct {
	ID         string  `json:"id"`
	SourceID   string  `json:"source_id"`
	TaskID     string  `json:"task_id"`
	Operation  string  `json:"operation,omitempty"`
	JackHeight float64 `json:"jack_height,omitempty"`
}

// Snapshot is a thread-safe immutable read view of the entire virtual robot state.
type Snapshot struct {
	Timestamp int64 `json:"timestamp"`

	// Identity
	RobotID      string `json:"robot_id"`
	RobotModel   string `json:"robot_model"`
	VehicleID    string `json:"vehicle_id"`
	CurrentIP    string `json:"current_ip"`
	MAC          string `json:"mac"`
	CurrentMap   string `json:"current_map"`
	CurrentMapMD5 string `json:"current_map_md5"`
	LoadmapStatus int   `json:"loadmap_status"`

	// Pose & Localization
	X              float64  `json:"x"`
	Y              float64  `json:"y"`
	Angle          float64  `json:"angle"`
	Confidence     float64  `json:"confidence"`
	CurrentStation string   `json:"current_station"`
	LastStation    string   `json:"last_station"`
	LocMethod      int      `json:"loc_method"`
	RelocStatus    int      `json:"reloc_status"`
	AreaIDs        []string `json:"area_ids"`

	// Velocity & Motion
	Mode       MotionMode `json:"mode"`
	IsStop     bool       `json:"is_stop"`
	Vx         float64    `json:"vx"`
	Vy         float64    `json:"vy"`
	W          float64    `json:"w"`
	RVx        float64    `json:"r_vx"`
	RVy        float64    `json:"r_vy"`
	RW         float64    `json:"r_w"`
	Steer      float64    `json:"steer"`
	Spin       float64    `json:"spin"`
	TimeScale  float64    `json:"time_scale"`
	MotorLeft  bool       `json:"motor_left"`
	MotorRight bool       `json:"motor_right"`

	// Navigation & Task
	TaskStatus      int            `json:"task_status"`
	TaskType        int            `json:"task_type"`
	TargetID        string         `json:"target_id"`
	TargetPoint     []float64      `json:"target_point"`
	FinishedPath    []string       `json:"finished_path"`
	UnfinishedPath  []string       `json:"unfinished_path"`
	PathCoords      [][]float64    `json:"path"`
	MoveStatusInfo  string         `json:"move_status_info"`
	SourceName      string         `json:"source_name"`
	ClosestTarget   string         `json:"closest_target"`
	TaskPercentage  float64        `json:"task_percentage"`
	RemainDistance  float64        `json:"remain_distance"`
	TaskLegs        []TaskLegState `json:"task_legs"`

	// Safety & Blocking
	Emergency   bool    `json:"emergency"`
	DriverEmc   bool    `json:"driver_emc"`
	Electric    bool    `json:"electric"`
	SoftEmc     bool    `json:"soft_emc"`
	Blocked     bool    `json:"blocked"`
	BlockReason int     `json:"block_reason"`
	BlockX      float64 `json:"block_x"`
	BlockY      float64 `json:"block_y"`
	BlockID     int     `json:"block_id"`
	Slowed      bool    `json:"slowed"`
	SlowReason  int     `json:"slow_reason"`
	SlowX       float64 `json:"slow_x"`
	SlowY       float64 `json:"slow_y"`
	SlowID      int     `json:"slow_id"`
	ManualBlock bool    `json:"manual_block"`
	AutoBlock   bool    `json:"auto_block"`

	// Alarms
	Fatals   []AlarmRecord `json:"fatals"`
	Errors   []AlarmRecord `json:"errors"`
	Warnings []AlarmRecord `json:"warnings"`
	Notices  []AlarmRecord `json:"notices"`

	// Battery & Power
	BatteryLevel     float64 `json:"battery_level"`
	BatteryTemp      float64 `json:"battery_temp"`
	Charging         bool    `json:"charging"`
	AutoCharge       bool    `json:"auto_charge"`
	ManualCharge     bool    `json:"manual_charge"`
	Voltage          float64 `json:"voltage"`
	Current          float64 `json:"current"`
	MaxChargeVoltage float64 `json:"max_charge_voltage"`
	MaxChargeCurrent float64 `json:"max_charge_current"`
	BatteryCycle     int     `json:"battery_cycle"`

	// Odometry & Runtime
	Odo               float64 `json:"odo"`
	TodayOdo          float64 `json:"today_odo"`
	RunTimeMs         int64   `json:"time"`
	TotalTimeMs       int64   `json:"total_time"`
	ControllerTemp    float64 `json:"controller_temp"`
	ControllerHumi    float64 `json:"controller_humi"`
	ControllerVoltage float64 `json:"controller_voltage"`
	LeftEncoder       int64   `json:"left_encoder"`
	RightEncoder      int64   `json:"right_encoder"`

	// Jack / Load & SLAM & Lock
	JackHeight  float64   `json:"jack_height"`
	JackIsFull  bool      `json:"jack_is_full"`
	SlamStatus  int       `json:"slam_status"`
	SlamTarget  string    `json:"slam_target"`
	CurrentLock LockState `json:"current_lock"`

	// Obstacles
	Obstacles []lidar.VirtualObstacle `json:"obstacles"`
}

// CreateOnTimestamp returns SEER-style ISO8601 timestamp string.
func CreateOnTimestamp() string {
	return time.Now().Format("2006-01-02T15:04:05.000+0700")
}
