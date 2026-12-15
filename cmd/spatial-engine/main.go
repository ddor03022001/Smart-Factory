// Command spatial-engine serves 3-tier factory maps (SiteMap + WarehouseMap),
// per-floor Affine coordinate transforms, and warehouse location catalogs backed by PostgreSQL map_db.
package main

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"smartfactory/internal/platform/config"
	"smartfactory/internal/platform/health"
	"smartfactory/internal/spatial"
)

func main() {
	cfg, err := config.Load()
	if err != nil {
		slog.Error("config", "err", err)
		os.Exit(1)
	}
	if os.Getenv("HTTP_ADDR") == "" {
		cfg.HTTPAddr = ":8081"
	}
	defaultWH := os.Getenv("WAREHOUSE_ID")
	if defaultWH == "" {
		defaultWH = "WH_MAIN_01"
	}
	corsOrigin := os.Getenv("CORS_ALLOW_ORIGIN")
	log := cfg.Logger()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var legacyStore spatial.Store
	var tierStore spatial.TierStore
	if cfg.DatabaseURL != "" {
		pgCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		pg, err := spatial.OpenPGStore(pgCtx, cfg.DatabaseURL)
		cancel()
		if err != nil {
			log.Error("postgres", "err", err)
			os.Exit(1)
		}
		defer pg.Close()
		legacyStore = pg
		tierStore = pg
		log.Info("spatial-engine connected to PostgreSQL map_db")
	} else {
		log.Warn("DATABASE_URL not set; using in-memory map stores")
		legacyStore = spatial.NewMemStore()
		tierStore = spatial.NewMemTierStore()
	}

	if os.Getenv("AUTO_SEED_MAP") == "true" {
		seedMaps(ctx, cfg, defaultWH, legacyStore, tierStore, log)
	}

	api := spatial.NewAPI(cfg.Site, legacyStore, tierStore, corsOrigin)
	log.Info("spatial-engine listening", "addr", cfg.HTTPAddr, "site", cfg.Site, "warehouse", defaultWH)
	if err := health.Serve(ctx, cfg.HTTPAddr, api.HTTPHandler()); err != nil {
		log.Error("http", "err", err)
		os.Exit(1)
	}
}

func seedMaps(ctx context.Context, cfg config.Config, defaultWH string, legacy spatial.Store, tiers spatial.TierStore, log *slog.Logger) {
	// 1. Seed 3-tier SiteMap + WarehouseMap if absent.
	siteDemo, whDemo := spatial.GenerateThreeTierDemo(spatial.ThreeTierDemoRequest{
		SiteID:      cfg.Site,
		WarehouseID: defaultWH,
	})
	if _, err := tiers.GetActiveSite(ctx, cfg.Site); errors.Is(err, spatial.ErrNotFound) {
		if d, err := tiers.CreateSiteDraft(ctx, siteDemo); err != nil {
			log.Error("seed site map draft", "err", err)
		} else if pub, err := tiers.PublishSite(ctx, d.ID); err != nil {
			log.Error("publish seed site map", "err", err)
		} else {
			log.Info("seeded 3-tier site map", "id", pub.ID, "warehouses", len(pub.Warehouses))
		}
	}
	if _, err := tiers.GetActiveWarehouse(ctx, defaultWH); errors.Is(err, spatial.ErrNotFound) {
		if d, err := tiers.CreateWarehouseDraft(ctx, whDemo); err != nil {
			log.Error("seed warehouse map draft", "err", err)
		} else if pub, err := tiers.PublishWarehouse(ctx, d.ID); err != nil {
			log.Error("publish seed warehouse map", "err", err)
		} else {
			log.Info("seeded 3-tier warehouse map", "id", pub.ID, "locations", len(pub.Locations), "layers", len(pub.Layers))
		}
	}

	// 2. Keep legacy v1 map seeded while web/ops-console still reads /api/v1/maps/active (removed after Step 4).
	if _, err := legacy.GetActive(ctx, cfg.Site); errors.Is(err, spatial.ErrNotFound) {
		if d, err := legacy.CreateDraft(ctx, spatial.GenerateWarehouseMap(spatial.GenerateRequest{
			Site: cfg.Site, SafetyZoneName: cfg.Zone,
		})); err == nil {
			_, _ = legacy.Publish(ctx, d.ID)
		}
	}
}
