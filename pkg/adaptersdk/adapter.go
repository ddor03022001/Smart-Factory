// Package adaptersdk is the contract every vendor adapter implements and the
// Runner that connects an Adapter to the canonical bus.
package adaptersdk

import (
	"context"
	"encoding/json"
	"time"

	"smartfactory/pkg/bus"
	"smartfactory/pkg/canonical"
)

// Adapter translates canonical commands into one vendor's protocol.
// Implementations must be safe for concurrent use.
type Adapter interface {
	Ref() canonical.DeviceRef
	// Connect opens the vendor link and starts any background work; it must
	// stop that work when ctx is cancelled.
	Connect(ctx context.Context) error
	// Execute runs a validated, non-ESTOP command or returns the reject reason.
	Execute(ctx context.Context, cmd canonical.Command) error
	// EmergencyStop must latch the device in a stopped state without blocking.
	EmergencyStop() error
	// Snapshot returns the current device state.
	Snapshot() canonical.Telemetry
	Close() error
}

// PresenceSource is an optional interface an Adapter may implement to report
// live vendor-link connectivity. When implemented, Runner publishes ONLINE or
// OFFLINE immediately on status whenever the callback fires, complementing LWT.
type PresenceSource interface {
	Online() bool
	OnPresenceChange(fn func(online bool))
}

// PriorityAdapter is an optional interface an Adapter may implement to isolate
// normal commands (MOVE, RESUME, ...) on a dedicated worker queue so priority
// commands (ESTOP, STOP, CANCEL, PAUSE) run immediately without waiting.
type PriorityAdapter interface {
	PriorityControl() bool
}

// WillFor builds the last-will that marks ref OFFLINE if its connection drops.
// Pass it to the bus constructor.
func WillFor(ref canonical.DeviceRef) *bus.Will {
	p, _ := json.Marshal(canonical.Status{
		DeviceID: ref.ID, Presence: canonical.PresenceOffline, Timestamp: time.Now().UTC(),
	})
	return &bus.Will{Topic: ref.Topic(canonical.KindStatus), Payload: p, Retain: true}
}
