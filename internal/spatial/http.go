package spatial

import (
	"encoding/json"
	"errors"
	"net/http"
)

// Route pairs an HTTP method and Go 1.22+ ServeMux path with its handler.
// Exposed via Routes() so OpenAPI coverage tests verify every registered endpoint.
type Route struct {
	Method  string
	Path    string
	Handler http.HandlerFunc
}

// Handler exposes the 3-tier Spatial Engine REST API (/sites, /warehouses, /spatial).
type Handler struct {
	defaultSite string
	store       Store
	corsOrigin  string
}

// NewHandler constructs the routed HTTP handler backed by store.
func NewHandler(defaultSite string, store Store) http.Handler {
	return NewAPI(defaultSite, store, "").HTTPHandler()
}

// NewAPI builds the Spatial Engine API controller with optional dev CORS origin.
func NewAPI(defaultSite string, store Store, corsOrigin string) *Handler {
	return &Handler{defaultSite: defaultSite, store: store, corsOrigin: corsOrigin}
}

// Routes returns the complete authoritative route list for spatial-engine.
func (h *Handler) Routes() []Route {
	return []Route{
		{http.MethodGet, "/healthz", func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("ok"))
		}},

		// Tier 1: Site Master Map (minimal warehouse placements in Site World Frame).
		{http.MethodGet, "/api/v1/sites/{site}/maps", h.listSiteMaps},
		{http.MethodPost, "/api/v1/sites/{site}/maps", h.createSiteDraft},
		{http.MethodGet, "/api/v1/sites/{site}/maps/active", h.getActiveSiteMap},
		{http.MethodGet, "/api/v1/sites/{site}/maps/{id}", h.getSiteMapByID},
		{http.MethodPut, "/api/v1/sites/{site}/maps/{id}", h.updateSiteDraft},
		{http.MethodPost, "/api/v1/sites/{site}/maps/{id}/publish", h.publishSiteMap},

		// Tier 2 + 3: Warehouse Map (globally-unique warehouseId, no site param needed).
		{http.MethodGet, "/api/v1/warehouses/{warehouse}/maps", h.listWarehouseMaps},
		{http.MethodPost, "/api/v1/warehouses/{warehouse}/maps", h.createWarehouseDraft},
		{http.MethodGet, "/api/v1/warehouses/{warehouse}/map/active", h.getActiveWarehouseMap},
		{http.MethodGet, "/api/v1/warehouses/{warehouse}/maps/{id}", h.getWarehouseMapByID},
		{http.MethodPut, "/api/v1/warehouses/{warehouse}/maps/{id}", h.updateWarehouseDraft},
		{http.MethodPost, "/api/v1/warehouses/{warehouse}/maps/{id}/publish", h.publishWarehouseMap},
		{http.MethodPost, "/api/v1/warehouses/{warehouse}/maps/generate", h.generateWarehouseDemo},
		{http.MethodGet, "/api/v1/warehouses/{warehouse}/locations", h.listWarehouseLocations},
		{http.MethodPost, "/api/v1/warehouses/{warehouse}/locate", h.locateInWarehouse},

		// Least-Squares 6-DOF Affine Calibration (>= 4 control points).
		{http.MethodPost, "/api/v1/spatial/calibrate", h.calibrateAffine},
	}
}

// HTTPHandler builds the ServeMux from Routes() with optional dev CORS headers for Swagger UI.
func (h *Handler) HTTPHandler() http.Handler {
	mux := http.NewServeMux()
	for _, rt := range h.Routes() {
		mux.HandleFunc(rt.Method+" "+rt.Path, rt.Handler)
	}
	if h.corsOrigin == "" {
		return mux
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", h.corsOrigin)
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

// ---- Tier 1 handlers ----

func (h *Handler) listSiteMaps(w http.ResponseWriter, r *http.Request) {
	items, err := h.store.ListSites(r.Context(), r.PathValue("site"))
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, items)
}

func (h *Handler) createSiteDraft(w http.ResponseWriter, r *http.Request) {
	var m SiteMap
	if err := decodeJSON(r, &m); err != nil {
		writeErr(w, http.StatusBadRequest, "malformed JSON body")
		return
	}
	m.SiteID = r.PathValue("site")
	created, err := h.store.CreateSiteDraft(r.Context(), m)
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, created)
}

