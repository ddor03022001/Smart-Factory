package seer

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sync"
	"time"
)

const maxSeenCommands = 512

var (
	// ErrStateFallbackLatched signals the state file was missing or corrupt,
	// so the adapter initialized in fail-safe soft E-Stop latched state pending explicit RESUME.
	ErrStateFallbackLatched = errors.New("seer: state file missing or corrupt; starting latched until RESUME")
)

// SeenCommand records one accepted commandId persisted across restarts for idempotency.
type SeenCommand struct {
	CommandID     string    `json:"commandId"`
	Type          string    `json:"type"`
	TargetStation string    `json:"targetStation,omitempty"`
	RecordedAt    time.Time `json:"recordedAt"`
}

// PersistedState is the JSON document atomically synced to disk by StateStore.
type PersistedState struct {
	SoftEStopLatched bool          `json:"softEstopLatched"`
	SeenCommands     []SeenCommand `json:"seenCommands"`
	UpdatedAt        time.Time     `json:"updatedAt"`
}

// StateStore durably persists soft E-Stop latch state and processed commandIds
// via atomic temp-file write + fsync + rename.
type StateStore struct {
	path string

	mu               sync.RWMutex
	softEStopLatched bool
	seenOrder        []SeenCommand
	seenByID         map[string]SeenCommand
}

// OpenStateStore loads durable state from path.
// Fail-safe rule: if path is empty, missing, unreadable, or corrupt JSON,
// SoftEStopLatched starts as TRUE (requiring explicit RESUME) and ErrStateFallbackLatched is returned.
func OpenStateStore(path string) (*StateStore, error) {
	st := &StateStore{
		path:             path,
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
	if len(doc.SeenCommands) > maxSeenCommands {
		doc.SeenCommands = doc.SeenCommands[len(doc.SeenCommands)-maxSeenCommands:]
	}
	st.seenOrder = append(st.seenOrder, doc.SeenCommands...)
	for _, entry := range st.seenOrder {
		if entry.CommandID != "" {
			st.seenByID[entry.CommandID] = entry
		}
	}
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
	return s.persistLocked()
}

// HasCommand reports whether commandID was already accepted previously.
func (s *StateStore) HasCommand(commandID string) (SeenCommand, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	entry, ok := s.seenByID[commandID]
	return entry, ok
}

// RecordCommand records an accepted commandID and atomically syncs state to disk.
func (s *StateStore) RecordCommand(entry SeenCommand) error {
	if entry.CommandID == "" {
		return nil
	}
	if entry.RecordedAt.IsZero() {
		entry.RecordedAt = time.Now().UTC()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.seenByID[entry.CommandID]; !exists {
		s.seenOrder = append(s.seenOrder, entry)
		s.seenByID[entry.CommandID] = entry
		for len(s.seenOrder) > maxSeenCommands {
			evicted := s.seenOrder[0]
			s.seenOrder = s.seenOrder[1:]
			delete(s.seenByID, evicted.CommandID)
		}
	}
	return s.persistLocked()
}

func (s *StateStore) persistLocked() error {
	if s.path == "" {
		return nil
	}
	doc := PersistedState{
		SoftEStopLatched: s.softEStopLatched,
		SeenCommands:     append([]SeenCommand(nil), s.seenOrder...),
		UpdatedAt:        time.Now().UTC(),
	}
	return writeJSONAtomicSync(s.path, doc)
}
