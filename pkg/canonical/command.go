package canonical

import (
	"errors"
	"fmt"
	"math"
	"strings"
	"time"
)

// CommandType enumerates the vendor-neutral commands.
type CommandType string

const (
	CmdMove     CommandType = "MOVE"     // params: (x, y mm) OR locationId (string)
	CmdLift     CommandType = "LIFT"     // params: up (bool)
	CmdInbound  CommandType = "INBOUND"  // params: row (>=1), rack (1|2), level (>=1)
	CmdOutbound CommandType = "OUTBOUND" // params: row (>=1), rack (1|2), level (>=1), area (0|1, optional)
	CmdPause    CommandType = "PAUSE"    // pauses active navigation (resumable via RESUME)
	CmdCancel   CommandType = "CANCEL"   // cancels active job/navigation
	CmdStop     CommandType = "STOP"     // controlled stop
	CmdEStop    CommandType = "ESTOP"    // immediate stop, latches until RESUME
	CmdResume   CommandType = "RESUME"   // clears latched E-Stop or resumes paused navigation
)

// ErrInvalidCommand wraps every Command validation failure.
var ErrInvalidCommand = errors.New("invalid command")

// Command is sent from the core to one device on its cmd topic.
type Command struct {
	CommandID string         `json:"commandId"`
	DeviceID  string         `json:"deviceId"`
	Type      CommandType    `json:"type"`
	Params    map[string]any `json:"params,omitempty"`
	IssuedAt  time.Time      `json:"issuedAt"`
	TraceID   string         `json:"traceId,omitempty"`
}

// Validate checks required fields and per-type parameters.
func (c Command) Validate() error {
	if c.CommandID == "" || c.DeviceID == "" {
		return fmt.Errorf("%w: commandId and deviceId are required", ErrInvalidCommand)
	}
	switch c.Type {
	case CmdMove:
		_, okLoc := c.String("locationId")
		_, okX := c.Float("x")
		_, okY := c.Float("y")
		if !okLoc && (!okX || !okY) {
			return fmt.Errorf("%w: MOVE needs numeric x and y or non-empty locationId", ErrInvalidCommand)
		}
	case CmdLift:
		if _, ok := c.Bool("up"); !ok {
			return fmt.Errorf("%w: LIFT needs boolean up", ErrInvalidCommand)
		}
	case CmdInbound:
		if err := c.validateSlot(); err != nil {
			return err
		}
	case CmdOutbound:
		if err := c.validateSlot(); err != nil {
			return err
		}
		if _, present := c.Params["area"]; present {
			area, ok := c.Int("area")
			if !ok || (area != 0 && area != 1) {
				return fmt.Errorf("%w: OUTBOUND area must be 0 or 1", ErrInvalidCommand)
			}
		}
	case CmdPause, CmdCancel, CmdStop, CmdEStop, CmdResume:
	default:
		return fmt.Errorf("%w: unknown type %q", ErrInvalidCommand, c.Type)
	}
	return nil
}

func (c Command) validateSlot() error {
	row, okR := c.Int("row")
	rack, okK := c.Int("rack")
	level, okL := c.Int("level")
	if !okR || row < 1 || !okK || (rack != 1 && rack != 2) || !okL || level < 1 {
		return fmt.Errorf("%w: %s needs integer row>=1, rack in {1,2}, level>=1", ErrInvalidCommand, c.Type)
	}
	return nil
}

// Float reads a numeric parameter (JSON numbers decode as float64).
func (c Command) Float(key string) (float64, bool) {
	switch v := c.Params[key].(type) {
	case float64:
		return v, true
	case float32:
		return float64(v), true
	case int:
		return float64(v), true
	case int64:
		return float64(v), true
	}
	return 0, false
}

// Int reads an exact integer parameter (rejects fractional float64 values).
func (c Command) Int(key string) (int, bool) {
	switch v := c.Params[key].(type) {
	case int:
		return v, true
	case int64:
		return int(v), true
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) || math.Trunc(v) != v {
			return 0, false
		}
		return int(v), true
	}
	return 0, false
}

// Bool reads a boolean parameter.
func (c Command) Bool(key string) (bool, bool) {
	v, ok := c.Params[key].(bool)
	return v, ok
}

// String reads a non-empty string parameter.
func (c Command) String(key string) (string, bool) {
	v, ok := c.Params[key].(string)
	if !ok || strings.TrimSpace(v) == "" {
		return "", false
	}
	return v, true
}
