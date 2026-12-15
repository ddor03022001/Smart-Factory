package spatial

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func req(h http.Handler, method, path, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestSpatialHTTPFlow(t *testing.T) {
	h := NewHandler("SITE01", NewMemStore())

	if rec := req(h, "GET", "/healthz", ""); rec.Code != 200 {
		t.Fatalf("healthz = %d", rec.Code)
	}
	if rec := req(h, "GET", "/api/v1/maps/active", ""); rec.Code != 404 {
		t.Fatalf("active before seed = %d, want 404", rec.Code)
	}

	// Generate & publish v1.
	rec := req(h, "POST", "/api/v1/maps/generate", `{"asrsBays":4,"shuttleCols":4,"shuttleRows":3,"publish":true}`)
	if rec.Code != 201 {
		t.Fatalf("generate = %d body=%s", rec.Code, rec.Body)
	}
	var m1 FactoryMap
	_ = json.Unmarshal(rec.Body.Bytes(), &m1)
	if m1.Status != StatusPublished || m1.Version != 1 {
		t.Fatalf("m1 = %+v", m1)
	}

	// Transform AS/RS local -> world.
	rec = req(h, "POST", "/api/v1/maps/active/transform", `{"deviceClass":"asrs","local":{"x":0,"y":2000,"z":500}}`)
	if rec.Code != 200 {
		t.Fatalf("transform = %d body=%s", rec.Code, rec.Body)
	}
	var tr struct {
		World Point3D `json:"world"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &tr)
	if tr.World.X != -3000 || tr.World.Y != 2000 || tr.World.Z != 500 {
		t.Fatalf("world = %+v", tr.World)
	}

	// Locate device inside SAFE_HANDOVER_A.
	rec = req(h, "POST", "/api/v1/maps/active/locate", `{"subMapId":"F1","deviceClass":"asrs","local":{"x":0,"y":0,"z":0}}`)
	if rec.Code != 200 {
		t.Fatalf("locate = %d body=%s", rec.Code, rec.Body)
	}
	var loc struct {
		SafeAreas   []Zone `json:"safeAreas"`
		NearestNode Node   `json:"nearestNode"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &loc)
	if len(loc.SafeAreas) != 1 || loc.SafeAreas[0].SafetyZone != "ZONE_A" || loc.NearestNode.ID != "ASRS_RAIL_1" {
		t.Fatalf("locate = %+v", loc)
	}

	// Updating published map returns 409 Conflict.
	rawM1, _ := json.Marshal(m1)
	if rec := req(h, "PUT", "/api/v1/maps/"+m1.ID, string(rawM1)); rec.Code != 409 {
		t.Fatalf("update published = %d, want 409", rec.Code)
	}

	// Generate v2 published, then rollback to v1.
	rec = req(h, "POST", "/api/v1/maps/generate", `{"publish":true}`)
	if rec.Code != 201 {
		t.Fatalf("generate v2 = %d", rec.Code)
	}
	if rec := req(h, "POST", "/api/v1/maps/"+m1.ID+"/rollback", ""); rec.Code != 200 {
		t.Fatalf("rollback = %d body=%s", rec.Code, rec.Body)
	}
	rec = req(h, "GET", "/api/v1/maps/active", "")
	var active FactoryMap
	_ = json.Unmarshal(rec.Body.Bytes(), &active)
	if active.ID != m1.ID {
		t.Fatalf("active after rollback = %s, want %s", active.ID, m1.ID)
	}
}
