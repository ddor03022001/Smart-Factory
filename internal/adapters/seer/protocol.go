// Package seer implements the vendor adapter for SEER/RBK AMR controllers over
// their 5-port binary TCP protocol (0x5A 0x01 + JSON body).
package seer

import (
	"bufio"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
)

const (
	// HeaderLength is the fixed 16-byte Big-Endian SEER/RBK frame header size.
	HeaderLength = 16
	MagicByte    = 0x5A
	VersionByte  = 0x01
	// DefaultMaxBodyBytes caps incoming frame payloads to bound memory usage.
	DefaultMaxBodyBytes uint32 = 4 << 20 // 4 MiB
)

var (
	ErrInvalidMagic   = errors.New("seer: invalid frame magic (expected 0x5A 0x01)")
	ErrBodyTooLarge   = errors.New("seer: frame body exceeds max size")
	ErrUnexpectedType = errors.New("seer: unexpected response message type")
)

// Channel identifies one of the five SEER/RBK TCP ports.
type Channel string

const (
	ChanStatus             Channel = "status"              // default 19204
	ChanControl            Channel = "control"             // default 19205
	ChanNavigation         Channel = "navigation"          // default 19206 (normal: 3051, 3002)
	ChanNavigationPriority Channel = "navigation_priority" // dedicated socket on NavigationPort for 3001/3003
	ChanConfig             Channel = "config"              // default 19207
	ChanOther              Channel = "other"               // default 19210
)

// SEER/RBK command IDs (response ID is always ReqID + 10000).
const (
	// Status channel
	ReqEmergency       uint16 = 1012
	ReqRobotStatusAll1 uint16 = 1100
	ReqTaskStatus      uint16 = 1110

	// Control channel
	ReqStopRobot uint16 = 2000

	// Navigation channel
	ReqPauseNavigation uint16 = 3001
	ReqResumeNavigate  uint16 = 3002
	ReqCancelNavigate  uint16 = 3003
	ReqPureFixedPath   uint16 = 3051

	// Config channel
	ReqPreemptControl uint16 = 4005
	ReqReleaseControl uint16 = 4006

	// Other channel
	// NOTE: ReqSoftEmergency (6004) triggers software E-Stop (soft_emc) in the
	// robot controller only; it is NOT a safety-rated (SIL/PLe) hardware E-Stop.
	ReqSoftEmergency uint16 = 6004
)

// SEER/RBK navigation task_status values (source: SEER/RBK TCP API 1020/1100/1110
// and simulators/seer-amr/internal/sim/state.go).
// Terminal (non-blocking): 0 (None), 4 (Completed), 5 (Failed), 6 (Canceled).
// Active (blocking new MOVE): 1 (Waiting), 2 (Running), 3 (Suspended).
const (
	TaskStatusNone      = 0
	TaskStatusWaiting   = 1
	TaskStatusRunning   = 2
	TaskStatusSuspended = 3
	TaskStatusCompleted = 4
	TaskStatusFailed    = 5
	TaskStatusCanceled  = 6
)

// IsTaskTerminal reports whether a SEER task_status code represents a finished/no-task state
// that does NOT block issuing a new MOVE command.
func IsTaskTerminal(status int) bool {
	switch status {
	case TaskStatusNone, TaskStatusCompleted, TaskStatusFailed, TaskStatusCanceled:
		return true
	default:
		return false
	}
}

// ResponseID maps a SEER request ID to its expected response message type.
func ResponseID(reqID uint16) uint16 { return reqID + 10000 }

// Frame represents one SEER/RBK TCP binary message.
type Frame struct {
	Seq     uint16
	MsgType uint16
	Body    []byte
}

// EncodeFrame serializes msgType, seq, and body into a 16-byte header + payload.
func EncodeFrame(msgType, seq uint16, body []byte) []byte {
	buf := make([]byte, HeaderLength+len(body))
	buf[0] = MagicByte
	buf[1] = VersionByte
	binary.BigEndian.PutUint16(buf[2:4], seq)
	binary.BigEndian.PutUint32(buf[4:8], uint32(len(body)))
	binary.BigEndian.PutUint16(buf[8:10], msgType)
	if len(body) > 0 {
		copy(buf[HeaderLength:], body)
	}
	return buf
}

// WriteFrame writes a complete SEER frame to w (handling partial writes via loop).
func WriteFrame(w io.Writer, msgType, seq uint16, body []byte) error {
	raw := EncodeFrame(msgType, seq, body)
	for len(raw) > 0 {
		n, err := w.Write(raw)
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrShortWrite
		}
		raw = raw[n:]
	}
	return nil
}

