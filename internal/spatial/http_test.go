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

	// 0. Healthz and initial 404s before any map is published.
	if rec := req(h, "GET", "/healthz", ""); rec.Code != http.StatusOK {
		t.Fatalf("healthz = %d", rec.Code)
	}
	if rec := req(h, "GET", "/api/v1/sites/SITE01/maps/active", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("active site before seed = %d, want 404", rec.Code)
	}
	if rec := req(h, "GET", "/api/v1/warehouses/WH_01/map/active", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("active warehouse before seed = %d, want 404", rec.Code)
	}

	// 1. CORS preflight for dev Swagger UI.
	pre := httptest.NewRequest(http.MethodOptions, "/api/v1/warehouses/WH_01/locations", nil)
	pw := httptest.NewRecorder()
	h.ServeHTTP(pw, pre)
	if pw.Code != http.StatusNoContent || pw.Header().Get("Access-Control-Allow-Origin") != "http://localhost:8082" {
		t.Fatalf("CORS preflight code=%d origin=%q", pw.Code, pw.Header().Get("Access-Control-Allow-Origin"))
	}

	// 2. Tier 1: Create -> Get -> Update Draft -> List -> Publish -> Get Active -> Cross-site 404.
	siteBody := `{"name":"Site 1","warehouses":[{"warehouseId":"WH_01","name":"Kho 1","originWorld":{"x":5000,"y":1000,"z":0},"rotDeg":90}]}`
	rec := req(h, "POST", "/api/v1/sites/SITE01/maps", siteBody)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create site draft = %d body=%s", rec.Code, rec.Body)
	}
	var s1 SiteMap
	_ = json.Unmarshal(rec.Body.Bytes(), &s1)

	if rec := req(h, "GET", "/api/v1/sites/SITE01/maps/"+s1.ID, ""); rec.Code != http.StatusOK {
		t.Fatalf("get site by id = %d", rec.Code)
	}
	if rec := req(h, "GET", "/api/v1/sites/OTHER/maps/"+s1.ID, ""); rec.Code != http.StatusNotFound {
		t.Fatalf("cross-site get = %d, want 404", rec.Code)
	}
	s1.Name = "Site 1 Updated"
	rawS1, _ := json.Marshal(s1)
	if rec := req(h, "PUT", "/api/v1/sites/SITE01/maps/"+s1.ID, string(rawS1)); rec.Code != http.StatusOK {
		t.Fatalf("update site draft = %d body=%s", rec.Code, rec.Body)
	}

	rec = req(h, "POST", "/api/v1/sites/SITE01/maps/"+s1.ID+"/publish", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "stopped") {
		t.Fatalf("publish site = %d body=%s", rec.Code, rec.Body)
	}
	if rec := req(h, "GET", "/api/v1/sites/SITE01/maps/active", ""); rec.Code != http.StatusOK {
		t.Fatalf("get active site = %d", rec.Code)
	}
	if rec := req(h, "GET", "/api/v1/sites/SITE01/maps", ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), s1.ID) {
		t.Fatalf("list sites = %d body=%s", rec.Code, rec.Body)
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
	if rec := req(h, "GET", "/api/v1/warehouses/WH_01/map/active", ""); rec.Code != http.StatusOK {
		t.Fatalf("get active warehouse = %d", rec.Code)
	}
	if rec := req(h, "GET", "/api/v1/warehouses/WH_01/maps/"+wh.ID, ""); rec.Code != http.StatusOK {
		t.Fatalf("get warehouse by id = %d", rec.Code)
	}
	if rec := req(h, "GET", "/api/v1/warehouses/OTHER_WH/maps/"+wh.ID, ""); rec.Code != http.StatusNotFound {
		t.Fatalf("cross-warehouse get = %d, want 404", rec.Code)
	}

	// Create draft v2 -> Update Draft -> Publish v2 via REST -> List versions.
	rawWH, _ := json.Marshal(wh)
	rec = req(h, "POST", "/api/v1/warehouses/WH_01/maps", string(rawWH))
	if rec.Code != http.StatusCreated {
		t.Fatalf("create warehouse draft v2 = %d body=%s", rec.Code, rec.Body)
	}
	var wh2 WarehouseMap
	_ = json.Unmarshal(rec.Body.Bytes(), &wh2)
	wh2.Name = "WH_01 v2 Edited"
	rawWH2, _ := json.Marshal(wh2)
	if rec := req(h, "PUT", "/api/v1/warehouses/WH_01/maps/"+wh2.ID, string(rawWH2)); rec.Code != http.StatusOK {
		t.Fatalf("update warehouse draft v2 = %d body=%s", rec.Code, rec.Body)
	}
	rec = req(h, "POST", "/api/v1/warehouses/WH_01/maps/"+wh2.ID+"/publish", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "stopped") {
		t.Fatalf("publish warehouse v2 = %d body=%s", rec.Code, rec.Body)
	}
	var whList []WarehouseMapSummary
	rec = req(h, "GET", "/api/v1/warehouses/WH_01/maps", "")
	_ = json.Unmarshal(rec.Body.Bytes(), &whList)
	if rec.Code != http.StatusOK || len(whList) != 2 || whList[0].Version != 2 {
		t.Fatalf("list warehouses = %d items=%+v", rec.Code, whList)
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
	if locsResp.WarehouseID != "WH_01" || locsResp.Version != 2 || len(locsResp.Locations) == 0 {
		t.Fatalf("locations resp = %+v", locsResp)
	}
	for _, l := range locsResp.Locations {
		if l.FloorID != "F1" || !l.Enabled {
			t.Fatalf("filter leaked location %+v", l)
		}
	}

	// 5. Locate AS/RS GANTRY_001:
	//    (a) local (0, 0, 0) -> Warehouse (1500, 0, 0) inside SAFE_HANDOVER_01
	//    (b) local (0, 2000, 500) -> Warehouse (1500, 2000, 500) -> SiteWorld (3000, 2500, 500), outside zones.
	rec = req(h, "POST", "/api/v1/warehouses/WH_01/locate", `{"deviceClass":"asrs","deviceId":"GANTRY_001","floorId":"F1","local":{"x":0,"y":0,"z":0}}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("locate inside zone = %d body=%s", rec.Code, rec.Body)
	}
	var locHit struct {
		Warehouse Point3D         `json:"warehouse"`
		Zones     []WarehouseZone `json:"zones"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &locHit)
	if !almostEq(locHit.Warehouse.X, 1500) || len(locHit.Zones) != 1 || locHit.Zones[0].ID != "SAFE_HANDOVER_01" {
		t.Fatalf("locate inside zone resp = %+v", locHit)
	}

	rec = req(h, "POST", "/api/v1/warehouses/WH_01/locate", `{"deviceClass":"asrs","deviceId":"GANTRY_001","floorId":"F1","local":{"x":0,"y":2000,"z":500}}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("locate = %d body=%s", rec.Code, rec.Body)
	}
	var locResp struct {
		Warehouse Point3D         `json:"warehouse"`
		SiteWorld Point3D         `json:"siteWorld"`
		Zones     []WarehouseZone `json:"zones"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &locResp)
	if !almostEq(locResp.Warehouse.X, 1500) || !almostEq(locResp.Warehouse.Y, 2000) ||
		!almostEq(locResp.SiteWorld.X, 3000) || !almostEq(locResp.SiteWorld.Y, 2500) || len(locResp.Zones) != 0 {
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
	if rec := req(h, "PUT", "/api/v1/warehouses/WH_01/maps/"+wh2.ID, string(rawWH2)); rec.Code != http.StatusConflict {
		t.Fatalf("edit published wh = %d, want 409", rec.Code)
	}
}
