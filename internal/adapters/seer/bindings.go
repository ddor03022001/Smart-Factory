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
	// ErrBindingsMismatch is returned when a bindings file's mapVersion or layerId mismatches config.
	ErrBindingsMismatch = errors.New("seer: bindings mapVersion or layerId mismatch")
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

// BindingsDocument is the canonical versioned local bindings file format.
type BindingsDocument struct {
	MapVersion int               `json:"mapVersion"`
	LayerID    string            `json:"layerId"`
	Bindings   map[string]string `json:"bindings"`
}

// BindingsStore keeps the last-known-good locationId <-> vendorStationId mapping
// loaded from local JSON/file sources (never calling spatial-engine over the network).
type BindingsStore struct {
	sourcePath         string
	cachePath          string
	expectedLayerID    string
	expectedMapVersion int

	mu           sync.RWMutex
	mapVersion   int
	layerID      string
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

// NewVersionedBindingsStore creates a BindingsStore that enforces expectedLayerID and expectedMapVersion.
func NewVersionedBindingsStore(sourcePath, cachePath, expectedLayerID string, expectedMapVersion int) *BindingsStore {
	return &BindingsStore{
		sourcePath:         sourcePath,
		cachePath:          cachePath,
		expectedLayerID:    strings.TrimSpace(expectedLayerID),
		expectedMapVersion: expectedMapVersion,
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

// ParseBindingsDocument parses a local JSON bindings payload along with optional
// mapVersion and layerId metadata. Supported formats:
//  1. {"mapVersion": 1, "layerId": "layer-amr", "bindings": [{"locationId":"...","vendorStationId":"..."}]}
//  2. {"mapVersion": 1, "layerId": "layer-amr", "bindings": {"LOC-01": "LM1"}}
//  3. [{"locationId": "LOC-01", "vendorStationId": "LM1"}]
//  4. {"LOC-01": "LM1"}
func ParseBindingsDocument(raw []byte) (BindingsDocument, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return BindingsDocument{}, fmt.Errorf("%w: empty payload", ErrInvalidBindings)
	}
	switch trimmed[0] {
	case '[':
		m, err := parseBindingArray(trimmed)
		if err != nil {
			return BindingsDocument{}, err
		}
		return BindingsDocument{Bindings: m}, nil
	case '{':
		var env struct {
			MapVersion int             `json:"mapVersion"`
			LayerID    string          `json:"layerId"`
			ID         string          `json:"id"`
			Bindings   json.RawMessage `json:"bindings"`
		}
		if err := json.Unmarshal(trimmed, &env); err == nil && len(bytes.TrimSpace(env.Bindings)) > 0 {
			inner := bytes.TrimSpace(env.Bindings)
			var m map[string]string
			if inner[0] == '[' {
				m, err = parseBindingArray(inner)
			} else {
				m, err = parseBindingKV(inner)
			}
			if err != nil {
				return BindingsDocument{}, err
			}
			layerID := strings.TrimSpace(env.LayerID)
			if layerID == "" {
				layerID = strings.TrimSpace(env.ID)
			}
			return BindingsDocument{
				MapVersion: env.MapVersion,
				LayerID:    layerID,
				Bindings:   m,
			}, nil
		}
		m, err := parseBindingKV(trimmed)
		if err != nil {
			return BindingsDocument{}, err
		}
		return BindingsDocument{Bindings: m}, nil
	default:
		return BindingsDocument{}, fmt.Errorf("%w: expected JSON object or array", ErrInvalidBindings)
	}
}

func parseBindingArray(raw []byte) (map[string]string, error) {
	var entries []BindingEntry
	if err := json.Unmarshal(raw, &entries); err != nil {
		return nil, fmt.Errorf("%w: decode array: %v", ErrInvalidBindings, err)
	}
	out := make(map[string]string, len(entries))
	for _, e := range entries {
		loc := strings.TrimSpace(e.LocationID)
		st := strings.TrimSpace(e.VendorStationID)
		if loc == "" || st == "" {
			continue
		}
		out[loc] = st
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%w: bindings array is empty", ErrInvalidBindings)
	}
	return out, nil
}

func parseBindingKV(raw []byte) (map[string]string, error) {
	var kv map[string]string
	if err := json.Unmarshal(raw, &kv); err != nil {
		return nil, fmt.Errorf("%w: decode object: %v", ErrInvalidBindings, err)
	}
	out := make(map[string]string, len(kv))
	for k, v := range kv {
		loc := strings.TrimSpace(k)
		st := strings.TrimSpace(v)
		if loc == "" || st == "" {
			return nil, fmt.Errorf("%w: empty locationId or stationId", ErrInvalidBindings)
		}
		out[loc] = st
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%w: bindings map is empty", ErrInvalidBindings)
	}
	return out, nil
}

// LoadJSON parses raw JSON, validates mapVersion/layerId against expected config,
// activates the snapshot, and persists it atomically (with fsync) to cachePath if configured.
// On error, any previously loaded snapshot remains untouched.
func (b *BindingsStore) LoadJSON(raw []byte) error {
	doc, err := ParseBindingsDocument(raw)
	if err != nil {
		return err
	}
	if err := b.validateMetadata(doc); err != nil {
		return err
	}
	return b.applyDoc(doc, true)
}

func (b *BindingsStore) validateMetadata(doc BindingsDocument) error {
	if b.expectedLayerID != "" && doc.LayerID != b.expectedLayerID {
		return fmt.Errorf("%w: layerId=%q, expected %q", ErrBindingsMismatch, doc.LayerID, b.expectedLayerID)
	}
	if b.expectedMapVersion > 0 && doc.MapVersion != b.expectedMapVersion {
		return fmt.Errorf("%w: mapVersion=%d, expected %d", ErrBindingsMismatch, doc.MapVersion, b.expectedMapVersion)
	}
	return nil
}

// SetMap replaces the active bindings snapshot (used by static test/inline configs).
func (b *BindingsStore) SetMap(m map[string]string) error {
	if len(m) == 0 {
		return fmt.Errorf("%w: empty map", ErrInvalidBindings)
	}
	doc := BindingsDocument{
		MapVersion: b.expectedMapVersion,
		LayerID:    b.expectedLayerID,
		Bindings:   m,
	}
	return b.applyDoc(doc, true)
}

func (b *BindingsStore) applyDoc(doc BindingsDocument, writeCache bool) error {
	fwd := make(map[string]string, len(doc.Bindings))
	rev := make(map[string]string, len(doc.Bindings))
	for k, v := range doc.Bindings {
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
	b.mapVersion = doc.MapVersion
	b.layerID = doc.LayerID
	b.locToStation = fwd
	b.stationToLoc = rev
	b.mu.Unlock()

	if writeCache && b.cachePath != "" {
		cacheDoc := BindingsDocument{
			MapVersion: doc.MapVersion,
			LayerID:    doc.LayerID,
			Bindings:   fwd,
		}
		if err := writeJSONAtomicSync(b.cachePath, cacheDoc); err != nil {
			return fmt.Errorf("seer: write bindings cache: %w", err)
		}
	}
	return nil
}

// Reload reads sourcePath and updates the active snapshot. If reading, parsing, or
// mapVersion/layerId validation fails, the last-known-good snapshot in memory is kept intact.
// If memory is empty and cachePath exists with valid matching data, cachePath is loaded.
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
		return primaryErr
	}
	if b.cachePath == "" {
		return primaryErr
	}
	raw, err := os.ReadFile(b.cachePath)
	if err != nil {
		return primaryErr
	}
	doc, err := ParseBindingsDocument(raw)
	if err != nil {
		return primaryErr
	}
	if err := b.validateMetadata(doc); err != nil {
		return primaryErr
	}
	if err := b.applyDoc(doc, false); err != nil {
		return primaryErr
	}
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

// Metadata returns the active bindings' (layerId, mapVersion).
func (b *BindingsStore) Metadata() (string, int) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.layerID, b.mapVersion
}

// writeJSONAtomicSync writes JSON to a temp file, calls f.Sync() to flush to disk,
// closes the temp file, and atomically renames it over path.
func writeJSONAtomicSync(path string, v any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, path)
}