func (h *Handler) getActiveSiteMap(w http.ResponseWriter, r *http.Request) {
	m, err := h.store.GetActiveSite(r.Context(), r.PathValue("site"))
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, m)
}

func (h *Handler) getSiteMapByID(w http.ResponseWriter, r *http.Request) {
	m, err := h.store.GetSite(r.Context(), r.PathValue("id"))
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	if m.SiteID != r.PathValue("site") {
		writeErr(w, http.StatusNotFound, ErrNotFound.Error())
		return
	}
	writeJSON(w, http.StatusOK, m)
}

func (h *Handler) updateSiteDraft(w http.ResponseWriter, r *http.Request) {
	var m SiteMap
	if err := decodeJSON(r, &m); err != nil {
		writeErr(w, http.StatusBadRequest, "malformed JSON body")
		return
	}
	m.SiteID = r.PathValue("site")
	updated, err := h.store.UpdateSiteDraft(r.Context(), r.PathValue("id"), m)
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

func (h *Handler) publishSiteMap(w http.ResponseWriter, r *http.Request) {
	m, err := h.store.GetSite(r.Context(), r.PathValue("id"))
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	if m.SiteID != r.PathValue("site") {
		writeErr(w, http.StatusNotFound, ErrNotFound.Error())
		return
	}
	pub, err := h.store.PublishSite(r.Context(), m.ID)
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"map":    pub,
		"notice": PublishStoppedWarehouseNotice,
	})
}

// ---- Tier 2 + 3 handlers (globally-unique warehouseId) ----

func (h *Handler) listWarehouseMaps(w http.ResponseWriter, r *http.Request) {
	items, err := h.store.ListWarehouses(r.Context(), r.PathValue("warehouse"))
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, items)
}

func (h *Handler) createWarehouseDraft(w http.ResponseWriter, r *http.Request) {
	var m WarehouseMap
	if err := decodeJSON(r, &m); err != nil {
		writeErr(w, http.StatusBadRequest, "malformed JSON body")
		return
	}
	m.WarehouseID = r.PathValue("warehouse")
	created, err := h.store.CreateWarehouseDraft(r.Context(), m)
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, created)
}

func (h *Handler) getActiveWarehouseMap(w http.ResponseWriter, r *http.Request) {
	m, err := h.store.GetActiveWarehouse(r.Context(), r.PathValue("warehouse"))
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, m)
}

func (h *Handler) getWarehouseMapByID(w http.ResponseWriter, r *http.Request) {
	m, err := h.store.GetWarehouse(r.Context(), r.PathValue("id"))
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	if m.WarehouseID != r.PathValue("warehouse") {
		writeErr(w, http.StatusNotFound, ErrNotFound.Error())
		return
	}
	writeJSON(w, http.StatusOK, m)
}

func (h *Handler) updateWarehouseDraft(w http.ResponseWriter, r *http.Request) {
	var m WarehouseMap
	if err := decodeJSON(r, &m); err != nil {
		writeErr(w, http.StatusBadRequest, "malformed JSON body")
		return
	}
	m.WarehouseID = r.PathValue("warehouse")
	updated, err := h.store.UpdateWarehouseDraft(r.Context(), r.PathValue("id"), m)
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

func (h *Handler) publishWarehouseMap(w http.ResponseWriter, r *http.Request) {
	m, err := h.store.GetWarehouse(r.Context(), r.PathValue("id"))
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	if m.WarehouseID != r.PathValue("warehouse") {
		writeErr(w, http.StatusNotFound, ErrNotFound.Error())
		return
	}
	pub, err := h.store.PublishWarehouse(r.Context(), m.ID)
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"map":    pub,
		"notice": PublishStoppedWarehouseNotice,
	})
}

type generateWarehousePayload struct {
	DemoRequest
	Publish bool `json:"publish"`
}

func (h *Handler) generateWarehouseDemo(w http.ResponseWriter, r *http.Request) {
	var req generateWarehousePayload
	if r.ContentLength != 0 {
		if err := decodeJSON(r, &req); err != nil {
			writeErr(w, http.StatusBadRequest, "malformed JSON body")
			return
		}
	}
	req.WarehouseID = r.PathValue("warehouse")
	if req.SiteID == "" {
		req.SiteID = h.defaultSite
	}
	_, draft := GenerateDemo(req.DemoRequest)
	saved, err := h.store.CreateWarehouseDraft(r.Context(), draft)
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	if req.Publish {
		saved, err = h.store.PublishWarehouse(r.Context(), saved.ID)
		if err != nil {
			writeStoreErr(w, err)
			return
		}
	}
	writeJSON(w, http.StatusCreated, saved)
}

