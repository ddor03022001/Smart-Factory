package seer

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sync"
	"time"
)

const (
	// DefaultMaxSeenCommands caps how many processed commandIds are retained on disk
	// (oldest entries are evicted FIFO once exceeded).
	DefaultMaxSeenCommands = 512
	// DefaultSeenCommandTTL is the retention window for processed commandIds;
	// entries older than this duration are pruned on load and before persisting.
	DefaultSeenCommandTTL = 24 * time.Hour
	// maxHardwareEStopEvents caps retained hardware E-Stop audit trace entries on disk.
	maxHardwareEStopEvents = 64
)

var (
	// ErrStateFallbackLatched signals the state file was missing or corrupt,
	// so the adapter initialized in fail-safe soft E-Stop latched state pending explicit RESUME.
	ErrStateFallbackLatched = errors.New("seer: state file missing or corrupt; starting latched until RESUME")
)

// CommandOutcome records the durable dispatch status of a commandId.
//
// Write-ahead policy:
//   - Before transmitting a motion command (3051) over TCP, the adapter atomically
//     persists OutcomeUnknown (f.Sync + rename) to disk.
//   - If the robot replies with ret_code == 0, the entry transitions to OutcomeAccepted.
//   - If the robot replies with ret_code != 0 (explicit rejection), it transitions to OutcomeRejected.
//   - If the adapter crashes, times out, or loses TCP before receiving the reply,
//     the entry stays OutcomeUnknown ("delivery to robot uncertain"): resending the same
//     commandId will NEVER blindly issue a second motion command.
type CommandOutcome string

const (
	OutcomeUnknown    CommandOutcome = "UNKNOWN"
	OutcomeAccepted   CommandOutcome = "ACCEPTED"
	OutcomeRejected   CommandOutcome = "REJECTED"
	OutcomeReconciled CommandOutcome = "RECONCILED"
)

// SeenCommand records one commandId persisted across restarts for idempotency.
type SeenCommand struct {
	CommandID     string         `json:"commandId"`
	Type          string         `json:"type"`
	TargetStation string         `json:"targetStation,omitempty"`
	Outcome       CommandOutcome `json:"outcome"`
	RecordedAt    time.Time      `json:"recordedAt"`
}

// HardwareEStopEvent records one durable audit trace entry for hardware E-Stop
// detection, clearance, or canceled navigation task, preserved across adapter restarts.
type HardwareEStopEvent struct {
	Event           string    `json:"event"` // "DETECTED" | "CLEARED" | "TASK_CANCELED"
	Emergency       bool      `json:"emergency,omitempty"`
	DriverEmc       bool      `json:"driverEmc,omitempty"`
	CanceledTarget  string    `json:"canceledTarget,omitempty"`
	CanceledTaskIDs []string  `json:"canceledTaskIds,omitempty"`
	Timestamp       time.Time `json:"ts"`
}

// PersistedState is the JSON document atomically synced to disk by StateStore.
type PersistedState struct {
	SoftEStopLatched       bool                 `json:"softEstopLatched"`
	HardwareEStopPending   bool                 `json:"hardwareEstopPending,omitempty"`
	LastHardwareEStopAt    *time.Time           `json:"lastHardwareEstopAt,omitempty"`
	LastHardwareEStopClear *time.Time           `json:"lastHardwareEstopClear,omitempty"`
	HardwareEStopEvents    []HardwareEStopEvent `json:"hardwareEstopEvents,omitempty"`
	SeenCommands           []SeenCommand        `json:"seenCommands"`
	UpdatedAt              time.Time            `json:"updatedAt"`
}

// StateOptions controls retention bounds and clock injection for StateStore.
type StateOptions struct {
	MaxSeen int
	TTL     time.Duration
	Now     func() time.Time
}

// StateStore durably persists soft E-Stop latch state, hardware E-Stop trace, and processed
// commandIds via atomic temp-file write + fsync + rename, bounded by max size and TTL.
type StateStore struct {
	path    string
	maxSeen int
	ttl     time.Duration
	now     func() time.Time

	mu                     sync.RWMutex
	softEStopLatched       bool
	hardwareEStopPending   bool
	lastHardwareEStopAt    *time.Time
	lastHardwareEStopClear *time.Time
	hwEvents               []HardwareEStopEvent
	seenOrder              []SeenCommand
	seenByID               map[string]SeenCommand
}

// OpenStateStore loads durable state from path using default size/TTL bounds.
func OpenStateStore(path string) (*StateStore, error) {
	return OpenStateStoreWithOptions(path, StateOptions{})
}

