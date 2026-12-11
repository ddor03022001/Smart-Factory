// Command adapter-asrs-gantry connects one Siemens S7 AS/RS Gantry PLC (DB999)
// to the canonical factory bus using pkg/adaptersdk.
package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"smartfactory/internal/adapters/asrs"
	"smartfactory/internal/platform/config"
	"smartfactory/internal/platform/health"
	"smartfactory/pkg/adaptersdk"
	"smartfactory/pkg/bus/mqttbus"
	"smartfactory/pkg/canonical"
)

func main() {
	cfg, err := config.Load()
	if err != nil {
		slog.Error("config", "err", err)
		os.Exit(1)
	}
	if os.Getenv("DEVICE_ID") == "" {
		cfg.DeviceID = "GANTRY_001"
	}
	if os.Getenv("DEVICE_CLASS") == "" {
		cfg.DeviceClass = "asrs"
	}
	log := cfg.Logger()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	ref := canonical.DeviceRef{Site: cfg.Site, Zone: cfg.Zone, Class: cfg.DeviceClass, ID: cfg.DeviceID}
	s7, err := asrs.NewS7Client(asrs.S7Config{
		Host: cfg.PLCHost, Port: cfg.PLCPort, Rack: cfg.PLCRack, Slot: cfg.PLCSlot,
		DBNumber: cfg.PLCDBNumber, Timeout: cfg.PLCTimeout,
	}, log)
	if err != nil {
		log.Error("s7 client", "err", err)
		os.Exit(1)
	}
	adapter, err := asrs.NewAdapter(asrs.Config{
		Ref: ref, PollInterval: cfg.PLCPollInterval,
		ReconnectDelay: cfg.PLCReconnectDelay, ClockTimeout: cfg.PLCClockTimeout,
	}, s7, log)
	if err != nil {
		log.Error("adapter", "err", err)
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

	runner, err := adaptersdk.NewRunner(adapter, b, cfg.TelemetryInterval, log)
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
	log.Info("asrs adapter running", "device", ref.ID, "plc", cfg.PLCHost, "port", cfg.PLCPort, "db", cfg.PLCDBNumber)
	if err := runner.Run(ctx); err != nil {
		log.Error("runner", "err", err)
		os.Exit(1)
	}
}