// FrameReader reads SEER binary frames from a TCP stream, cleanly handling
// arbitrarily fragmented reads and multiple coalesced frames in one packet.
type FrameReader struct {
	br      *bufio.Reader
	maxBody uint32
}

// NewFrameReader wraps r with a buffered reader enforcing maxBody bytes per frame.
func NewFrameReader(r io.Reader, maxBody uint32) *FrameReader {
	if maxBody == 0 {
		maxBody = DefaultMaxBodyBytes
	}
	br, ok := r.(*bufio.Reader)
	if !ok {
		br = bufio.NewReaderSize(r, 8192)
	}
	return &FrameReader{br: br, maxBody: maxBody}
}

// ReadFrame reads the next complete frame from the underlying stream.
func (fr *FrameReader) ReadFrame() (Frame, error) {
	var hdr [HeaderLength]byte
	if _, err := io.ReadFull(fr.br, hdr[:]); err != nil {
		return Frame{}, err
	}
	if hdr[0] != MagicByte || hdr[1] != VersionByte {
		return Frame{}, fmt.Errorf("%w: got 0x%02X 0x%02X", ErrInvalidMagic, hdr[0], hdr[1])
	}
	seq := binary.BigEndian.Uint16(hdr[2:4])
	bodyLen := binary.BigEndian.Uint32(hdr[4:8])
	msgType := binary.BigEndian.Uint16(hdr[8:10])
	if bodyLen > fr.maxBody {
		return Frame{}, fmt.Errorf("%w: %d > %d", ErrBodyTooLarge, bodyLen, fr.maxBody)
	}
	var body []byte
	if bodyLen > 0 {
		body = make([]byte, bodyLen)
		if _, err := io.ReadFull(fr.br, body); err != nil {
			return Frame{}, err
		}
	}
	return Frame{Seq: seq, MsgType: msgType, Body: body}, nil
}

// BaseResp captures the common SEER JSON response envelope.
type BaseResp struct {
	RetCode int    `json:"ret_code"`
	ErrMsg  string `json:"err_msg"`
}

// RobotError represents a non-zero ret_code returned by the SEER controller.
type RobotError struct {
	ReqID   uint16
	RetCode int
	ErrMsg  string
}

func (e *RobotError) Error() string {
	if e.ErrMsg != "" {
		return fmt.Sprintf("seer req %d rejected (ret_code=%d): %s", e.ReqID, e.RetCode, e.ErrMsg)
	}
	return fmt.Sprintf("seer req %d rejected (ret_code=%d)", e.ReqID, e.RetCode)
}

// StatusAll1 is the subset of ReqRobotStatusAll1 (1100) fields consumed by the adapter.
// Pose coordinates X and Y are in meters in the robot's local frame; Angle is in radians.
type StatusAll1 struct {
	BaseResp
	X              float64          `json:"x"`
	Y              float64          `json:"y"`
	Angle          float64          `json:"angle"`
	Confidence     float64          `json:"confidence"`
	CurrentStation string           `json:"current_station"`
	LastStation    string           `json:"last_station"`
	IsStop         bool             `json:"is_stop"`
	VX             float64          `json:"vx"`
	VY             float64          `json:"vy"`
	W              float64          `json:"w"`
	BatteryLevel   float64          `json:"battery_level"`
	Charging       bool             `json:"charging"`
	Emergency      bool             `json:"emergency"`
	DriverEmc      bool             `json:"driver_emc"`
	SoftEmc        bool             `json:"soft_emc"`
	Blocked        bool             `json:"blocked"`
	BlockReason    int              `json:"block_reason"`
	TaskStatus     int              `json:"task_status"`
	TargetID       string           `json:"target_id"`
	MoveStatusInfo string           `json:"move_status_info"`
	JackIsFull     bool             `json:"jack_isFull"`
	Fatals         []map[string]any `json:"fatals"`
	Errors         []map[string]any `json:"errors"`
	Warnings       []map[string]any `json:"warnings"`
	CurrentLock    LockInfo         `json:"current_lock"`
}

// LockInfo mirrors SEER's current_lock payload.
type LockInfo struct {
	Locked   bool   `json:"locked"`
	NickName string `json:"nick_name"`
	IP       string `json:"ip"`
}

// FirstAlarmCode extracts the numeric alarm code key from the first fatal or error entry.
func (s StatusAll1) FirstAlarmCode() string {
	for _, list := range [][]map[string]any{s.Fatals, s.Errors} {
		for _, item := range list {
			for k := range item {
				if k != "desc" && k != "describe" && k != "method" && k != "reason" && k != "times" && k != "timestamp" {
					return k
				}
			}
			if d, ok := item["desc"].(string); ok && d != "" {
				return d
			}
		}
	}
	return ""
}

