package spatial

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func req(h http.Handler, method, target, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, target, strings.NewReader(body))
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	return rec
}

func TestHTTPFlowAndLocationsAPI(t *testing.T) {
	api := NewAPI("SITE01", NewMemStore(), "http://localhost:8082")
	h := api.HTTPHandler()

	// 1. CORS preflight for dev Swagger UI.
	pre := httptest.NewRequest(http.MethodOptions, "/api/v1/warehouses/WH_01/locations", nil)
	pw := httptest.NewRecorder()
	h.ServeHTTP(pw, pre)
	if pw.Code != http.StatusNoContent || pw.Header().Get("Access-Control-Allow-Origin") != "http://localhost:8082" {
		t.Fatalf("CORS preflight code=%d origin=%q", pw.Code, pw.Header().Get("Access-Control-Allow-Origin"))
	}

	// 2. Tier 1: Create & Publish SiteMap placing WH_01 rotated 90 deg at (5000, 1000).
	siteBody := `{"name":"Site 1","warehouses":[{"warehouseId":"WH_01","name":"Kho 1","originWorld":{"x":5000,"y":1000,"z":0},"rotDeg":90}]}`
	rec := req(h, "POST", "/api/v1/sites/SITE01/maps", siteBody)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create site draft = %d body=%s", rec.Code, rec.Body)
	}
	var s1 SiteMap
	_ = json.Unmarshal(rec.Body.Bytes(), &s1)

	rec = req(h, "POST", "/api/v1/sites/SITE01/maps/"+s1.ID+"/publish", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "stopped") {
		t.Fatalf("publish site = %d body=%s", rec.Code, rec.Body)
	}

	// 3. Tier 2+3: Generate & Publish WarehouseMap (no site needed in path).
	rec = req(h, "POST", "/api/v1/warehouses/WH_01/maps/generate", `{"asrsBays":3,"shuttleCols":4,"shuttleRows":3,"floors":2,"publish":true}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("generate warehouse = %d body=%s", rec.Code, rec.Body)
	}
	var wh WarehouseMap
	_ = json.Unmarshal(rec.Body.Bytes(), &wh)
	if wh.Status != StatusPublished || wh.WarehouseID != "WH_01" {
		t.Fatalf("generated wh = %+v", wh)
	}

	// 4. Read shared locations of WH_01 (filtered by floorId=F1).
	rec = req(h, "GET", "/api/v1/warehouses/WH_01/locations?floorId=F1&onlyEnabled=true", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("locations = %d body=%s", rec.Code, rec.Body)
	}
	var locsResp struct {
		WarehouseID string     `json:"warehouseId"`
		Version     int        `json:"version"`
		Locations   []Location `json:"locations"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &locsResp)
	if locsResp.WarehouseID != "WH_01" || locsResp.Version != 1 || len(locsResp.Locations) == 0 {
		t.Fatalf("locations resp = %+v", locsResp)
	}
	for _, l := range locsResp.Locations {
		if l.FloorID != "F1" || !l.Enabled {
			t.Fatalf("filter leaked location %+v", l)
		}
	}

	// 5. Locate AS/RS GANTRY_001 local (0, 2000, 500) -> Warehouse (1500, 2000, 500) -> SiteWorld (3000, 2500, 500).
	rec = req(h, "POST", "/api/v1/warehouses/WH_01/locate", `{"deviceClass":"asrs","deviceId":"GANTRY_001","floorId":"F1","local":{"x":0,"y":2000,"z":500}}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("locate = %d body=%s", rec.Code, rec.Body)
	}
	var locResp struct {
		Warehouse Point3D `json:"warehouse"`
		SiteWorld Point3D `json:"siteWorld"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &locResp)
	if !almostEq(locResp.Warehouse.X, 1500) || !almostEq(locResp.Warehouse.Y, 2000) ||
		!almostEq(locResp.SiteWorld.X, 3000) || !almostEq(locResp.SiteWorld.Y, 2500) {
		t.Fatalf("locate coords = %+v", locResp)
	}

	// 6. Calibrate endpoint requires >= 4 points.
	rec = req(h, "POST", "/api/v1/spatial/calibrate", `{"controlPoints":[{"local":{"x":0,"y":0},"world":{"x":0,"y":0}},{"local":{"x":1,"y":0},"world":{"x":1,"y":0}},{"local":{"x":0,"y":1},"world":{"x":0,"y":1}}]}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("3-point calibrate = %d, want 400", rec.Code)
	}
	rec = req(h, "POST", "/api/v1/spatial/calibrate", `{"controlPoints":[{"local":{"x":0,"y":0},"world":{"x":1500,"y":0}},{"local":{"x":0,"y":3000},"world":{"x":1500,"y":3000}},{"local":{"x":2000,"y":0},"world":{"x":3500,"y":0}},{"local":{"x":2000,"y":3000},"world":{"x":3500,"y":3000}}]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("4-point calibrate = %d body=%s", rec.Code, rec.Body)
	}
	var calResp struct {
		Matrix          Matrix2D `json:"matrix"`
		WithinThreshold bool     `json:"withinThreshold"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &calResp)
	if !calResp.WithinThreshold || !almostEq(calResp.Matrix.TX, 1500) {
		t.Fatalf("calibrate resp = %+v", calResp)
	}

	// 7. Editing PUBLISHED warehouse returns 409 Conflict.
	rawWH, _ := json.Marshal(wh)
	if rec := req(h, "PUT", "/api/v1/warehouses/WH_01/maps/"+wh.ID, string(rawWH)); rec.Code != http.StatusConflict {
		t.Fatalf("edit published wh = %d, want 409", rec.Code)
	}
}
