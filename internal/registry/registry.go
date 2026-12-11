// Package registry keeps the live device inventory, fed from the bus.
// Persistence (PostgreSQL) is added in a later phase behind the same API.
package registry

import (
	"encoding/json"
	"sort"
	"sync"
	"time"

	"smartfactory/pkg/bus"
	"smartfactory/pkg/canonical"
)

// Device is one registry entry.
type Device struct {
	Ref       canonical.DeviceRef  `json:"ref"`
	Online    bool                 `json:"online"`
	Telemetry *canonical.Telemetry `json:"telemetry,omitempty"`
	LastSeen  time.Time            `json:"lastSeen"`
}

const maxEvents = 50

// Event captures a recent bus event (command ACK or zone E-Stop result) for operators.
type Event struct {
	Kind      string                  `json:"kind"` // "ack" | "safety_result"
	Ack       *canonical.Ack          `json:"ack,omitempty"`
	Safety    *canonical.SafetyResult `json:"safety,omitempty"`
	Timestamp time.Time               `json:"ts"`
}

// Registry is safe for concurrent use. Device IDs are unique platform-wide.
type Registry struct {
	mu     sync.RWMutex
	devs   map[string]*Device
	events []Event
	now    func() time.Time
}

// New creates an empty registry.
func New() *Registry { return &Registry{devs: map[string]*Device{}, now: time.Now} }

// Watch subscribes to telemetry, presence, command acks, and safety results of every site and zone.
func (r *Registry) Watch(b bus.Bus) error {
	if err := b.Subscribe(canonical.DeviceFilter("", "", canonical.KindTelemetry), r.onTelemetry); err != nil {
		return err
	}
	if err := b.Subscribe(canonical.DeviceFilter("", "", canonical.KindStatus), r.onStatus); err != nil {
		return err
	}
	if err := b.Subscribe(canonical.DeviceFilter("", "", canonical.KindAck), r.onAck); err != nil {
		return err
	}
	return b.Subscribe(canonical.ZoneTopic("+", "+", canonical.ZoneResult), r.onSafetyResult)
}

// Events returns up to maxEvents recent events, newest first.
func (r *Registry) Events() []Event {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]Event, len(r.events))
	for i := range r.events {
		out[i] = r.events[len(r.events)-1-i]
	}
	return out
}

// Get returns a copy of one device.
func (r *Registry) Get(id string) (Device, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	d, ok := r.devs[id]
	if !ok {
		return Device{}, false
	}
	return *d, true
}

// List returns all devices sorted by ID.
func (r *Registry) List() []Device {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]Device, 0, len(r.devs))
	for _, d := range r.devs {
		out = append(out, *d)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Ref.ID < out[j].Ref.ID })
	return out
}

func (r *Registry) onTelemetry(topic string, p []byte) {
	ref, _, err := canonical.ParseDeviceTopic(topic)
	var t canonical.Telemetry
	if err != nil || json.Unmarshal(p, &t) != nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	d := r.entry(ref)
	d.Telemetry, d.LastSeen = &t, r.now()
}

func (r *Registry) onStatus(topic string, p []byte) {
	ref, _, err := canonical.ParseDeviceTopic(topic)
	var st canonical.Status
	if err != nil || json.Unmarshal(p, &st) != nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	d := r.entry(ref)
	d.Online, d.LastSeen = st.Presence == canonical.PresenceOnline, r.now()
}

func (r *Registry) onAck(_ string, p []byte) {
	var a canonical.Ack
	if json.Unmarshal(p, &a) != nil {
		return
	}
	r.recordEvent(Event{Kind: "ack", Ack: &a, Timestamp: r.now().UTC()})
}

func (r *Registry) onSafetyResult(_ string, p []byte) {
	var res canonical.SafetyResult
	if json.Unmarshal(p, &res) != nil {
		return
	}
	r.recordEvent(Event{Kind: "safety_result", Safety: &res, Timestamp: r.now().UTC()})
}

func (r *Registry) recordEvent(e Event) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, e)
	if len(r.events) > maxEvents {
		r.events = r.events[len(r.events)-maxEvents:]
	}
}

func (r *Registry) entry(ref canonical.DeviceRef) *Device {
	d, ok := r.devs[ref.ID]
	if !ok {
		d = &Device{Ref: ref}
		r.devs[ref.ID] = d
	}
	return d
}