// OpenStateStoreWithOptions loads durable state from path with explicit retention limits.
// Fail-safe rule: if path is empty, missing, unreadable, or corrupt JSON,
// SoftEStopLatched starts as TRUE (requiring explicit RESUME) and ErrStateFallbackLatched is returned.
func OpenStateStoreWithOptions(path string, opts StateOptions) (*StateStore, error) {
	if opts.MaxSeen <= 0 {
		opts.MaxSeen = DefaultMaxSeenCommands
	}
	if opts.TTL <= 0 {
		opts.TTL = DefaultSeenCommandTTL
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	st := &StateStore{
		path:             path,
		maxSeen:          opts.MaxSeen,
		ttl:              opts.TTL,
		now:              opts.Now,
		softEStopLatched: true, // fail-safe default until proven otherwise from valid file
		seenByID:         map[string]SeenCommand{},
	}
	if path == "" {
		return st, fmt.Errorf("%w: no state file configured", ErrStateFallbackLatched)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return st, fmt.Errorf("%w: %s not found", ErrStateFallbackLatched, path)
		}
		return st, fmt.Errorf("%w: read %s: %v", ErrStateFallbackLatched, path, err)
	}
	var doc PersistedState
	if err := json.Unmarshal(raw, &doc); err != nil {
		return st, fmt.Errorf("%w: corrupt JSON in %s: %v", ErrStateFallbackLatched, path, err)
	}
	st.softEStopLatched = doc.SoftEStopLatched
	st.hardwareEStopPending = doc.HardwareEStopPending
	if doc.LastHardwareEStopAt != nil {
		t := *doc.LastHardwareEStopAt
		st.lastHardwareEStopAt = &t
	}
	if doc.LastHardwareEStopClear != nil {
		t := *doc.LastHardwareEStopClear
		st.lastHardwareEStopClear = &t
	}
	if len(doc.HardwareEStopEvents) > 0 {
		st.hwEvents = append([]HardwareEStopEvent(nil), doc.HardwareEStopEvents...)
		if len(st.hwEvents) > maxHardwareEStopEvents {
			st.hwEvents = st.hwEvents[len(st.hwEvents)-maxHardwareEStopEvents:]
		}
	}
	for _, entry := range doc.SeenCommands {
		if entry.CommandID == "" {
			continue
		}
		if entry.Outcome == "" {
			entry.Outcome = OutcomeAccepted
		}
		st.seenOrder = append(st.seenOrder, entry)
		st.seenByID[entry.CommandID] = entry
	}
	st.pruneLocked()
	return st, nil
}

// SoftEStopLatched reports whether software E-Stop is currently latched.
func (s *StateStore) SoftEStopLatched() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.softEStopLatched
}

// SetSoftEStopLatched updates the soft E-Stop latch and atomically syncs state to disk.
func (s *StateStore) SetSoftEStopLatched(latched bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.softEStopLatched = latched
	if !latched {
		s.hardwareEStopPending = false
	}
	s.pruneLocked()
	return s.persistLocked()
}

// RecordHardwareEStopDetected atomically latches internal E-Stop (without sending 6004)
// and records a durable hardware E-Stop DETECTED trace entry on disk.
func (s *StateStore) RecordHardwareEStopDetected(emergency, driverEmc bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now().UTC()
	s.softEStopLatched = true
	s.hardwareEStopPending = true
	s.lastHardwareEStopAt = &now
	s.appendHWEventLocked(HardwareEStopEvent{
		Event:     "DETECTED",
		Emergency: emergency,
		DriverEmc: driverEmc,
		Timestamp: now,
	})
	s.pruneLocked()
	return s.persistLocked()
}

// RecordHardwareEStopTaskCanceled appends a durable TASK_CANCELED trace entry on disk.
func (s *StateStore) RecordHardwareEStopTaskCanceled(target string, taskIDs []string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now().UTC()
	s.appendHWEventLocked(HardwareEStopEvent{
		Event:           "TASK_CANCELED",
		CanceledTarget:  target,
		CanceledTaskIDs: append([]string(nil), taskIDs...),
		Timestamp:       now,
	})
	s.pruneLocked()
	return s.persistLocked()
}

// RecordHardwareEStopCleared appends a durable CLEARED trace entry on disk while
// keeping SoftEStopLatched and HardwareEStopPending true until explicit RESUME.
func (s *StateStore) RecordHardwareEStopCleared() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now().UTC()
	s.lastHardwareEStopClear = &now
	s.appendHWEventLocked(HardwareEStopEvent{
		Event:     "CLEARED",
		Timestamp: now,
	})
	s.pruneLocked()
	return s.persistLocked()
}

// HardwareEStopPending reports whether a hardware E-Stop was observed and has not yet
// been cleared by an explicit RESUME.
func (s *StateStore) HardwareEStopPending() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.hardwareEStopPending
}

// LastHardwareEStopAt returns the UTC timestamp of the latest observed hardware E-Stop, if any.
func (s *StateStore) LastHardwareEStopAt() *time.Time {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.lastHardwareEStopAt == nil {
		return nil
	}
	cp := *s.lastHardwareEStopAt
	return &cp
}

// HardwareEStopEvents returns a copy of the durable hardware E-Stop audit trace.
func (s *StateStore) HardwareEStopEvents() []HardwareEStopEvent {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]HardwareEStopEvent, len(s.hwEvents))
	for i, ev := range s.hwEvents {
		ev.CanceledTaskIDs = append([]string(nil), ev.CanceledTaskIDs...)
		out[i] = ev
	}
	return out
}

