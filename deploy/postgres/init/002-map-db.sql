-- Legacy v1 map table (kept temporarily until web/ops-console migrates in Step 4).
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

-- Tier 1: Site Master Map (minimal warehouse placements in Site World Frame, mm).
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

-- Tier 2 + 3: Warehouse Map (globally-unique warehouse_id, no site required in warehouse APIs).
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
