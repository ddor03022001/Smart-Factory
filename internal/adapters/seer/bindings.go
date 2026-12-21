package seer

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

var (
	// ErrNoBindings is returned when no valid locationId -> vendorStationId bindings are loaded.
	ErrNoBindings = errors.New("seer: no location bindings loaded")
	// ErrUnknownLocation is returned when a MOVE locationId is missing from loaded bindings.
	ErrUnknownLocation = errors.New("seer: locationId not found in bindings")
	// ErrInvalidBindings wraps malformed or empty bindings payloads.
	ErrInvalidBindings = errors.New("seer: invalid bindings")
	// ErrLoadedFromCache indicates the primary source failed and the last-known-good cache was loaded.
	ErrLoadedFromCache = errors.New("seer: primary bindings unavailable, loaded last-known-good cache")
)

// StationResolver maps canonical Tier-2 locationId <-> SEER vendorStationId.
type StationResolver interface {
	Resolve(locationID string) (stationID string, err error)
	LocationForStation(stationID string) (locationID string, ok bool)
	Count() int
}

// BindingEntry matches the canonical LocationBinding JSON shape for VENDOR_MANAGED layers.
type BindingEntry struct {
	LocationID      string `json:"locationId"`
	VendorStationID string `json:"vendorStationId"`
}

// BindingsStore keeps the last-known-good locationId <-> vendorStationId mapping
// loaded from local JSON/file sources (never calling spatial-engine over the network).
type BindingsStore struct {
	sourcePath string
	cachePath  string

	mu           sync.RWMutex
	locToStation map[string]string
	stationToLoc map[string]string
}

var _ StationResolver = (*BindingsStore)(nil)

// NewBindingsStore creates a local bindings store backed by an optional source file
// and optional on-disk last-known-good cache file.
func NewBindingsStore(sourcePath, cachePath string) *BindingsStore {
	return &BindingsStore{
		sourcePath: sourcePath,
		cachePath:  cachePath,
	}
}

// NewStaticBindings builds an in-memory BindingsStore from an explicit map.
func NewStaticBindings(m map[string]string) (*BindingsStore, error) {
	bs := &BindingsStore{}
	if err := bs.SetMap(m); err != nil {
		return nil, err
	}
	return bs, nil
}

// ParseBindingsJSON parses any of three local JSON formats:
//  1. {"LOC-01": "LM1", ...}
//  2. [{"locationId": "LOC-01", "vendorStationId": "LM1"}, ...]
//  3. {"bindings": [{"locationId": "LOC-01", "vendorStationId": "LM1"}, ...]}
func ParseBindingsJSON(raw []byte) (map[string]string, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, fmt.Errorf("%w: empty payload", ErrInvalidBindings)
	}
	out := map[string]string{}

	switch trimmed[0] {
	case '[':
		var entries []BindingEntry
		if err := json.Unmarshal(trimmed, &entries); err != nil {
			return nil, fmt.Errorf("%w: decode array: %v", ErrInvalidBindings, err)
		}
		for _, e := range entries {
			loc := strings.TrimSpace(e.LocationID)
			st := strings.TrimSpace(e.VendorStationID)
			if loc == "" || st == "" {
				continue
			}
			out[loc] = st
		}
	case '{':
		// Check for {"bindings": [...]} wrapper first.
		var wrapper struct {
			Bindings json.RawMessage `json:"bindings"`
		}
		if err := json.Unmarshal(trimmed, &wrapper); err == nil && len(bytes.TrimSpace(wrapper.Bindings)) > 0 {
			return ParseBindingsJSON(wrapper.Bindings)
		}
		var kv map[string]string
		if err := json.Unmarshal(trimmed, &kv); err != nil {
			return nil, fmt.Errorf("%w: decode object: %v", ErrInvalidBindings, err)
		}
		for k, v := range kv {
			loc := strings.TrimSpace(k)
			st := strings.TrimSpace(v)
			if loc == "" || st == "" {
				return nil, fmt.Errorf("%w: empty locationId or stationId", ErrInvalidBindings)
			}
			out[loc] = st
		}
	default:
		return nil, fmt.Errorf("%w: expected JSON object or array", ErrInvalidBindings)
	}

	if len(out) == 0 {
		return nil, fmt.Errorf("%w: bindings map is empty", ErrInvalidBindings)
	}
	return out, nil
}

