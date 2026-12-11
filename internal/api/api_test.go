package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"smartfactory/internal/registry"
	"smartfactory/pkg/bus/membus"
	"smartfactory/pkg/canonical"
	"smartfactory/test/testutil"
)

type fixture struct {
	h    http.Handler
	cmds *testutil.Collector
	trig *testutil.Collector
}

func setup(t *testing.T) fixture {
	t.Helper()
	hub := membus.NewHub()
	reg := registry.New()
	if err := reg.Watch(hub.Connect(nil)); err != nil {
		t.Fatal(err)
	}
	ref := canonical.DeviceRef{Site: "S", Zone: "Z", Class: "shuttle", ID: "SH1"}
	st, _ := json.Marshal(canonical.Status{DeviceID: "SH1", Presence: canonical.PresenceOnline})
	_ = hub.Connect(nil).Publish(ref.Topic(canonical.KindStatus), st, true)

	obs := hub.Connect(nil)
	return fixture{
		h:    New("S", reg, hub.Connect(nil)),
		cmds: testutil.Collect(t, obs, ref.Topic(canonical.KindCmd)),
		trig: testutil.Collect(t, obs, canonical.ZoneTopic("S", "Z", canonical.ZoneTrigger)),
	}
}

func do(h http.Handler, method, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestHealthzAndDeviceEndpoints(t *testing.T) {
	f := setup(t)
	if rec := do(f.h, "GET", "/healthz", ""); rec.Code != 200 {
		t.Fatalf("healthz = %d", rec.Code)
	}
	rec := do(f.h, "GET", "/api/v1/devices", "")
	var list []registry.Device
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil || len(list) != 1 || !list[0].Online {
		t.Fatalf("list = %s err=%v", rec.Body, err)
	}
	if rec := do(f.h, "GET", "/api/v1/devices/SH1", ""); rec.Code != 200 {
		t.Fatalf("get = %d", rec.Code)
	}
	if rec := do(f.h, "GET", "/api/v1/devices/NOPE", ""); rec.Code != 404 {
		t.Fatalf("get unknown = %d", rec.Code)
	}
	if rec := do(f.h, "GET", "/api/v1/events", ""); rec.Code != 200 {
		t.Fatalf("events = %d", rec.Code)
	}
}

func TestSendCommand(t *testing.T) {
	f := setup(t)
	rec := do(f.h, "POST", "/api/v1/devices/SH1/commands", `{"type":"MOVE","params":{"x":100,"y":200}}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("code = %d body=%s", rec.Code, rec.Body)
	}
	var resp map[string]string
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	msgs := f.cmds.All()
	if len(msgs) != 1 {
		t.Fatalf("published %d commands", len(msgs))
	}
	var cmd canonical.Command
	_ = json.Unmarshal(msgs[0].Payload, &cmd)
	if cmd.CommandID != resp["commandId"] || cmd.DeviceID != "SH1" || cmd.Type != canonical.CmdMove {
		t.Fatalf("published %+v, response %v", cmd, resp)
	}
}

func TestSendCommandErrors(t *testing.T) {
	f := setup(t)
	cases := []struct {
		name, path, body string
		want             int
	}{
		{"unknown device", "/api/v1/devices/NOPE/commands", `{"type":"STOP"}`, 404},
		{"bad json", "/api/v1/devices/SH1/commands", `{`, 400},
		{"unknown field", "/api/v1/devices/SH1/commands", `{"type":"STOP","bogus":1}`, 400},
		{"missing params", "/api/v1/devices/SH1/commands", `{"type":"MOVE"}`, 400},
		{"bad type", "/api/v1/devices/SH1/commands", `{"type":"FLY"}`, 400},
	}
	for _, tc := range cases {
		if rec := do(f.h, "POST", tc.path, tc.body); rec.Code != tc.want {
			t.Errorf("%s: code = %d, want %d", tc.name, rec.Code, tc.want)
		}
	}
	if n := len(f.cmds.All()); n != 0 {
		t.Fatalf("%d commands leaked to the bus", n)
	}
}

func TestZoneEStopPublishesTrigger(t *testing.T) {
	f := setup(t)
	if rec := do(f.h, "POST", "/api/v1/zones/Z/estop", `{"reason":"door open"}`); rec.Code != http.StatusAccepted {
		t.Fatalf("code = %d", rec.Code)
	}
	if rec := do(f.h, "POST", "/api/v1/zones/Z/estop", ``); rec.Code != http.StatusAccepted {
		t.Fatalf("empty body code = %d", rec.Code)
	}
	msgs := f.trig.All()
	if len(msgs) != 2 {
		t.Fatalf("triggers = %d", len(msgs))
	}
	var t1, t2 canonical.SafetyTrigger
	_ = json.Unmarshal(msgs[0].Payload, &t1)
	_ = json.Unmarshal(msgs[1].Payload, &t2)
	if t1.Reason != "door open" || t2.Reason != "manual" || t1.Source != "api" {
		t.Fatalf("triggers %+v %+v", t1, t2)
	}
}
