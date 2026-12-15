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

// PublishStoppedWarehouseNotice is returned on Publish responses while automatic drain is not yet enforced.
const PublishStoppedWarehouseNotice = "Only publish when the warehouse is stopped (no active jobs). Automatic drain check is not yet enforced."

// Store persists versioned Tier-1 SiteMaps (scoped by siteId) and
// Tier-2/3 WarehouseMaps (scoped by globally-unique warehouseId, no site required).
type Store interface {
	CreateSiteDraft(ctx context.Context, m SiteMap) (SiteMap, error)
	UpdateSiteDraft(ctx context.Context, id string, m SiteMap) (SiteMap, error)
	PublishSite(ctx context.Context, id string) (SiteMap, error)
	GetSite(ctx context.Context, id string) (SiteMap, error)
	GetActiveSite(ctx context.Context, siteID string) (SiteMap, error)
	ListSites(ctx context.Context, siteID string) ([]SiteMapSummary, error)

	CreateWarehouseDraft(ctx context.Context, m WarehouseMap) (WarehouseMap, error)
	UpdateWarehouseDraft(ctx context.Context, id string, m WarehouseMap) (WarehouseMap, error)
	PublishWarehouse(ctx context.Context, id string) (WarehouseMap, error)
	GetWarehouse(ctx context.Context, id string) (WarehouseMap, error)
	GetActiveWarehouse(ctx context.Context, warehouseID string) (WarehouseMap, error)
	ListWarehouses(ctx context.Context, warehouseID string) ([]WarehouseMapSummary, error)
}

// MemStore is an in-memory Store for unit/E2E tests and local dev without Postgres.
type MemStore struct {
	mu          sync.RWMutex
	sites       map[string]SiteMap
	nextSiteVer map[string]int
	warehouses  map[string]WarehouseMap
	nextWHVer   map[string]int
	now         func() time.Time
}

// NewMemStore creates an empty in-memory 3-tier map store.
func NewMemStore() *MemStore {
	return &MemStore{
		sites:       map[string]SiteMap{},
		nextSiteVer: map[string]int{},
		warehouses:  map[string]WarehouseMap{},
		nextWHVer:   map[string]int{},
		now:         time.Now,
	}
}

