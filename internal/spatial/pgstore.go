package spatial

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	"smartfactory/pkg/canonical"
)

const schemaDDL = `
CREATE SCHEMA IF NOT EXISTS map_db;

CREATE TABLE IF NOT EXISTS map_db.site_maps (
    id              TEXT        PRIMARY KEY,
    site_id         TEXT        NOT NULL,
    name            TEXT        NOT NULL,
    version         INTEGER     NOT NULL,
    status          TEXT        NOT NULL CHECK (status IN ('DRAFT', 'PUBLISHED', 'ARCHIVED')),
    warehouse_count INTEGER     NOT NULL DEFAULT 0,
    document        JSONB       NOT NULL,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    published_at    TIMESTAMPTZ,
    UNIQUE (site_id, version)
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_site_maps_one_published
    ON map_db.site_maps (site_id)
    WHERE status = 'PUBLISHED';

CREATE TABLE IF NOT EXISTS map_db.warehouse_maps (
    id             TEXT        PRIMARY KEY,
    warehouse_id   TEXT        NOT NULL,
    name           TEXT        NOT NULL,
    version        INTEGER     NOT NULL,
    status         TEXT        NOT NULL CHECK (status IN ('DRAFT', 'PUBLISHED', 'ARCHIVED')),
    location_count INTEGER     NOT NULL DEFAULT 0,
    layer_count    INTEGER     NOT NULL DEFAULT 0,
    zone_count     INTEGER     NOT NULL DEFAULT 0,
    document       JSONB       NOT NULL,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    published_at   TIMESTAMPTZ,
    UNIQUE (warehouse_id, version)
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_warehouse_maps_one_published
    ON map_db.warehouse_maps (warehouse_id)
    WHERE status = 'PUBLISHED';
`

type siteDoc struct {
	Warehouses []WarehousePlacement `json:"warehouses"`
}

type warehouseDoc struct {
	Floors    []Floor         `json:"floors"`
	Locations []Location      `json:"locations"`
	Elevators []Elevator      `json:"elevators"`
	Zones     []WarehouseZone `json:"zones"`
	Layers    []DeviceLayer   `json:"layers"`
}

// PGStore persists versioned 3-tier SiteMaps and WarehouseMaps in PostgreSQL schema map_db.
type PGStore struct {
	db *sql.DB
}

var _ Store = (*PGStore)(nil)

