package e2e

import (
	"context"
	"encoding/json"
	"math"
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

	const whID = "WH_MAIN_01"

	// 1. Start Spatial Engine HTTP API, publish Tier-1 SiteMap & Tier-2/3 WarehouseMap.
	spatialSrv := newHTTPServer(t, spatial.NewHandler(site, spatial.NewMemStore()))

	siteDraftBody := `{"name":"Nha May Test","warehouses":[{"warehouseId":"` + whID + `","name":"Kho Chinh","originWorld":{"x":5000,"y":1000,"z":0},"rotDeg":90}]}`
	resp, err := http.Post(spatialSrv.URL+"/api/v1/sites/"+site+"/maps", "application/json", strings.NewReader(siteDraftBody))
	if err != nil || resp.StatusCode != http.StatusCreated {
		t.Fatalf("create site draft: status=%v err=%v", resp, err)
	}
	var siteMap spatial.SiteMap
	_ = json.NewDecoder(resp.Body).Decode(&siteMap)
	resp.Body.Close()

	pubSiteResp, err := http.Post(spatialSrv.URL+"/api/v1/sites/"+site+"/maps/"+siteMap.ID+"/publish", "application/json", nil)
	if err != nil || pubSiteResp.StatusCode != http.StatusOK {
		t.Fatalf("publish site map: status=%v err=%v", pubSiteResp, err)
	}
	pubSiteResp.Body.Close()

	whResp, err := http.Post(spatialSrv.URL+"/api/v1/warehouses/"+whID+"/maps/generate", "application/json", strings.NewReader(`{"publish":true}`))
	if err != nil || whResp.StatusCode != http.StatusCreated {
		t.Fatalf("generate warehouse map: status=%v err=%v", whResp, err)
	}
	whResp.Body.Close()

	// Verify shared Tier-2 locations endpoint returns PORT-HANDOVER-01 on F1.
	locsResp, err := http.Get(spatialSrv.URL + "/api/v1/warehouses/" + whID + "/locations?floorId=F1&onlyEnabled=true")
	if err != nil || locsResp.StatusCode != http.StatusOK {
		t.Fatalf("list locations: status=%v err=%v", locsResp, err)
	}
	var locsPayload struct {
		WarehouseID string             `json:"warehouseId"`
		Locations   []spatial.Location `json:"locations"`
	}
	_ = json.NewDecoder(locsResp.Body).Decode(&locsPayload)
	locsResp.Body.Close()
	if locsPayload.WarehouseID != whID || len(locsPayload.Locations) == 0 {
		t.Fatalf("unexpected locations payload: %+v", locsPayload)
	}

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

	// 3. Query Spatial Engine with GANTRY_001 local (0, 0, 0) -> Warehouse (1500, 0, 0) -> SiteWorld (5000, 2500, 0) inside SAFE_HANDOVER_01.
	gDev := s.device("GANTRY_001")
	locBody, _ := json.Marshal(map[string]any{
		"floorId":     "F1",
		"deviceClass": gDev.Ref.Class,
		"deviceId":    gDev.Ref.ID,
		"local":       map[string]float64{"x": gDev.Telemetry.XMM, "y": gDev.Telemetry.YMM, "z": gDev.Telemetry.ZMM},
	})
	locResp, err := http.Post(spatialSrv.URL+"/api/v1/warehouses/"+whID+"/locate", "application/json", strings.NewReader(string(locBody)))
	if err != nil || locResp.StatusCode != http.StatusOK {
		t.Fatalf("locate failed: status=%v err=%v", locResp, err)
	}
	var loc struct {
		Warehouse spatial.Point3D         `json:"warehouse"`
		SiteWorld spatial.Point3D         `json:"siteWorld"`
		Zones     []spatial.WarehouseZone `json:"zones"`
	}
	_ = json.NewDecoder(locResp.Body).Decode(&loc)
	locResp.Body.Close()

	if math.Abs(loc.Warehouse.X-1500) > 1e-6 || math.Abs(loc.SiteWorld.X-5000) > 1e-6 || math.Abs(loc.SiteWorld.Y-2500) > 1e-6 {
		t.Fatalf("unexpected affine locate coords: %+v", loc)
	}
	if len(loc.Zones) != 1 || loc.Zones[0].Kind != spatial.ZoneSafeArea {
		t.Fatalf("expected SAFE_AREA hit, got %+v", loc.Zones)
	}

	// 4. Trigger E-Stop on the active safety zone and verify /api/v1/events records it.
	if code := s.post(t, "/api/v1/zones/"+zone+"/estop", `{"reason":"safearea breach"}`); code != http.StatusAccepted {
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
