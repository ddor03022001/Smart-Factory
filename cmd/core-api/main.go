// Command core-api serves the REST API and maintains the device registry.
package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"smartfactory/internal/api"
	"smartfactory/internal/platform/config"
	"smartfactory/internal/platform/health"
	"smartfactory/internal/registry"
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

	b, err := mqttbus.Connect(mqttbus.Config{URL: cfg.MQTTURL, ClientID: "core-api-" + cfg.Site, Username: cfg.MQTTUser, Password: cfg.MQTTPass})
	if err != nil {
		log.Error("mqtt", "err", err)
		os.Exit(1)
	}
	defer b.Close()

	reg := registry.New()
	if err := reg.Watch(b); err != nil {
		log.Error("registry watch", "err", err)
		os.Exit(1)
	}
	log.Info("core-api listening", "addr", cfg.HTTPAddr)
	if err := health.Serve(ctx, cfg.HTTPAddr, api.New(cfg.Site, reg, b)); err != nil {
		log.Error("http", "err", err)
		os.Exit(1)
	}
}
