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

CREATE TABLE IF NOT EXISTS map_db.maps (
    id           TEXT        PRIMARY KEY,
    site         TEXT        NOT NULL,
    name         TEXT        NOT NULL,
    version      INTEGER     NOT NULL,
    status       TEXT        NOT NULL CHECK (status IN ('DRAFT', 'PUBLISHED', 'ARCHIVED')),
    node_count   INTEGER     NOT NULL DEFAULT 0,
    edge_count   INTEGER     NOT NULL DEFAULT 0,
    zone_count   INTEGER     NOT NULL DEFAULT 0,
    document     JSONB       NOT NULL,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    published_at TIMESTAMPTZ,
    UNIQUE (site, version)
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_maps_one_published_per_site
    ON map_db.maps (site)
    WHERE status = 'PUBLISHED';
`

type mapDocument struct {
	SubMaps []SubMap `json:"subMaps"`
	Nodes   []Node   `json:"nodes"`
	Edges   []Edge   `json:"edges"`
	Zones   []Zone   `json:"zones"`
	Frames  []Frame  `json:"frames"`
}

// PGStore persists versioned factory maps in PostgreSQL schema map_db.
type PGStore struct {
	db *sql.DB
}

// OpenPGStore opens a pgx/stdlib pool, pings Postgres, and ensures the map_db schema exists.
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

// EnsureSchema creates map_db tables (3-tier site_maps/warehouse_maps plus temporary v1 maps) if missing.
func (s *PGStore) EnsureSchema(ctx context.Context) error {
	if _, err := s.db.ExecContext(ctx, schemaDDL); err != nil {
		return fmt.Errorf("spatial: ensure schema: %w", err)
	}
	return s.ensureTierSchema(ctx)
}

// Close closes the database pool.
func (s *PGStore) Close() error { return s.db.Close() }

func (s *PGStore) CreateDraft(ctx context.Context, m FactoryMap) (FactoryMap, error) {
	if err := m.Validate(); err != nil {
		return FactoryMap{}, err
	}
	docBytes, err := marshalDoc(m)
	if err != nil {
		return FactoryMap{}, err
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return FactoryMap{}, fmt.Errorf("spatial: begin tx: %w", err)
	}
	defer tx.Rollback()

	// Advisory lock scoped to site prevents concurrent version number races.
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, m.Site); err != nil {
		return FactoryMap{}, fmt.Errorf("spatial: advisory lock: %w", err)
	}
	var nextVer int
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(version), 0) + 1 FROM map_db.maps WHERE site = $1`, m.Site).Scan(&nextVer); err != nil {
		return FactoryMap{}, fmt.Errorf("spatial: next version: %w", err)
	}

	now := time.Now().UTC()
	m.ID = "map_" + canonical.NewID()
	m.Version = nextVer
	m.Status = StatusDraft
	m.CreatedAt = now
	m.UpdatedAt = now
	m.PublishedAt = nil

	_, err = tx.ExecContext(ctx, `
		INSERT INTO map_db.maps
			(id, site, name, version, status, node_count, edge_count, zone_count, document, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)`,
		m.ID, m.Site, m.Name, m.Version, string(m.Status),
		len(m.Nodes), len(m.Edges), len(m.Zones), docBytes, now, now,
	)
	if err != nil {
		return FactoryMap{}, fmt.Errorf("spatial: insert draft: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return FactoryMap{}, fmt.Errorf("spatial: commit draft: %w", err)
	}
	return m, nil
}