// OpenPGStore opens a pgx/stdlib pool, pings Postgres, and ensures map_db tables exist.
func OpenPGStore(ctx context.Context, dsn string) (*PGStore, error) {
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		return nil, fmt.Errorf("spatial: open postgres: %w", err)
	}
	db.SetMaxOpenConns(10)
	db.SetMaxIdleConns(5)
	db.SetConnMaxLifetime(30 * time.Minute)
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("spatial: ping postgres: %w", err)
	}
	s := &PGStore{db: db}
	if err := s.EnsureSchema(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

// EnsureSchema creates map_db.site_maps and map_db.warehouse_maps if missing.
func (s *PGStore) EnsureSchema(ctx context.Context) error {
	if _, err := s.db.ExecContext(ctx, schemaDDL); err != nil {
		return fmt.Errorf("spatial: ensure schema: %w", err)
	}
	return nil
}

// Close closes the database pool.
func (s *PGStore) Close() error { return s.db.Close() }

// ---- SiteMap (Tier 1) ----

func (s *PGStore) CreateSiteDraft(ctx context.Context, m SiteMap) (SiteMap, error) {
	if err := m.Validate(); err != nil {
		return SiteMap{}, err
	}
	raw, err := json.Marshal(siteDoc{Warehouses: m.Warehouses})
	if err != nil {
		return SiteMap{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return SiteMap{}, fmt.Errorf("spatial: begin tx: %w", err)
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtext('smap:' || $1))`, m.SiteID); err != nil {
		return SiteMap{}, fmt.Errorf("spatial: advisory lock: %w", err)
	}
	var nextVer int
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(version), 0) + 1 FROM map_db.site_maps WHERE site_id = $1`, m.SiteID).Scan(&nextVer); err != nil {
		return SiteMap{}, fmt.Errorf("spatial: next site version: %w", err)
	}
	now := time.Now().UTC()
	m.ID, m.Version, m.Status = "smap_"+canonical.NewID(), nextVer, StatusDraft
	m.CreatedAt, m.UpdatedAt, m.PublishedAt = now, now, nil

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO map_db.site_maps (id, site_id, name, version, status, warehouse_count, document, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`,
		m.ID, m.SiteID, m.Name, m.Version, string(m.Status), len(m.Warehouses), raw, now, now,
	); err != nil {
		return SiteMap{}, fmt.Errorf("spatial: insert site draft: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return SiteMap{}, fmt.Errorf("spatial: commit site draft: %w", err)
	}
	return m, nil
}

func (s *PGStore) UpdateSiteDraft(ctx context.Context, id string, m SiteMap) (SiteMap, error) {
	if err := m.Validate(); err != nil {
		return SiteMap{}, err
	}
	raw, err := json.Marshal(siteDoc{Warehouses: m.Warehouses})
	if err != nil {
		return SiteMap{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return SiteMap{}, fmt.Errorf("spatial: begin tx: %w", err)
	}
	defer tx.Rollback()

	var siteID, status string
	var version int
	var createdAt time.Time
	err = tx.QueryRowContext(ctx, `SELECT site_id, version, status, created_at FROM map_db.site_maps WHERE id = $1 FOR UPDATE`, id).
		Scan(&siteID, &version, &status, &createdAt)
	if errors.Is(err, sql.ErrNoRows) {
		return SiteMap{}, ErrNotFound
	}
	if err != nil {
		return SiteMap{}, fmt.Errorf("spatial: lock site draft: %w", err)
	}
	if MapStatus(status) != StatusDraft {
		return SiteMap{}, ErrNotEditable
	}
	now := time.Now().UTC()
	if _, err := tx.ExecContext(ctx, `
		UPDATE map_db.site_maps SET name = $1, warehouse_count = $2, document = $3, updated_at = $4 WHERE id = $5`,
		m.Name, len(m.Warehouses), raw, now, id,
	); err != nil {
		return SiteMap{}, fmt.Errorf("spatial: update site draft: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return SiteMap{}, fmt.Errorf("spatial: commit site update: %w", err)
	}
	m.ID, m.SiteID, m.Version, m.Status = id, siteID, version, StatusDraft
	m.CreatedAt, m.UpdatedAt, m.PublishedAt = createdAt, now, nil
	return m, nil
}

// PublishSite validates the draft SiteMap and atomically publishes it.
// NOTE: Only publish when affected warehouses are stopped (drain is not yet enforced).
func (s *PGStore) PublishSite(ctx context.Context, id string) (SiteMap, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return SiteMap{}, fmt.Errorf("spatial: begin tx: %w", err)
	}
	defer tx.Rollback()

	m, err := scanSiteRow(tx.QueryRowContext(ctx, `
		SELECT id, site_id, name, version, status, document, created_at, updated_at, published_at
		FROM map_db.site_maps WHERE id = $1 FOR UPDATE`, id))
	if err != nil {
		return SiteMap{}, err
	}
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtext('smap:' || $1))`, m.SiteID); err != nil {
		return SiteMap{}, fmt.Errorf("spatial: advisory lock: %w", err)
	}
	if m.Status != StatusDraft && m.Status != StatusPublished {
		return SiteMap{}, fmt.Errorf("%w: archived site map %s cannot be published", ErrNotEditable, id)
	}
	if err := m.Validate(); err != nil {
		return SiteMap{}, err
	}
	now := time.Now().UTC()
	if _, err := tx.ExecContext(ctx, `
		UPDATE map_db.site_maps SET status = 'ARCHIVED', updated_at = $1
		WHERE site_id = $2 AND status = 'PUBLISHED' AND id <> $3`, now, m.SiteID, id); err != nil {
		return SiteMap{}, fmt.Errorf("spatial: archive prior site map: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE map_db.site_maps SET status = 'PUBLISHED', updated_at = $1, published_at = $1 WHERE id = $2`, now, id); err != nil {
		return SiteMap{}, fmt.Errorf("spatial: publish site map: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return SiteMap{}, fmt.Errorf("spatial: commit site publish: %w", err)
	}
	m.Status, m.UpdatedAt, m.PublishedAt = StatusPublished, now, &now
	return m, nil
}

func (s *PGStore) GetSite(ctx context.Context, id string) (SiteMap, error) {
	return scanSiteRow(s.db.QueryRowContext(ctx, `
		SELECT id, site_id, name, version, status, document, created_at, updated_at, published_at
		FROM map_db.site_maps WHERE id = $1`, id))
}

func (s *PGStore) GetActiveSite(ctx context.Context, siteID string) (SiteMap, error) {
	return scanSiteRow(s.db.QueryRowContext(ctx, `
		SELECT id, site_id, name, version, status, document, created_at, updated_at, published_at
		FROM map_db.site_maps WHERE site_id = $1 AND status = 'PUBLISHED'`, siteID))
}

func (s *PGStore) ListSites(ctx context.Context, siteID string) ([]SiteMapSummary, error) {
	q := `SELECT id, site_id, name, version, status, warehouse_count, updated_at, published_at FROM map_db.site_maps`
	var args []any
	if siteID != "" {
		q += ` WHERE site_id = $1`
		args = append(args, siteID)
	}
	q += ` ORDER BY version DESC`
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("spatial: list site maps: %w", err)
	}
	defer rows.Close()
	out := []SiteMapSummary{}
	for rows.Next() {
		var sm SiteMapSummary
		var st string
		var pub sql.NullTime
		if err := rows.Scan(&sm.ID, &sm.SiteID, &sm.Name, &sm.Version, &st, &sm.WarehouseCount, &sm.UpdatedAt, &pub); err != nil {
			return nil, fmt.Errorf("spatial: scan site summary: %w", err)
		}
		sm.Status = MapStatus(st)
		if pub.Valid {
			t := pub.Time.UTC()
			sm.PublishedAt = &t
		}
		out = append(out, sm)
	}
	return out, rows.Err()
}

// ---- WarehouseMap (Tier 2 + 3, globally-unique warehouseId) ----

func (s *PGStore) CreateWarehouseDraft(ctx context.Context, m WarehouseMap) (WarehouseMap, error) {
	if err := m.Validate(); err != nil {
		return WarehouseMap{}, err
	}
	raw, err := marshalWarehouseDoc(m)
	if err != nil {
		return WarehouseMap{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return WarehouseMap{}, fmt.Errorf("spatial: begin tx: %w", err)
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtext('wmap:' || $1))`, m.WarehouseID); err != nil {
		return WarehouseMap{}, fmt.Errorf("spatial: advisory lock: %w", err)
	}
	var nextVer int
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(version), 0) + 1 FROM map_db.warehouse_maps WHERE warehouse_id = $1`, m.WarehouseID).Scan(&nextVer); err != nil {
		return WarehouseMap{}, fmt.Errorf("spatial: next warehouse version: %w", err)
	}
	now := time.Now().UTC()
	m.ID, m.Version, m.Status = "wmap_"+canonical.NewID(), nextVer, StatusDraft
	m.CreatedAt, m.UpdatedAt, m.PublishedAt = now, now, nil

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO map_db.warehouse_maps
			(id, warehouse_id, name, version, status, location_count, layer_count, zone_count, document, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)`,
		m.ID, m.WarehouseID, m.Name, m.Version, string(m.Status),
		len(m.Locations), len(m.Layers), len(m.Zones), raw, now, now,
	); err != nil {
		return WarehouseMap{}, fmt.Errorf("spatial: insert warehouse draft: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return WarehouseMap{}, fmt.Errorf("spatial: commit warehouse draft: %w", err)
	}
	return m, nil
}

func (s *PGStore) UpdateWarehouseDraft(ctx context.Context, id string, m WarehouseMap) (WarehouseMap, error) {
	if err := m.Validate(); err != nil {
		return WarehouseMap{}, err
	}
	raw, err := marshalWarehouseDoc(m)
	if err != nil {
		return WarehouseMap{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return WarehouseMap{}, fmt.Errorf("spatial: begin tx: %w", err)
	}
	defer tx.Rollback()

	var whID, status string
	var version int
	var createdAt time.Time
	err = tx.QueryRowContext(ctx, `SELECT warehouse_id, version, status, created_at FROM map_db.warehouse_maps WHERE id = $1 FOR UPDATE`, id).
		Scan(&whID, &version, &status, &createdAt)
	if errors.Is(err, sql.ErrNoRows) {
		return WarehouseMap{}, ErrNotFound
	}
	if err != nil {
		return WarehouseMap{}, fmt.Errorf("spatial: lock warehouse draft: %w", err)
	}
	if MapStatus(status) != StatusDraft {
		return WarehouseMap{}, ErrNotEditable
	}
	now := time.Now().UTC()
	if _, err := tx.ExecContext(ctx, `
		UPDATE map_db.warehouse_maps
		SET name = $1, location_count = $2, layer_count = $3, zone_count = $4, document = $5, updated_at = $6
		WHERE id = $7`,
		m.Name, len(m.Locations), len(m.Layers), len(m.Zones), raw, now, id,
	); err != nil {
		return WarehouseMap{}, fmt.Errorf("spatial: update warehouse draft: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return WarehouseMap{}, fmt.Errorf("spatial: commit warehouse update: %w", err)
	}
	m.ID, m.WarehouseID, m.Version, m.Status = id, whID, version, StatusDraft
	m.CreatedAt, m.UpdatedAt, m.PublishedAt = createdAt, now, nil
	return m, nil
}

// PublishWarehouse validates the draft WarehouseMap and atomically publishes it.
// NOTE: Only publish when the warehouse is stopped (no active jobs). Drain is not yet enforced.
func (s *PGStore) PublishWarehouse(ctx context.Context, id string) (WarehouseMap, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return WarehouseMap{}, fmt.Errorf("spatial: begin tx: %w", err)
	}
	defer tx.Rollback()

	m, err := scanWarehouseRow(tx.QueryRowContext(ctx, `
		SELECT id, warehouse_id, name, version, status, document, created_at, updated_at, published_at
		FROM map_db.warehouse_maps WHERE id = $1 FOR UPDATE`, id))
	if err != nil {
		return WarehouseMap{}, err
	}
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtext('wmap:' || $1))`, m.WarehouseID); err != nil {
		return WarehouseMap{}, fmt.Errorf("spatial: advisory lock: %w", err)
	}
	if m.Status != StatusDraft && m.Status != StatusPublished {
		return WarehouseMap{}, fmt.Errorf("%w: archived warehouse map %s cannot be published", ErrNotEditable, id)
	}
	if err := m.Validate(); err != nil {
		return WarehouseMap{}, err
	}
	now := time.Now().UTC()
	if _, err := tx.ExecContext(ctx, `
		UPDATE map_db.warehouse_maps SET status = 'ARCHIVED', updated_at = $1
		WHERE warehouse_id = $2 AND status = 'PUBLISHED' AND id <> $3`, now, m.WarehouseID, id); err != nil {
		return WarehouseMap{}, fmt.Errorf("spatial: archive prior warehouse map: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE map_db.warehouse_maps SET status = 'PUBLISHED', updated_at = $1, published_at = $1 WHERE id = $2`, now, id); err != nil {
		return WarehouseMap{}, fmt.Errorf("spatial: publish warehouse map: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return WarehouseMap{}, fmt.Errorf("spatial: commit warehouse publish: %w", err)
	}
	m.Status, m.UpdatedAt, m.PublishedAt = StatusPublished, now, &now
	return m, nil
}

func (s *PGStore) GetWarehouse(ctx context.Context, id string) (WarehouseMap, error) {
	return scanWarehouseRow(s.db.QueryRowContext(ctx, `
		SELECT id, warehouse_id, name, version, status, document, created_at, updated_at, published_at
		FROM map_db.warehouse_maps WHERE id = $1`, id))
}

func (s *PGStore) GetActiveWarehouse(ctx context.Context, warehouseID string) (WarehouseMap, error) {
	return scanWarehouseRow(s.db.QueryRowContext(ctx, `
		SELECT id, warehouse_id, name, version, status, document, created_at, updated_at, published_at
		FROM map_db.warehouse_maps WHERE warehouse_id = $1 AND status = 'PUBLISHED'`, warehouseID))
}

func (s *PGStore) ListWarehouses(ctx context.Context, warehouseID string) ([]WarehouseMapSummary, error) {
	q := `SELECT id, warehouse_id, name, version, status, location_count, layer_count, zone_count, updated_at, published_at FROM map_db.warehouse_maps`
	var args []any
	if warehouseID != "" {
		q += ` WHERE warehouse_id = $1`
		args = append(args, warehouseID)
	}
	q += ` ORDER BY version DESC`
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("spatial: list warehouse maps: %w", err)
	}
	defer rows.Close()
	out := []WarehouseMapSummary{}
	for rows.Next() {
		var wm WarehouseMapSummary
		var st string
		var pub sql.NullTime
		if err := rows.Scan(&wm.ID, &wm.WarehouseID, &wm.Name, &wm.Version, &st,
			&wm.LocationCount, &wm.LayerCount, &wm.ZoneCount, &wm.UpdatedAt, &pub); err != nil {
			return nil, fmt.Errorf("spatial: scan warehouse summary: %w", err)
		}
		wm.Status = MapStatus(st)
		if pub.Valid {
			t := pub.Time.UTC()
			wm.PublishedAt = &t
		}
		out = append(out, wm)
	}
	return out, rows.Err()
}

func marshalWarehouseDoc(m WarehouseMap) ([]byte, error) {
	return json.Marshal(warehouseDoc{
		Floors: m.Floors, Locations: m.Locations, Elevators: m.Elevators, Zones: m.Zones, Layers: m.Layers,
	})
}

func scanSiteRow(row *sql.Row) (SiteMap, error) {
	var m SiteMap
	var st string
	var raw []byte
	var pub sql.NullTime
	err := row.Scan(&m.ID, &m.SiteID, &m.Name, &m.Version, &st, &raw, &m.CreatedAt, &m.UpdatedAt, &pub)
	if errors.Is(err, sql.ErrNoRows) {
		return SiteMap{}, ErrNotFound
	}
	if err != nil {
		return SiteMap{}, fmt.Errorf("spatial: scan site map: %w", err)
	}
	var doc siteDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		return SiteMap{}, fmt.Errorf("spatial: decode site doc: %w", err)
	}
	m.Status, m.Warehouses = MapStatus(st), doc.Warehouses
	if pub.Valid {
		t := pub.Time.UTC()
		m.PublishedAt = &t
	}
	return m, nil
}

func scanWarehouseRow(row *sql.Row) (WarehouseMap, error) {
	var m WarehouseMap
	var st string
	var raw []byte
	var pub sql.NullTime
	err := row.Scan(&m.ID, &m.WarehouseID, &m.Name, &m.Version, &st, &raw, &m.CreatedAt, &m.UpdatedAt, &pub)
	if errors.Is(err, sql.ErrNoRows) {
		return WarehouseMap{}, ErrNotFound
	}
	if err != nil {
		return WarehouseMap{}, fmt.Errorf("spatial: scan warehouse map: %w", err)
	}
	var doc warehouseDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		return WarehouseMap{}, fmt.Errorf("spatial: decode warehouse doc: %w", err)
	}
	m.Status = MapStatus(st)
	m.Floors, m.Locations, m.Elevators, m.Zones, m.Layers = doc.Floors, doc.Locations, doc.Elevators, doc.Zones, doc.Layers
	if pub.Valid {
		t := pub.Time.UTC()
		m.PublishedAt = &t
	}
	return m, nil
}
