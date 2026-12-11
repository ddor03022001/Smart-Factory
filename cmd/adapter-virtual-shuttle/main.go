// Command adapter-virtual-shuttle runs one simulated 4-way shuttle on the bus.
package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"smartfactory/internal/platform/config"
	"smartfactory/internal/platform/health"
	"smartfactory/pkg/adaptersdk"
	"smartfactory/pkg/bus/mqttbus"
	"smartfactory/pkg/canonical"
	"smartfactory/simulators/shuttle"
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

	ref := canonical.DeviceRef{Site: cfg.Site, Zone: cfg.Zone, Class: cfg.DeviceClass, ID: cfg.DeviceID}
	dev, err := shuttle.NewVirtualShuttle(ref, 0, 0, 1000, 20*time.Millisecond)
	if err != nil {
		log.Error("simulator", "err", err)
		os.Exit(1)
	}
	b, err := mqttbus.Connect(mqttbus.Config{
		URL: cfg.MQTTURL, ClientID: "adapter-" + ref.ID, Username: cfg.MQTTUser, Password: cfg.MQTTPass,
		Will: adaptersdk.WillFor(ref),
	})
	if err != nil {
		log.Error("mqtt", "err", err)
		os.Exit(1)
	}
	defer b.Close()

	runner, err := adaptersdk.NewRunner(dev, b, cfg.TelemetryInterval, log)
	if err != nil {
		log.Error("runner", "err", err)
		os.Exit(1)
	}
	go func() {
		if err := health.Serve(ctx, cfg.HTTPAddr, health.Handler()); err != nil {
			log.Error("http", "err", err)
			stop()
		}
	}()
	log.Info("adapter running", "device", ref.ID)
	if err := runner.Run(ctx); err != nil {
		log.Error("runner", "err", err)
		os.Exit(1)
	}
}
