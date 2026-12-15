-- Map version storage for Spatial Engine (Step 3).
-- Executed automatically on fresh PostgreSQL init; also applied idempotently by spatial-engine on startup.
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