func (s *MemStore) CreateSiteDraft(_ context.Context, m SiteMap) (SiteMap, error) {
	if err := m.Validate(); err != nil {
		return SiteMap{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now().UTC()
	s.nextSiteVer[m.SiteID]++
	m.ID = "smap_" + canonical.NewID()
	m.Version = s.nextSiteVer[m.SiteID]
	m.Status = StatusDraft
	m.CreatedAt = now
	m.UpdatedAt = now
	m.PublishedAt = nil
	cp := cloneJSON(m)
	s.sites[m.ID] = cp
	return cloneJSON(cp), nil
}

func (s *MemStore) UpdateSiteDraft(_ context.Context, id string, m SiteMap) (SiteMap, error) {
	if err := m.Validate(); err != nil {
		return SiteMap{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	cur, ok := s.sites[id]
	if !ok {
		return SiteMap{}, ErrNotFound
	}
	if cur.Status != StatusDraft {
		return SiteMap{}, ErrNotEditable
	}
	m.ID, m.SiteID, m.Version, m.Status = cur.ID, cur.SiteID, cur.Version, StatusDraft
	m.CreatedAt, m.UpdatedAt, m.PublishedAt = cur.CreatedAt, s.now().UTC(), nil
	cp := cloneJSON(m)
	s.sites[id] = cp
	return cloneJSON(cp), nil
}

// PublishSite validates the draft SiteMap and atomically switches it to PUBLISHED.
// NOTE: Only publish when affected warehouses are stopped (drain is not yet enforced).
func (s *MemStore) PublishSite(_ context.Context, id string) (SiteMap, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	target, ok := s.sites[id]
	if !ok {
		return SiteMap{}, ErrNotFound
	}
	if target.Status != StatusDraft && target.Status != StatusPublished {
		return SiteMap{}, fmt.Errorf("%w: archived site map %s cannot be published", ErrNotEditable, id)
	}
	if err := target.Validate(); err != nil {
		return SiteMap{}, err
	}
	now := s.now().UTC()
	for k, ex := range s.sites {
		if ex.SiteID == target.SiteID && ex.Status == StatusPublished && k != id {
			ex.Status = StatusArchived
			ex.UpdatedAt = now
			s.sites[k] = ex
		}
	}
	target.Status = StatusPublished
	target.UpdatedAt = now
	target.PublishedAt = &now
	s.sites[id] = cloneJSON(target)
	return cloneJSON(target), nil
}

func (s *MemStore) GetSite(_ context.Context, id string) (SiteMap, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	m, ok := s.sites[id]
	if !ok {
		return SiteMap{}, ErrNotFound
	}
	return cloneJSON(m), nil
}

func (s *MemStore) GetActiveSite(_ context.Context, siteID string) (SiteMap, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, m := range s.sites {
		if m.SiteID == siteID && m.Status == StatusPublished {
			return cloneJSON(m), nil
		}
	}
	return SiteMap{}, ErrNotFound
}

func (s *MemStore) ListSites(_ context.Context, siteID string) ([]SiteMapSummary, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := []SiteMapSummary{}
	for _, m := range s.sites {
		if siteID != "" && m.SiteID != siteID {
			continue
		}
		out = append(out, m.Summary())
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Version > out[j].Version })
	return out, nil
}

func (s *MemStore) CreateWarehouseDraft(_ context.Context, m WarehouseMap) (WarehouseMap, error) {
	if err := m.Validate(); err != nil {
		return WarehouseMap{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now().UTC()
	s.nextWHVer[m.WarehouseID]++
	m.ID = "wmap_" + canonical.NewID()
	m.Version = s.nextWHVer[m.WarehouseID]
	m.Status = StatusDraft
	m.CreatedAt = now
	m.UpdatedAt = now
	m.PublishedAt = nil
	cp := cloneJSON(m)
	s.warehouses[m.ID] = cp
	return cloneJSON(cp), nil
}

func (s *MemStore) UpdateWarehouseDraft(_ context.Context, id string, m WarehouseMap) (WarehouseMap, error) {
	if err := m.Validate(); err != nil {
		return WarehouseMap{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	cur, ok := s.warehouses[id]
	if !ok {
		return WarehouseMap{}, ErrNotFound
	}
	if cur.Status != StatusDraft {
		return WarehouseMap{}, ErrNotEditable
	}
	m.ID, m.WarehouseID, m.Version, m.Status = cur.ID, cur.WarehouseID, cur.Version, StatusDraft
	m.CreatedAt, m.UpdatedAt, m.PublishedAt = cur.CreatedAt, s.now().UTC(), nil
	cp := cloneJSON(m)
	s.warehouses[id] = cp
	return cloneJSON(cp), nil
}

// PublishWarehouse validates the draft WarehouseMap and atomically switches it to PUBLISHED.
// NOTE: Only publish when the warehouse is stopped (no active jobs). Drain is not yet enforced.
func (s *MemStore) PublishWarehouse(_ context.Context, id string) (WarehouseMap, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	target, ok := s.warehouses[id]
	if !ok {
		return WarehouseMap{}, ErrNotFound
	}
	if target.Status != StatusDraft && target.Status != StatusPublished {
		return WarehouseMap{}, fmt.Errorf("%w: archived warehouse map %s cannot be published", ErrNotEditable, id)
	}
	if err := target.Validate(); err != nil {
		return WarehouseMap{}, err
	}
	now := s.now().UTC()
	for k, ex := range s.warehouses {
		if ex.WarehouseID == target.WarehouseID && ex.Status == StatusPublished && k != id {
			ex.Status = StatusArchived
			ex.UpdatedAt = now
			s.warehouses[k] = ex
		}
	}
	target.Status = StatusPublished
	target.UpdatedAt = now
	target.PublishedAt = &now
	s.warehouses[id] = cloneJSON(target)
	return cloneJSON(target), nil
}

func (s *MemStore) GetWarehouse(_ context.Context, id string) (WarehouseMap, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	m, ok := s.warehouses[id]
	if !ok {
		return WarehouseMap{}, ErrNotFound
	}
	return cloneJSON(m), nil
}

func (s *MemStore) GetActiveWarehouse(_ context.Context, warehouseID string) (WarehouseMap, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, m := range s.warehouses {
		if m.WarehouseID == warehouseID && m.Status == StatusPublished {
			return cloneJSON(m), nil
		}
	}
	return WarehouseMap{}, ErrNotFound
}

func (s *MemStore) ListWarehouses(_ context.Context, warehouseID string) ([]WarehouseMapSummary, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := []WarehouseMapSummary{}
	for _, m := range s.warehouses {
		if warehouseID != "" && m.WarehouseID != warehouseID {
			continue
		}
		out = append(out, m.Summary())
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Version > out[j].Version })
	return out, nil
}

func cloneJSON[T any](v T) T {
	raw, _ := json.Marshal(v)
	var cp T
	_ = json.Unmarshal(raw, &cp)
	return cp
}
