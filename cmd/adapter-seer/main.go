// Command adapter-seer connects one SEER/RBK AMR controller (virtual or real)
// to the canonical factory MQTT bus using pkg/adaptersdk.
package main

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"smartfactory/internal/adapters/seer"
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
		cfg.DeviceID = "VAMR-001"
	}
	if os.Getenv("DEVICE_CLASS") == "" {
		cfg.DeviceClass = "amr"
	}
	seerCfg, err := seer.LoadEnvConfig()
	if err != nil {
		slog.Error("seer config", "err", err)
		os.Exit(1)
	}

	log := cfg.Logger()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	ref := canonical.DeviceRef{Site: cfg.Site, Zone: cfg.Zone, Class: cfg.DeviceClass, ID: cfg.DeviceID}

	// 1. Load local locationId -> vendorStationId bindings (never calls spatial-engine).
	bindings := seer.NewVersionedBindingsStore(
		seerCfg.BindingsFile,
		seerCfg.BindingsCache,
		seerCfg.LayerID,
		seerCfg.MapVersion,
	)
	if seerCfg.BindingsJSON != "" {
		if err := bindings.LoadJSON([]byte(seerCfg.BindingsJSON)); err != nil {
			log.Warn("inline SEER_BINDINGS_JSON invalid; MOVE will be rejected until valid bindings load", "err", err)
		}
	} else if err := bindings.Reload(); err != nil {
		if errors.Is(err, seer.ErrLoadedFromCache) {
			log.Warn("loaded last-known-good SEER bindings from cache", "err", err, "count", bindings.Count())
		} else {
			log.Warn("no SEER bindings loaded; MOVE commands will be rejected", "err", err)
		}
	} else {
		lid, ver := bindings.Metadata()
		log.Info("loaded SEER bindings", "count", bindings.Count(), "layerId", lid, "mapVersion", ver)
	}

	// 2. Open durable state file (missing or corrupt starts fail-safe latched pending explicit RESUME).
	state, err := seer.OpenStateStoreWithOptions(seerCfg.StateFile, seer.StateOptions{
		MaxSeen: seerCfg.MaxSeenCommands,
		TTL:     seerCfg.SeenCommandTTL,
	})
	if err != nil {
		log.Warn("SEER adapter starting in fail-safe soft E-Stop latched state (NOT safety-rated hardware E-Stop); explicit RESUME required",
			"stateFile", seerCfg.StateFile, "err", err)
	} else {
		log.Info("loaded SEER durable state",
			"stateFile", seerCfg.StateFile,
			"softEstopLatched", state.SoftEStopLatched(),
			"maxSeenCommands", seerCfg.MaxSeenCommands,
			"seenCmdTTL", seerCfg.SeenCommandTTL.String(),
		)
	}

	// 3. Build SEER 5-port TCP client (1 robot per adapter instance, all ports from env).
	client, err := seer.NewClient(seerCfg.Client)
	if err != nil {
		log.Error("seer client", "err", err)
		os.Exit(1)
	}
	adapter, err := seer.NewAdapter(seer.AdapterConfig{
		Ref:          ref,
		PollInterval: seerCfg.PollInterval,
		StaleAfter:   seerCfg.StaleAfter,
	}, client, bindings, state, log)
	if err != nil {
		log.Error("seer adapter", "err", err)
		os.Exit(1)
	}

	// 4. Connect MQTT bus with LWT for abrupt process drop.
	b, err := mqttbus.Connect(mqttbus.Config{
		URL:      cfg.MQTTURL,
		ClientID: "adapter-" + ref.ID,
		Username: cfg.MQTTUser,
		Password: cfg.MQTTPass,
		Will:     adaptersdk.WillFor(ref),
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

	log.Info("seer adapter running",
		"device", ref.ID,
		"host", seerCfg.Client.Host,
		"pollMs", seerCfg.PollInterval.Milliseconds(),
		"staleAfterMs", seerCfg.StaleAfter.Milliseconds(),
		"priorityConn", !seerCfg.Client.DisablePriorityConn,
		"preemptControl", seerCfg.Client.PreemptControl,
	)
	if err := runner.Run(ctx); err != nil {
		log.Error("runner", "err", err)
		os.Exit(1)
	}
}
