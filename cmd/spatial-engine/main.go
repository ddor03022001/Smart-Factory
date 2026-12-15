// Command spatial-engine serves multi-floor factory maps, Affine coordinate
// transforms, and SafeArea containment backed by PostgreSQL map_db.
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
	log := cfg.Logger()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var store spatial.Store
	if cfg.DatabaseURL != "" {
		pgCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		pg, err := spatial.OpenPGStore(pgCtx, cfg.DatabaseURL)
		cancel()
		if err != nil {
			log.Error("postgres", "err", err)
			os.Exit(1)
		}
		defer pg.Close()
		store = pg
		log.Info("spatial-engine connected to PostgreSQL map_db")
	} else {
		log.Warn("DATABASE_URL not set; using in-memory map store")
		store = spatial.NewMemStore()
	}

	if os.Getenv("AUTO_SEED_MAP") == "true" {
		if _, err := store.GetActive(ctx, cfg.Site); errors.Is(err, spatial.ErrNotFound) {
			draft, err := store.CreateDraft(ctx, spatial.GenerateWarehouseMap(spatial.GenerateRequest{
				Site:           cfg.Site,
				SafetyZoneName: cfg.Zone,
			}))
			if err != nil {
				log.Error("seed draft map", "err", err)
			} else if pub, err := store.Publish(ctx, draft.ID); err != nil {
				log.Error("publish seed map", "err", err)
			} else {
				log.Info("seeded default factory map", "id", pub.ID, "nodes", len(pub.Nodes), "edges", len(pub.Edges))
			}
		}
	}

	log.Info("spatial-engine listening", "addr", cfg.HTTPAddr, "site", cfg.Site)
	if err := health.Serve(ctx, cfg.HTTPAddr, spatial.NewHandler(cfg.Site, store)); err != nil {
		log.Error("http", "err", err)
		os.Exit(1)
	}
}