func (s *PGStore) UpdateDraft(ctx context.Context, id string, m FactoryMap) (FactoryMap, error) {
	if err := m.Validate(); err != nil {
		return FactoryMap{}, err
	}
	docBytes, err := marshalDoc(m)
	if err != nil {
		return FactoryMap{}, err
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return FactoryMap{}, fmt.Errorf("spatial: begin tx: %w", err)
	}
	defer tx.Rollback()

	var site, status string
	var version int
	var createdAt time.Time
	err = tx.QueryRowContext(ctx, `SELECT site, version, status, created_at FROM map_db.maps WHERE id = $1 FOR UPDATE`, id).
		Scan(&site, &version, &status, &createdAt)
	if errors.Is(err, sql.ErrNoRows) {
		return FactoryMap{}, ErrNotFound
	}
	if err != nil {
		return FactoryMap{}, fmt.Errorf("spatial: lock draft: %w", err)
	}
	if MapStatus(status) != StatusDraft {
		return FactoryMap{}, ErrNotEditable
	}

	now := time.Now().UTC()
	_, err = tx.ExecContext(ctx, `
		UPDATE map_db.maps
		SET name = $1, node_count = $2, edge_count = $3, zone_count = $4, document = $5, updated_at = $6
		WHERE id = $7`,
		m.Name, len(m.Nodes), len(m.Edges), len(m.Zones), docBytes, now, id,
	)
	if err != nil {
		return FactoryMap{}, fmt.Errorf("spatial: update draft: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return FactoryMap{}, fmt.Errorf("spatial: commit update: %w", err)
	}

	m.ID, m.Site, m.Version, m.Status = id, site, version, StatusDraft
	m.CreatedAt, m.UpdatedAt, m.PublishedAt = createdAt, now, nil
	return m, nil
}

func (s *PGStore) Publish(ctx context.Context, id string) (FactoryMap, error) {
	return s.activate(ctx, id, false)
}

func (s *PGStore) Rollback(ctx context.Context, id string) (FactoryMap, error) {
	return s.activate(ctx, id, true)
}

func (s *PGStore) activate(ctx context.Context, id string, allowArchived bool) (FactoryMap, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return FactoryMap{}, fmt.Errorf("spatial: begin tx: %w", err)
	}
	defer tx.Rollback()

	m, err := scanMapRow(tx.QueryRowContext(ctx, `
		SELECT id, site, name, version, status, document, created_at, updated_at, published_at
		FROM map_db.maps WHERE id = $1 FOR UPDATE`, id))
	if err != nil {
		return FactoryMap{}, err
	}
	if !allowArchived && m.Status == StatusArchived {
		return FactoryMap{}, fmt.Errorf("%w: use rollback for archived map %s", ErrNotEditable, id)
	}
	if err := m.Validate(); err != nil {
		return FactoryMap{}, err
	}

	now := time.Now().UTC()
	if _, err := tx.ExecContext(ctx, `
		UPDATE map_db.maps SET status = 'ARCHIVED', updated_at = $1
		WHERE site = $2 AND status = 'PUBLISHED' AND id <> $3`, now, m.Site, id); err != nil {
		return FactoryMap{}, fmt.Errorf("spatial: archive prior published: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE map_db.maps SET status = 'PUBLISHED', updated_at = $1, published_at = $1
		WHERE id = $2`, now, id); err != nil {
		return FactoryMap{}, fmt.Errorf("spatial: publish target: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return FactoryMap{}, fmt.Errorf("spatial: commit publish: %w", err)
	}

	m.Status = StatusPublished
	m.UpdatedAt = now
	m.PublishedAt = &now
	return m, nil
}

func (s *PGStore) Get(ctx context.Context, id string) (FactoryMap, error) {
	return scanMapRow(s.db.QueryRowContext(ctx, `
		SELECT id, site, name, version, status, document, created_at, updated_at, published_at
		FROM map_db.maps WHERE id = $1`, id))
}

func (s *PGStore) GetActive(ctx context.Context, site string) (FactoryMap, error) {
	return scanMapRow(s.db.QueryRowContext(ctx, `
		SELECT id, site, name, version, status, document, created_at, updated_at, published_at
		FROM map_db.maps WHERE site = $1 AND status = 'PUBLISHED'`, site))
}

func (s *PGStore) List(ctx context.Context, site string) ([]MapSummary, error) {
	query := `
		SELECT id, site, name, version, status, node_count, edge_count, zone_count, updated_at, published_at
		FROM map_db.maps`
	var args []any
	if site != "" {
		query += ` WHERE site = $1`
		args = append(args, site)
	}
	query += ` ORDER BY version DESC`

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("spatial: list maps: %w", err)
	}
	defer rows.Close()

	out := []MapSummary{}
	for rows.Next() {
		var sm MapSummary
		var st string
		var pub sql.NullTime
		if err := rows.Scan(&sm.ID, &sm.Site, &sm.Name, &sm.Version, &st,
			&sm.NodeCount, &sm.EdgeCount, &sm.ZoneCount, &sm.UpdatedAt, &pub); err != nil {
			return nil, fmt.Errorf("spatial: scan summary: %w", err)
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

func marshalDoc(m FactoryMap) ([]byte, error) {
	return json.Marshal(mapDocument{
		SubMaps: m.SubMaps, Nodes: m.Nodes, Edges: m.Edges, Zones: m.Zones, Frames: m.Frames,
	})
}

func scanMapRow(row *sql.Row) (FactoryMap, error) {
	var m FactoryMap
	var st string
	var rawDoc []byte
	var pub sql.NullTime
	err := row.Scan(&m.ID, &m.Site, &m.Name, &m.Version, &st, &rawDoc, &m.CreatedAt, &m.UpdatedAt, &pub)
	if errors.Is(err, sql.ErrNoRows) {
		return FactoryMap{}, ErrNotFound
	}
	if err != nil {
		return FactoryMap{}, fmt.Errorf("spatial: scan map: %w", err)
	}
	var doc mapDocument
	if err := json.Unmarshal(rawDoc, &doc); err != nil {
		return FactoryMap{}, fmt.Errorf("spatial: decode document: %w", err)
	}
	m.Status = MapStatus(st)
	m.SubMaps, m.Nodes, m.Edges, m.Zones, m.Frames = doc.SubMaps, doc.Nodes, doc.Edges, doc.Zones, doc.Frames
	if pub.Valid {
		t := pub.Time.UTC()
		m.PublishedAt = &t
	}
	return m, nil
}
