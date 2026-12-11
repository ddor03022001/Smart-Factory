// Command safety-supervisor runs the zone E-Stop fast path.
package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"smartfactory/internal/platform/config"
	"smartfactory/internal/platform/health"
	"smartfactory/internal/safety"
	"smartfactory/pkg/bus/mqttbus"
)

func main() {
	cfg, err := config.Load()
	if err != nil {
		slog.Error("config", "err", err)
		os.Exit(1)
	}
	log := cfg.Logger()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	b, err := mqttbus.Connect(mqttbus.Config{URL: cfg.MQTTURL, ClientID: "safety-" + cfg.Site + "-" + cfg.Zone, Username: cfg.MQTTUser, Password: cfg.MQTTPass})
	if err != nil {
		log.Error("mqtt", "err", err)
		os.Exit(1)
	}
	defer b.Close()

	sup, err := safety.New(safety.Config{Site: cfg.Site, Zone: cfg.Zone, Timeout: cfg.SafetyTimeout, StaleAfter: cfg.StaleAfter}, b, log)
	if err != nil {
		log.Error("safety", "err", err)
		os.Exit(1)
	}
	if err := sup.Start(ctx); err != nil {
		log.Error("start", "err", err)
		os.Exit(1)
	}
	log.Info("safety-supervisor running", "site", cfg.Site, "zone", cfg.Zone)
	if err := health.Serve(ctx, cfg.HTTPAddr, health.Handler()); err != nil {
		log.Error("http", "err", err)
		os.Exit(1)
	}
}