// PureFixedPathReq is the payload for ReqPureFixedPath (3051).
type PureFixedPathReq struct {
	SourceID string `json:"source_id"`
	ID       string `json:"id"`
}

// SoftEmergencyReq is the payload for ReqSoftEmergency (6004).
// Software E-Stop only — NOT a safety-rated hardware emergency stop.
type SoftEmergencyReq struct {
	Status bool `json:"status"`
}

// PreemptControlReq is the payload for optional ReqPreemptControl (4005).
type PreemptControlReq struct {
	NickName string `json:"nick_name"`
}

// StatusAll1Req requests ReqRobotStatusAll1 (1100) without heavy LiDAR clouds.
type StatusAll1Req struct {
	ReturnLaser bool `json:"return_laser"`
}

// EmergencyResp is the response to ReqEmergency (1012).
type EmergencyResp struct {
	BaseResp
	Emergency bool `json:"emergency"`
	DriverEmc bool `json:"driver_emc"`
	Electric  bool `json:"electric"`
	SoftEmc   bool `json:"soft_emc"`
}

// HardwareEStopActive reports whether a physical/driver E-Stop is active on the robot.
func (e EmergencyResp) HardwareEStopActive() bool {
	return e.Emergency || e.DriverEmc
}

// TaskStatusItem mirrors one leg inside ReqTaskStatus (1110).
type TaskStatusItem struct {
	TaskID string `json:"task_id"`
	Status int    `json:"status"`
	Type   int    `json:"type"`
}

// TaskStatusPackage mirrors task_status_package in ReqTaskStatus (1110).
type TaskStatusPackage struct {
	ClosestTarget  string           `json:"closest_target"`
	SourceName     string           `json:"source_name"`
	TargetName     string           `json:"target_name"`
	Percentage     float64          `json:"percentage"`
	Distance       float64          `json:"distance"`
	TaskStatusList []TaskStatusItem `json:"task_status_list"`
	Info           string           `json:"info"`
}

// TaskStatusResp is the response to ReqTaskStatus (1110).
type TaskStatusResp struct {
	BaseResp
	Package TaskStatusPackage `json:"task_status_package"`
}

// ActiveLegStatuses returns the status codes of all non-terminal task legs in 1110.
// (404 is SEER's "queried task_id not found" sentinel and is ignored.)
func (r TaskStatusResp) ActiveLegStatuses() []int {
	var out []int
	for _, item := range r.Package.TaskStatusList {
		if item.Status == 404 || IsTaskTerminal(item.Status) {
			continue
		}
		out = append(out, item.Status)
	}
	return out
}

// ActiveTaskIDs returns the task_id values of all non-terminal task legs in 1110.
func (r TaskStatusResp) ActiveTaskIDs() []string {
	var out []string
	for _, item := range r.Package.TaskStatusList {
		if item.Status == 404 || IsTaskTerminal(item.Status) {
			continue
		}
		if item.TaskID != "" {
			out = append(out, item.TaskID)
		}
	}
	return out
}

// HasActiveTask reports whether any task leg reported by 1110 is in a non-terminal state
// (waiting, running, suspended, or unknown non-terminal status).
func (r TaskStatusResp) HasActiveTask() bool {
	return len(r.ActiveLegStatuses()) > 0
}

// MetersToMM converts robot-local SEER meters to canonical millimeters.
func MetersToMM(m float64) float64 { return m * 1000.0 }

// RadToDeg converts SEER heading radians to canonical degrees.
func RadToDeg(rad float64) float64 { return rad * 180.0 / math.Pi }

// BatteryToPercent converts SEER [0.0..1.0] battery level to clamped [0..100] integer percent.
func BatteryToPercent(level float64) int {
	pct := int(math.Round(level * 100.0))
	if pct < 0 {
		return 0
	}
	if pct > 100 {
		return 100
	}
	return pct
}

func checkBaseResp(reqID uint16, body []byte) error {
	if len(body) == 0 {
		return nil
	}
	var b BaseResp
	if err := json.Unmarshal(body, &b); err != nil {
		return fmt.Errorf("seer: decode req %d response: %w", reqID, err)
	}
	if b.RetCode != 0 {
		return &RobotError{ReqID: reqID, RetCode: b.RetCode, ErrMsg: b.ErrMsg}
	}
	return nil
}
