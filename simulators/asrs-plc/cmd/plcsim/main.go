package main

import (
	"context"
	"flag"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"plc-simulator/internal/app"
	"plc-simulator/internal/web"
)

func main() {
	configDir := flag.String("config", "./config", "Path to simulator config directory")
	s7Addr := flag.String("s7-addr", "", "Override S7 server listen address (e.g. :102 or :1102)")
	webAddr := flag.String("web-addr", "", "Override Web dashboard listen address (e.g. :8080)")
	timeScale := flag.Float64("time-scale", 0, "Override simulation time_scale (>0)")
	flag.Parse()

	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	absCfg, err := filepath.Abs(*configDir)
	if err != nil {
		logger.Error("resolve config dir failed", "error", err)
		os.Exit(1)
	}

	rt, err := app.NewRuntime(absCfg, *s7Addr, logger)
	if err != nil {
		logger.Error("initialize plc-simulator failed", "error", err)
		os.Exit(1)
	}
	if *timeScale > 0 {
		rt.SetTimeScale(*timeScale)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	boundS7, err := rt.Start(ctx)
	if err != nil {
		logger.Error("start S7 server failed", "error", err)
		os.Exit(1)
	}

	listenWeb := rt.Bundle.Simulator.Web.ListenAddr
	if *webAddr != "" {
		listenWeb = *webAddr
	}
	webSrv := web.NewServer(rt, listenWeb, logger)
	boundWeb, err := webSrv.Start(ctx)
	if err != nil {
		logger.Error("start Web UI failed", "error", err)
		os.Exit(1)
	}

	logger.Info("PLC Simulator ready",
		"s7_listen", boundS7,
		"db_number", rt.Bundle.Simulator.S7.DBNumber,
		"web_ui", "http://localhost"+portSuffix(boundWeb),
	)

	<-ctx.Done()
	logger.Info("shutting down PLC Simulator...")

	shutCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = webSrv.Close(shutCtx)
	_ = rt.Close()
}

func portSuffix(addr string) string {
	for i := len(addr) - 1; i >= 0; i-- {
		if addr[i] == ':' {
			return addr[i:]
		}
	}
	return ""
}
