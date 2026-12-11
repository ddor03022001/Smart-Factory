// Package e2e wires the whole edge stack (adapters, registry, API, safety
// supervisor) on an in-memory broker and drives it through the REST API.
package e2e

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"smartfactory/internal/api"
	"smartfactory/internal/registry"
	"smartfactory/internal/safety"
	"smartfactory/pkg/adaptersdk"
	"smartfactory/pkg/bus/membus"
	"smartfactory/pkg/canonical"
	"smartfactory/simulators/shuttle"
	"smartfactory/test/testutil"
)

const site, zone = "SITE01", "ZONE_A"

type stack struct {
	srv   *httptest.Server
	hub   *membus.Hub
	ids   []string
	drops map[string]*membus.Client
}

func newStack(t *testing.T, shuttles int) *stack {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	hub := membus.NewHub()
	s := &stack{hub: hub, drops: map[string]*membus.Client{}}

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
	s.srv = newHTTPServer(t, api.New(site, reg, hub.Connect(nil)))

	for i := 0; i < shuttles; i++ {
		id := "SHUTTLE_00" + string(rune('1'+i))
		ref := canonical.DeviceRef{Site: site, Zone: zone, Class: shuttle.ShuttleClass, ID: id}
		sh, _ := shuttle.NewVirtualShuttle(ref, 0, 0, 1000, 5*time.Millisecond)
		conn := hub.Connect(adaptersdk.WillFor(ref))
		r, err := adaptersdk.NewRunner(sh, conn, 20*time.Millisecond, nil)
		if err != nil {
			t.Fatal(err)
		}
		go func() { _ = r.Run(ctx) }()
		s.ids = append(s.ids, id)
		s.drops[id] = conn
	}
	testutil.Eventually(t, 2*time.Second, func() bool {
		var list []registry.Device
		return s.get("/api/v1/devices", &list) == 200 && len(list) == shuttles && allOnline(list)
	}, "all shuttles online in registry")
	return s
}

func newHTTPServer(t *testing.T, h http.Handler) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return srv
}

func allOnline(l []registry.Device) bool {
	for _, d := range l {
		if !d.Online || d.Telemetry == nil {
			return false
		}
	}
	return true
}

func (s *stack) get(path string, out any) int {
	resp, err := http.Get(s.srv.URL + path)
	if err != nil {
		return 0
	}
	defer resp.Body.Close()
	_ = json.NewDecoder(resp.Body).Decode(out)
	return resp.StatusCode
}

func (s *stack) post(t *testing.T, path, body string) int {
	t.Helper()
	resp, err := http.Post(s.srv.URL+path, "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp.StatusCode
}

func (s *stack) device(id string) registry.Device {
	var d registry.Device
	s.get("/api/v1/devices/"+id, &d)
	return d
}

func TestManualMoveThroughAPI(t *testing.T) {
	s := newStack(t, 2)
	if code := s.post(t, "/api/v1/devices/SHUTTLE_001/commands", `{"type":"MOVE","params":{"x":300,"y":400}}`); code != 202 {
		t.Fatalf("code %d", code)
	}
	testutil.Eventually(t, 2*time.Second, func() bool {
		d := s.device("SHUTTLE_001")
		return d.Telemetry != nil && d.Telemetry.XMM == 300 && d.Telemetry.YMM == 400 && d.Telemetry.Stopped
	}, "SHUTTLE_001 reaches (300,400)")
	if d := s.device("SHUTTLE_002"); d.Telemetry.XMM != 0 {
		t.Fatalf("other shuttle moved: %+v", d.Telemetry)
	}
}

func TestZoneEStopStopsAllMovingShuttlesAndLatches(t *testing.T) {
	s := newStack(t, 3)
	results := testutil.Collect(t, s.hub.Connect(nil), canonical.ZoneTopic(site, zone, canonical.ZoneResult))
	for _, id := range s.ids {
		s.post(t, "/api/v1/devices/"+id+"/commands", `{"type":"MOVE","params":{"x":1000000,"y":0}}`)
	}
	testutil.Eventually(t, 2*time.Second, func() bool {
		for _, id := range s.ids {
			if d := s.device(id); d.Telemetry == nil || d.Telemetry.Stopped {
				return false
			}
		}
		return true
	}, "all shuttles moving")

	if code := s.post(t, "/api/v1/zones/"+zone+"/estop", `{"reason":"safedoor opened"}`); code != 202 {
		t.Fatalf("estop code %d", code)
	}
	testutil.Eventually(t, 2*time.Second, func() bool { return len(results.All()) == 1 }, "safety result")
	var res canonical.SafetyResult
	_ = json.Unmarshal(results.All()[0].Payload, &res)
	if !res.Complete || res.Total != 3 || res.Stopped != 3 {
		t.Fatalf("result = %+v", res)
	}
	if res.ElapsedMS > 100 {
		t.Fatalf("E-Stop took %d ms, budget is 100 ms", res.ElapsedMS)
	}

	// Latched: a new MOVE is rejected until RESUME.
	acks := testutil.Collect(t, s.hub.Connect(nil), canonical.DeviceFilter(site, zone, canonical.KindAck))
	s.post(t, "/api/v1/devices/SHUTTLE_001/commands", `{"type":"MOVE","params":{"x":0,"y":0}}`)
	testutil.Eventually(t, time.Second, func() bool { return len(acks.All()) == 1 }, "reject ack")
	var a canonical.Ack
	_ = json.Unmarshal(acks.All()[0].Payload, &a)
	if a.Accepted {
		t.Fatal("MOVE accepted while latched in E-Stop")
	}
	s.post(t, "/api/v1/devices/SHUTTLE_001/commands", `{"type":"RESUME"}`)
	s.post(t, "/api/v1/devices/SHUTTLE_001/commands", `{"type":"MOVE","params":{"x":0,"y":0}}`)
	testutil.Eventually(t, time.Second, func() bool {
		for _, m := range acks.All() {
			var x canonical.Ack
			_ = json.Unmarshal(m.Payload, &x)
			if x.Accepted && x.CommandID != "" {
				return true
			}
		}
		return false
	}, "MOVE accepted after RESUME")
}

func TestAbruptAdapterLossShowsOfflineInRegistry(t *testing.T) {
	s := newStack(t, 1)
	s.drops["SHUTTLE_001"].Drop()
	testutil.Eventually(t, time.Second, func() bool { return !s.device("SHUTTLE_001").Online }, "device offline via LWT")
}