func (h *Handler) listWarehouseLocations(w http.ResponseWriter, r *http.Request) {
	m, err := h.store.GetActiveWarehouse(r.Context(), r.PathValue("warehouse"))
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	floorID := r.URL.Query().Get("floorId")
	onlyEnabled := r.URL.Query().Get("onlyEnabled") == "true"
	writeJSON(w, http.StatusOK, map[string]any{
		"warehouseId": m.WarehouseID,
		"version":     m.Version,
		"publishedAt": m.PublishedAt,
		"floors":      m.Floors,
		"locations":   m.LocationsFiltered(floorID, onlyEnabled),
	})
}

type warehouseLocateRequest struct {
	SiteID      string  `json:"siteId,omitempty"`
	LayerID     string  `json:"layerId,omitempty"`
	DeviceClass string  `json:"deviceClass,omitempty"`
	DeviceID    string  `json:"deviceId,omitempty"`
	FloorID     string  `json:"floorId"`
	Local       Point3D `json:"local"`
}

func (h *Handler) locateInWarehouse(w http.ResponseWriter, r *http.Request) {
	var req warehouseLocateRequest
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "malformed JSON body")
		return
	}
	wh, err := h.store.GetActiveWarehouse(r.Context(), r.PathValue("warehouse"))
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	if req.FloorID == "" && len(wh.Floors) > 0 {
		req.FloorID = wh.Floors[0].ID
	}
	whPt, err := wh.LocalToWarehouse(req.LayerID, req.DeviceClass, req.DeviceID, req.FloorID, req.Local)
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	zones := wh.ZonesAtFloor(req.FloorID, Point2D{X: whPt.X, Y: whPt.Y})
	if zones == nil {
		zones = []WarehouseZone{}
	}
	resp := map[string]any{
		"warehouseId": wh.WarehouseID,
		"floorId":     req.FloorID,
		"warehouse":   whPt,
		"zones":       zones,
	}
	siteID := req.SiteID
	if siteID == "" {
		siteID = h.defaultSite
	}
	if site, err := h.store.GetActiveSite(r.Context(), siteID); err == nil {
		if pl, ok := site.PlacementFor(wh.WarehouseID); ok {
			resp["siteId"] = site.SiteID
			resp["siteWorld"] = pl.WarehouseToSite(whPt)
		}
	} else if !errors.Is(err, ErrNotFound) {
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

type calibrateRequest struct {
	ControlPoints     []ControlPoint `json:"controlPoints"`
	MaxAllowedErrorMM float64        `json:"maxAllowedErrorMm,omitempty"`
}

func (h *Handler) calibrateAffine(w http.ResponseWriter, r *http.Request) {
	var req calibrateRequest
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "malformed JSON body")
		return
	}
	res, err := FitAffineLS(req.ControlPoints)
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	limit := req.MaxAllowedErrorMM
	if limit <= 0 {
		limit = DefaultMaxAffineErrorMM
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"matrix":            res.Matrix,
		"rmsErrorMm":        res.RMSErrorMM,
		"maxErrorMm":        res.MaxErrorMM,
		"maxAllowedErrorMm": limit,
		"withinThreshold":   res.MaxErrorMM <= limit,
	})
}

func decodeJSON(r *http.Request, v any) error {
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 4<<20))
	return dec.Decode(v)
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

func writeStoreErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrNotFound), errors.Is(err, ErrFrameNotFound):
		writeErr(w, http.StatusNotFound, err.Error())
	case errors.Is(err, ErrInvalidMap), errors.Is(err, ErrSingularMatrix),
		errors.Is(err, ErrInsufficientPoints), errors.Is(err, ErrAffineErrorTooHigh):
		writeErr(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, ErrNotEditable):
		writeErr(w, http.StatusConflict, err.Error())
	default:
		writeErr(w, http.StatusInternalServerError, err.Error())
	}
}
