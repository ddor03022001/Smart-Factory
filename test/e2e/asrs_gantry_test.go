package e2e

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"smartfactory/internal/api"
	"smartfactory/internal/adapters/asrs"
	"smartfactory/internal/registry"
	"smartfactory/internal/safety"
	"smartfactory/pkg/adaptersdk"
	"smartfactory/pkg/bus/membus"
	"smartfactory/pkg/canonical"
	"smartfactory/simulators/shuttle"
	"smartfactory/test/testutil"
)

// simGantryPLC is a minimal in-memory DB999 PLC for multi-vendor E2E tests.
type simGantryPLC struct {
	mu          sync.Mutex
	snap        asrs.Snapshot
	cancelCount int
}

func newSimGantryPLC() *simGantryPLC {
	return &simGantryPLC{
		snap: asrs.Snapshot{
			AutoMode: true, AutoRunning: true, GantryReady: true,
			NumberRow: 10, NumberLevel: 5,
		},
	}
}

func (p *simGantryPLC) Connect(context.Context) error { return nil }
func (p *simGantryPLC) IsConnected() bool             { return true }
func (p *simGantryPLC) Close() error                  { return nil }

func (p *simGantryPLC) ReadSnapshot() (asrs.Snapshot, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.snap.Clock1Hz = !p.snap.Clock1Hz
	return p.snap, nil
}

func (p *simGantryPLC) WriteGroupI(mutate func(g *asrs.GroupI)) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	prev := p.snap.GroupI
	mutate(&p.snap.GroupI)
	if !prev.StorageInRequest && p.snap.GroupI.StorageInRequest {
		p.snap.StorageInAck = true
		p.snap.StorageInActive = true
		p.snap.PositionGantryMM = int32(p.snap.GroupI.StorageInRow) * 1000
		p.snap.PositionLifterMM = int32(p.snap.GroupI.StorageInLevel) * 500
		p.snap.CraneProductPresent = true
	}
	if !prev.CancelRequest && p.snap.GroupI.CancelRequest {
		p.cancelCount++
		p.snap.CancelAck = true
		p.snap.StorageInActive = false
		p.snap.StorageOutActive = false
	}
	return nil
}

func TestMultiVendorASRSAndShuttleTogether(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	hub := membus.NewHub()
	reg := registry.New()
	if err := reg.Watch(hub.Connect(nil)); err != nil {
		t.Fatal(err)
	}
	sup, err := safety.New(safety.Config{Site: site, Zone: zone, Timeout: time.Second, StaleAfter: time.Minute}, hub.Connect(nil), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := sup.Start(ctx); err != nil {
		t.Fatal(err)
	}

	// Start 1 virtual shuttle + 1 AS/RS Gantry PLC adapter in the same zone.
	shRef := canonical.DeviceRef{Site: site, Zone: zone, Class: shuttle.ShuttleClass, ID: "SHUTTLE_001"}
	sh, _ := shuttle.NewVirtualShuttle(shRef, 0, 0, 1000, 5*time.Millisecond)
	shRunner, _ := adaptersdk.NewRunner(sh, hub.Connect(adaptersdk.WillFor(shRef)), 20*time.Millisecond, nil)
	go func() { _ = shRunner.Run(ctx) }()

	plc := newSimGantryPLC()
	gRef := canonical.DeviceRef{Site: site, Zone: zone, Class: "asrs", ID: "GANTRY_001"}
	gAdapter, _ := asrs.NewAdapter(asrs.Config{Ref: gRef, PollInterval: 10 * time.Millisecond}, plc, nil)
	gRunner, _ := adaptersdk.NewRunner(gAdapter, hub.Connect(adaptersdk.WillFor(gRef)), 20*time.Millisecond, nil)
	go func() { _ = gRunner.Run(ctx) }()

	s := &stack{hub: hub}
	s.srv = newHTTPServer(t, api.New(site, reg, hub.Connect(nil)))

	testutil.Eventually(t, 2*time.Second, func() bool {
		var list []registry.Device
		return s.get("/api/v1/devices", &list) == 200 && len(list) == 2 && allOnline(list)
	}, "both SHUTTLE_001 and GANTRY_001 online")

	// Drive both device classes through the exact same REST API.
	if code := s.post(t, "/api/v1/devices/SHUTTLE_001/commands", `{"type":"MOVE","params":{"x":50000,"y":0}}`); code != 202 {
		t.Fatalf("shuttle move code %d", code)
	}
	if code := s.post(t, "/api/v1/devices/GANTRY_001/commands", `{"type":"INBOUND","params":{"row":4,"rack":1,"level":2}}`); code != 202 {
		t.Fatalf("gantry inbound code %d", code)
	}

	testutil.Eventually(t, 2*time.Second, func() bool {
		g := s.device("GANTRY_001")
		shD := s.device("SHUTTLE_001")
		return g.Telemetry != nil && g.Telemetry.YMM == 4000 && g.Telemetry.ZMM == 1000 && g.Telemetry.Lifted && !g.Telemetry.Stopped &&
			shD.Telemetry != nil && !shD.Telemetry.Stopped
	}, "both shuttle and gantry moving/active")

	// One zone E-Stop stops both vendors within 100 ms.
	results := testutil.Collect(t, hub.Connect(nil), canonical.ZoneTopic(site, zone, canonical.ZoneResult))
	if code := s.post(t, "/api/v1/zones/"+zone+"/estop", `{"reason":"cross-vendor estop"}`); code != 202 {
		t.Fatalf("estop code %d", code)
	}
	testutil.Eventually(t, 2*time.Second, func() bool { return len(results.All()) == 1 }, "safety result")
	var res canonical.SafetyResult
	_ = json.Unmarshal(results.All()[0].Payload, &res)
	if !res.Complete || res.Total != 2 || res.Stopped != 2 {
		t.Fatalf("safety result = %+v", res)
	}
	if res.ElapsedMS > 100 {
		t.Fatalf("E-Stop took %d ms > 100 ms", res.ElapsedMS)
	}

	plc.mu.Lock()
	cancels := plc.cancelCount
	plc.mu.Unlock()
	if cancels != 1 {
		t.Fatalf("PLC cancelCount = %d, want 1", cancels)
	}
}
