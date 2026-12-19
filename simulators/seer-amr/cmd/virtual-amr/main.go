package main

import (
	"context"
	"log"
	"os"
	"os/signal"
	"syscall"

	"virtual_amr/internal/admin"
	"virtual_amr/internal/config"
	"virtual_amr/internal/handler"
	"virtual_amr/internal/mapstore"
	"virtual_amr/internal/protocol"
	"virtual_amr/internal/sim"
)

func main() {
	log.SetFlags(log.LstdFlags | log.Lmicroseconds)
	cfg := config.Load()

	// 1. Load Map Store & Initial Map
	store := mapstore.NewStore(cfg.MapsDir)
	md, err := store.LoadOrSwitch(cfg.InitialMap)
	if err != nil {
		log.Fatalf("Failed to load initial map %q from %q: %v", cfg.InitialMap, cfg.MapsDir, err)
	}
	log.Printf("[MAP] Loaded %q (stations=%d, curves=%d, wall_points=%d, md5=%s)",
		md.Name, len(md.Stations), len(md.Curves), len(md.NormalPos), md.MD5)

	// 2. Initialize 50Hz Simulation Engine
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	engine := sim.NewEngine(cfg, store)
	engine.Start(ctx)

	snap := engine.Snapshot()
	log.Printf("[SIM] Robot %s (%s) ready at station=%q pose=(%.3f, %.3f, %.2f rad) battery=%.0f%%",
		snap.RobotID, snap.RobotModel, snap.CurrentStation, snap.X, snap.Y, snap.Angle, snap.BatteryLevel*100)

	// 3. Start Multi-Port SEER Binary TCP Servers (19204, 19205, 19206, 19207, 19210)
	dispatcher := handler.NewDispatcher(engine)
	tcpMgr := protocol.NewServerManager(cfg.BindAddr, []protocol.PortSpec{
		{Role: protocol.PortStatus, Port: cfg.StatusPort},
		{Role: protocol.PortControl, Port: cfg.ControlPort},
		{Role: protocol.PortNavigation, Port: cfg.NavigationPort},
		{Role: protocol.PortConfig, Port: cfg.ConfigPort},
		{Role: protocol.PortOther, Port: cfg.OtherPort},
	}, dispatcher.Handle)

	if err := tcpMgr.Start(ctx); err != nil {
		log.Fatalf("Failed to start SEER TCP servers: %v", err)
	}
	defer tcpMgr.Stop()

	// 4. Start Admin REST API & Embedded Web 2D Visualizer
	adminSrv := admin.NewServer(cfg.AdminPort, engine, tcpMgr)
	if err := adminSrv.Start(ctx); err != nil {
		log.Fatalf("Failed to start Admin server: %v", err)
	}

	log.Printf("[READY] Virtual AMR is running. Press Ctrl+C to stop.")
	<-ctx.Done()
	log.Printf("[SHUTDOWN] Stopping Virtual AMR...")
}
