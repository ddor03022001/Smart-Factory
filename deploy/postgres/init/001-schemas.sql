-- Executed once on first start of the postgres container.
-- Per-service schemas (see docs/03-database-schema-design.md); tables arrive with their phase.
CREATE EXTENSION IF NOT EXISTS timescaledb;
CREATE SCHEMA IF NOT EXISTS map_db;
CREATE SCHEMA IF NOT EXISTS fleet_dal_db;
CREATE SCHEMA IF NOT EXISTS orchestrator_db;
CREATE SCHEMA IF NOT EXISTS traffic_ops_db;
