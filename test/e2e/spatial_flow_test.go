package e2e

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"smartfactory/internal/adapters/asrs"
	"smartfactory/internal/api"
	"smartfactory/internal/registry"
	"smartfactory/internal/safety"
	"smartfactory/internal/spatial"
	"smartfactory/pkg/adaptersdk"
	"smartfactory/pkg/bus/membus"
	"smartfactory/pkg/canonical"
	"smartfactory/simulators/shuttle"
	"smartfactory/test/testutil"
)

func TestSpatialAffineLocateAndSafeAreaEStop(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// 1. Start Spatial Engine HTTP API & publish multi-vendor warehouse map.
	spatialSrv := newHTTPServer(t, spatial.NewHandler(site, spatial.NewMemStore()))
	resp, err := http.Post(spatialSrv.URL+"/api/v1/maps/generate", "application/json", strings.NewReader(`{"publish":true,"safetyZoneName":"ZONE_A"}`))
	if err != nil || resp.StatusCode != 201 {
		t.Fatalf("generate map: status=%v err=%v", resp, err)
	}
	resp.Body.Close()

	// 2. Start Core API + Safety Supervisor + AS/RS Gantry + Shuttle on shared bus.
	hub := membus.NewHub()
	reg := registry.New()
	_ = reg.Watch(hub.Connect(nil))
	sup, _ := safety.New(safety.Config{Site: site, Zone: zone, Timeout: time.Second, StaleAfter: time.Minute}, hub.Connect(nil), nil)
	_ = sup.Start(ctx)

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
	}, "both devices online")

	// 3. Query Spatial Engine with GANTRY_001 local position -> Affine maps into SAFE_HANDOVER_A (ZONE_A).
	gDev := s.device("GANTRY_001")
	locBody, _ := json.Marshal(map[string]any{
		"subMapId":    "F1",
		"deviceClass": gDev.Ref.Class,
		"deviceId":    gDev.Ref.ID,
		"local":       map[string]float64{"x": gDev.Telemetry.XMM, "y": gDev.Telemetry.YMM, "z": gDev.Telemetry.ZMM},
	})
	locResp, err := http.Post(spatialSrv.URL+"/api/v1/maps/active/locate", "application/json", strings.NewReader(string(locBody)))
	if err != nil || locResp.StatusCode != 200 {
		t.Fatalf("locate failed: %v", err)
	}
	var loc struct {
		World     spatial.Point3D `json:"world"`
		SafeAreas []spatial.Zone  `json:"safeAreas"`
	}
	_ = json.NewDecoder(locResp.Body).Decode(&loc)
	locResp.Body.Close()

	if loc.World.X != -3000 || len(loc.SafeAreas) != 1 || loc.SafeAreas[0].SafetyZone != zone {
		t.Fatalf("unexpected affine locate result: %+v", loc)
	}

	// 4. Trigger E-Stop on the zone resolved by Spatial Engine and verify /api/v1/events records it.
	if code := s.post(t, "/api/v1/zones/"+loc.SafeAreas[0].SafetyZone+"/estop", `{"reason":"safearea breach"}`); code != 202 {
		t.Fatalf("estop code = %d", code)
	}
	testutil.Eventually(t, 2*time.Second, func() bool {
		var evs []registry.Event
		if s.get("/api/v1/events", &evs) != 200 {
			return false
		}
		for _, ev := range evs {
			if ev.Kind == "safety_result" && ev.Safety != nil && ev.Safety.Complete && ev.Safety.Stopped == 2 {
				return true
			}
		}
		return false
	}, "safety_result recorded in /api/v1/events")
}