func (s *StateStore) appendHWEventLocked(ev HardwareEStopEvent) {
	s.hwEvents = append(s.hwEvents, ev)
	if len(s.hwEvents) > maxHardwareEStopEvents {
		s.hwEvents = s.hwEvents[len(s.hwEvents)-maxHardwareEStopEvents:]
	}
}

// HasCommand reports whether commandID is within the active retention window.
func (s *StateStore) HasCommand(commandID string) (SeenCommand, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneLocked()
	entry, ok := s.seenByID[commandID]
	return entry, ok
}

// PendingUnknown returns the latest unresolved OutcomeUnknown command, if any.
// While an unresolved UNKNOWN command exists, new MOVE commands must be rejected
// until reconciled via 1110 (TaskStatus) or explicitly cleared by CANCEL/STOP.
func (s *StateStore) PendingUnknown() (SeenCommand, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneLocked()
	for i := len(s.seenOrder) - 1; i >= 0; i-- {
		if s.seenOrder[i].Outcome == OutcomeUnknown {
			return s.seenOrder[i], true
		}
	}
	return SeenCommand{}, false
}

// ResolveAllUnknown transitions all unresolved OutcomeUnknown entries to outcome
// (e.g. OutcomeReconciled after explicit operator CANCEL/STOP) while keeping
// their commandIds retained for duplicate protection, and atomically syncs to disk.
func (s *StateStore) ResolveAllUnknown(outcome CommandOutcome) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	changed := false
	for i := range s.seenOrder {
		if s.seenOrder[i].Outcome == OutcomeUnknown {
			s.seenOrder[i].Outcome = outcome
			s.seenByID[s.seenOrder[i].CommandID] = s.seenOrder[i]
			changed = true
		}
	}
	if !changed {
		return nil
	}
	s.pruneLocked()
	return s.persistLocked()
}

// RecordPending writes commandID with OutcomeUnknown atomically (with fsync)
// BEFORE sending a motion command to the robot.
func (s *StateStore) RecordPending(commandID, cmdType, targetStation string) error {
	return s.RecordCommand(SeenCommand{
		CommandID:     commandID,
		Type:          cmdType,
		TargetStation: targetStation,
		Outcome:       OutcomeUnknown,
		RecordedAt:    s.now().UTC(),
	})
}

// SetCommandOutcome transitions an existing write-ahead commandId to OutcomeAccepted
// or OutcomeRejected and atomically syncs state to disk.
func (s *StateStore) SetCommandOutcome(commandID string, outcome CommandOutcome) error {
	if commandID == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, ok := s.seenByID[commandID]
	if !ok {
		return nil
	}
	entry.Outcome = outcome
	s.seenByID[commandID] = entry
	for i := range s.seenOrder {
		if s.seenOrder[i].CommandID == commandID {
			s.seenOrder[i].Outcome = outcome
			break
		}
	}
	s.pruneLocked()
	return s.persistLocked()
}

// RecordCommand records or updates a commandId entry, applies TTL/size pruning,
// and atomically syncs state to disk.
func (s *StateStore) RecordCommand(entry SeenCommand) error {
	if entry.CommandID == "" {
		return nil
	}
	if entry.RecordedAt.IsZero() {
		entry.RecordedAt = s.now().UTC()
	}
	if entry.Outcome == "" {
		entry.Outcome = OutcomeAccepted
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.seenByID[entry.CommandID]; exists {
		s.seenByID[entry.CommandID] = entry
		for i := range s.seenOrder {
			if s.seenOrder[i].CommandID == entry.CommandID {
				s.seenOrder[i] = entry
				break
			}
		}
	} else {
		s.seenOrder = append(s.seenOrder, entry)
		s.seenByID[entry.CommandID] = entry
	}
	s.pruneLocked()
	return s.persistLocked()
}

// Len returns the number of currently retained commandId records (after pruning expired entries).
func (s *StateStore) Len() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneLocked()
	return len(s.seenOrder)
}

func (s *StateStore) pruneLocked() {
	cutoff := s.now().UTC().Add(-s.ttl)
	kept := s.seenOrder[:0]
	for _, entry := range s.seenOrder {
		if !entry.RecordedAt.IsZero() && entry.RecordedAt.Before(cutoff) {
			delete(s.seenByID, entry.CommandID)
			continue
		}
		kept = append(kept, entry)
	}
	s.seenOrder = kept
	for len(s.seenOrder) > s.maxSeen {
		evicted := s.seenOrder[0]
		s.seenOrder = s.seenOrder[1:]
		delete(s.seenByID, evicted.CommandID)
	}
}

func (s *StateStore) persistLocked() error {
	if s.path == "" {
		return nil
	}
	doc := PersistedState{
		SoftEStopLatched:       s.softEStopLatched,
		HardwareEStopPending:   s.hardwareEStopPending,
		LastHardwareEStopAt:    s.lastHardwareEStopAt,
		LastHardwareEStopClear: s.lastHardwareEStopClear,
		HardwareEStopEvents:    append([]HardwareEStopEvent(nil), s.hwEvents...),
		SeenCommands:           append([]SeenCommand(nil), s.seenOrder...),
		UpdatedAt:              s.now().UTC(),
	}
	return writeJSONAtomicSync(s.path, doc)
}