// LoadJSON parses raw JSON, activates it, and persists it to cachePath if configured.
// On error, any previously loaded snapshot remains untouched.
func (b *BindingsStore) LoadJSON(raw []byte) error {
	m, err := ParseBindingsJSON(raw)
	if err != nil {
		return err
	}
	return b.SetMap(m)
}

// SetMap replaces the active bindings snapshot and updates cachePath if configured.
func (b *BindingsStore) SetMap(m map[string]string) error {
	if len(m) == 0 {
		return fmt.Errorf("%w: empty map", ErrInvalidBindings)
	}
	fwd := make(map[string]string, len(m))
	rev := make(map[string]string, len(m))
	for k, v := range m {
		loc := strings.TrimSpace(k)
		st := strings.TrimSpace(v)
		if loc == "" || st == "" {
			return fmt.Errorf("%w: empty key or value", ErrInvalidBindings)
		}
		fwd[loc] = st
		if _, exists := rev[st]; !exists {
			rev[st] = loc
		}
	}

	b.mu.Lock()
	b.locToStation = fwd
	b.stationToLoc = rev
	b.mu.Unlock()

	if b.cachePath != "" {
		if err := writeJSONAtomic(b.cachePath, fwd); err != nil {
			return fmt.Errorf("seer: write bindings cache: %w", err)
		}
	}
	return nil
}

// Reload reads sourcePath and updates the active snapshot. If reading or parsing fails,
// the last-known-good snapshot in memory is kept intact. If memory is empty and cachePath
// exists with valid data, the cached snapshot is loaded and ErrLoadedFromCache is returned.
func (b *BindingsStore) Reload() error {
	if b.sourcePath != "" {
		raw, err := os.ReadFile(b.sourcePath)
		if err == nil {
			if loadErr := b.LoadJSON(raw); loadErr == nil {
				return nil
			} else {
				return b.fallbackCache(loadErr)
			}
		}
		return b.fallbackCache(fmt.Errorf("seer: read bindings %q: %w", b.sourcePath, err))
	}
	return b.fallbackCache(ErrNoBindings)
}

func (b *BindingsStore) fallbackCache(primaryErr error) error {
	if b.Count() > 0 {
		// Retain last-known-good in-memory snapshot.
		return primaryErr
	}
	if b.cachePath == "" {
		return primaryErr
	}
	raw, err := os.ReadFile(b.cachePath)
	if err != nil {
		return primaryErr
	}
	m, err := ParseBindingsJSON(raw)
	if err != nil {
		return primaryErr
	}
	fwd := make(map[string]string, len(m))
	rev := make(map[string]string, len(m))
	for loc, st := range m {
		fwd[loc] = st
		if _, exists := rev[st]; !exists {
			rev[st] = loc
		}
	}
	b.mu.Lock()
	b.locToStation = fwd
	b.stationToLoc = rev
	b.mu.Unlock()
	return fmt.Errorf("%w: %v", ErrLoadedFromCache, primaryErr)
}

// Resolve returns the SEER station ID for locationID, or ErrNoBindings / ErrUnknownLocation.
func (b *BindingsStore) Resolve(locationID string) (string, error) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	if len(b.locToStation) == 0 {
		return "", ErrNoBindings
	}
	st, ok := b.locToStation[locationID]
	if !ok {
		return "", fmt.Errorf("%w: %q", ErrUnknownLocation, locationID)
	}
	return st, nil
}

// LocationForStation reverse-maps a SEER station ID back to its canonical locationId.
func (b *BindingsStore) LocationForStation(stationID string) (string, bool) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	loc, ok := b.stationToLoc[stationID]
	return loc, ok
}

// Count returns the number of active bindings.
func (b *BindingsStore) Count() int {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return len(b.locToStation)
}

func writeJSONAtomic(path string, v any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
