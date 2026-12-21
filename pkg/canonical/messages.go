package canonical

import (
	"crypto/rand"
	"encoding/hex"
	"time"
)

// DeviceStatus is the operational state reported in telemetry.
type DeviceStatus string

const (
	StatusIdle  DeviceStatus = "IDLE"
	StatusBusy  DeviceStatus = "BUSY"
	StatusError DeviceStatus = "ERROR"
	StatusEStop DeviceStatus = "ESTOP"
)

// Presence is the retained online/offline marker (also used as MQTT LWT).
type Presence string

const (
	PresenceOnline  Presence = "ONLINE"
	PresenceOffline Presence = "OFFLINE"
)

// Telemetry is published by an adapter on every tick and after every E-Stop.
type Telemetry struct {
	DeviceID        string       `json:"deviceId"`
	Status          DeviceStatus `json:"status"`
	XMM             float64      `json:"xMm"`
	YMM             float64      `json:"yMm"`
	ZMM             float64      `json:"zMm,omitempty"`
	HeadingDeg      float64      `json:"headingDeg,omitempty"`
	CurrentLocation string       `json:"currentLocation,omitempty"`
	Lifted          bool         `json:"lifted"`
	Battery         int          `json:"battery"`
	Stopped         bool         `json:"stopped"` // true when no axis is moving
	Stale           bool         `json:"stale,omitempty"`
	JobState        string       `json:"jobState,omitempty"`
	ErrorCode       string       `json:"errorCode,omitempty"`
	Timestamp       time.Time    `json:"ts"`
}

// Ack answers one Command.
type Ack struct {
	CommandID string    `json:"commandId"`
	DeviceID  string    `json:"deviceId"`
	Accepted  bool      `json:"accepted"`
	Reason    string    `json:"reason,omitempty"`
	Timestamp time.Time `json:"ts"`
}

// Status is the retained presence message of a device.
type Status struct {
	DeviceID  string    `json:"deviceId"`
	Presence  Presence  `json:"presence"`
	Timestamp time.Time `json:"ts"`
}

// EStop is broadcast by the safety supervisor to every device of a zone.
type EStop struct {
	Zone      string    `json:"zone"`
	Reason    string    `json:"reason"`
	Timestamp time.Time `json:"ts"`
}

// SafetyTrigger asks the supervisor to start a zone E-Stop.
type SafetyTrigger struct {
	Zone      string    `json:"zone"`
	Reason    string    `json:"reason"`
	Source    string    `json:"source"`
	Timestamp time.Time `json:"ts"`
}

// SafetyResult reports how a zone E-Stop ended.
type SafetyResult struct {
	Zone      string    `json:"zone"`
	Reason    string    `json:"reason"`
	Total     int       `json:"total"`
	Stopped   int       `json:"stopped"`
	Pending   []string  `json:"pending,omitempty"`
	ElapsedMS int64     `json:"elapsedMs"`
	Complete  bool      `json:"complete"`
	Timestamp time.Time `json:"ts"`
}

// NewID returns a random 16-hex-char identifier for commands.
func NewID() string {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		panic(err) // crypto/rand failure is unrecoverable
	}
	return hex.EncodeToString(b)
}
