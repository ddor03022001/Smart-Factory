package spatial

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"

	"smartfactory/pkg/canonical"
)

var (
	// ErrNotFound is returned when no matching map or active map exists.
	ErrNotFound = errors.New("spatial: map not found")
	// ErrNotEditable is returned when attempting to modify a non-DRAFT map.
	ErrNotEditable = errors.New("spatial: only DRAFT maps can be edited")
)

// Store persists versioned factory maps.
type Store interface {
	CreateDraft(ctx context.Context, m FactoryMap) (FactoryMap, error)
	UpdateDraft(ctx context.Context, id string, m FactoryMap) (FactoryMap, error)
	Publish(ctx context.Context, id string) (FactoryMap, error)
	Rollback(ctx context.Context, id string) (FactoryMap, error)
	Get(ctx context.Context, id string) (FactoryMap, error)
	GetActive(ctx context.Context, site string) (FactoryMap, error)
	List(ctx context.Context, site string) ([]MapSummary, error)
}

// MemStore is an in-memory Store for unit tests, E2E tests, and local dev without Postgres.
type MemStore struct {
	mu      sync.RWMutex
	maps    map[string]FactoryMap
	nextVer map[string]int
	now     func() time.Time
}

// NewMemStore creates an empty in-memory map store.
func NewMemStore() *MemStore {
	return &MemStore{
		maps:    map[string]FactoryMap{},
		nextVer: map[string]int{},
		now:     time.Now,
	}
}

func (s *MemStore) CreateDraft(_ context.Context, m FactoryMap) (FactoryMap, error) {
	if err := m.Validate(); err != nil {
		return FactoryMap{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now().UTC()
	s.nextVer[m.Site]++
	m.ID = "map_" + canonical.NewID()
	m.Version = s.nextVer[m.Site]
	m.Status = StatusDraft
	m.CreatedAt = now
	m.UpdatedAt = now
	m.PublishedAt = nil
	cp := cloneMap(m)
	s.maps[m.ID] = cp
	return cloneMap(cp), nil
}

func (s *MemStore) UpdateDraft(_ context.Context, id string, m FactoryMap) (FactoryMap, error) {
	if err := m.Validate(); err != nil {
		return FactoryMap{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	cur, ok := s.maps[id]
	if !ok {
		return FactoryMap{}, ErrNotFound
	}
	if cur.Status != StatusDraft {
		return FactoryMap{}, ErrNotEditable
	}
	m.ID = cur.ID
	m.Site = cur.Site
	m.Version = cur.Version
	m.Status = StatusDraft
	m.CreatedAt = cur.CreatedAt
	m.UpdatedAt = s.now().UTC()
	m.PublishedAt = nil
	cp := cloneMap(m)
	s.maps[id] = cp
	return cloneMap(cp), nil
}

func (s *MemStore) Publish(_ context.Context, id string) (FactoryMap, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.activateLocked(id, false)
}

func (s *MemStore) Rollback(_ context.Context, id string) (FactoryMap, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.activateLocked(id, true)
}

func (s *MemStore) activateLocked(id string, allowArchived bool) (FactoryMap, error) {
	target, ok := s.maps[id]
	if !ok {
		return FactoryMap{}, ErrNotFound
	}
	if !allowArchived && target.Status == StatusArchived {
		return FactoryMap{}, fmt.Errorf("%w: use rollback for archived map %s", ErrNotEditable, id)
	}
	if err := target.Validate(); err != nil {
		return FactoryMap{}, err
	}
	now := s.now().UTC()
	for k, existing := range s.maps {
		if existing.Site == target.Site && existing.Status == StatusPublished && k != id {
			existing.Status = StatusArchived
			existing.UpdatedAt = now
			s.maps[k] = existing
		}
	}
	target.Status = StatusPublished
	target.UpdatedAt = now
	target.PublishedAt = &now
	s.maps[id] = cloneMap(target)
	return cloneMap(target), nil
}

func (s *MemStore) Get(_ context.Context, id string) (FactoryMap, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	m, ok := s.maps[id]
	if !ok {
		return FactoryMap{}, ErrNotFound
	}
	return cloneMap(m), nil
}

func (s *MemStore) GetActive(_ context.Context, site string) (FactoryMap, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, m := range s.maps {
		if m.Site == site && m.Status == StatusPublished {
			return cloneMap(m), nil
		}
	}
	return FactoryMap{}, ErrNotFound
}

func (s *MemStore) List(_ context.Context, site string) ([]MapSummary, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []MapSummary
	for _, m := range s.maps {
		if site != "" && m.Site != site {
			continue
		}
		out = append(out, m.Summary())
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Version > out[j].Version })
	return out, nil
}

func cloneMap(m FactoryMap) FactoryMap {
	raw, _ := json.Marshal(m)
	var cp FactoryMap
	_ = json.Unmarshal(raw, &cp)
	return cp
}
