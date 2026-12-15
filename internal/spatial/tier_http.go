package spatial

import (
	"errors"
	"net/http"
)

func (h *Handler) tierRoutes() []Route {
	return []Route{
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

// ---- Tier 1 handlers ----

func (h *Handler) listSiteMaps(w http.ResponseWriter, r *http.Request) {
	items, err := h.tiers.ListSites(r.Context(), r.PathValue("site"))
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
	created, err := h.tiers.CreateSiteDraft(r.Context(), m)
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, created)
}

func (h *Handler) getActiveSiteMap(w http.ResponseWriter, r *http.Request) {
	m, err := h.tiers.GetActiveSite(r.Context(), r.PathValue("site"))
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, m)
}

func (h *Handler) getSiteMapByID(w http.ResponseWriter, r *http.Request) {
	m, err := h.tiers.GetSite(r.Context(), r.PathValue("id"))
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
	updated, err := h.tiers.UpdateSiteDraft(r.Context(), r.PathValue("id"), m)
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

func (h *Handler) publishSiteMap(w http.ResponseWriter, r *http.Request) {
	m, err := h.tiers.GetSite(r.Context(), r.PathValue("id"))
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	if m.SiteID != r.PathValue("site") {
		writeErr(w, http.StatusNotFound, ErrNotFound.Error())
		return
	}
	pub, err := h.tiers.PublishSite(r.Context(), m.ID)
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
	items, err := h.tiers.ListWarehouses(r.Context(), r.PathValue("warehouse"))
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
	created, err := h.tiers.CreateWarehouseDraft(r.Context(), m)
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, created)
}

func (h *Handler) getActiveWarehouseMap(w http.ResponseWriter, r *http.Request) {
	m, err := h.tiers.GetActiveWarehouse(r.Context(), r.PathValue("warehouse"))
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, m)
}

func (h *Handler) getWarehouseMapByID(w http.ResponseWriter, r *http.Request) {
	m, err := h.tiers.GetWarehouse(r.Context(), r.PathValue("id"))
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
	updated, err := h.tiers.UpdateWarehouseDraft(r.Context(), r.PathValue("id"), m)
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

func (h *Handler) publishWarehouseMap(w http.ResponseWriter, r *http.Request) {
	m, err := h.tiers.GetWarehouse(r.Context(), r.PathValue("id"))
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	if m.WarehouseID != r.PathValue("warehouse") {
		writeErr(w, http.StatusNotFound, ErrNotFound.Error())
		return
	}
	pub, err := h.tiers.PublishWarehouse(r.Context(), m.ID)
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
	ThreeTierDemoRequest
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
	_, draft := GenerateThreeTierDemo(req.ThreeTierDemoRequest)
	saved, err := h.tiers.CreateWarehouseDraft(r.Context(), draft)
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	if req.Publish {
		saved, err = h.tiers.PublishWarehouse(r.Context(), saved.ID)
		if err != nil {
			writeStoreErr(w, err)
			return
		}
	}
	writeJSON(w, http.StatusCreated, saved)
}

func (h *Handler) listWarehouseLocations(w http.ResponseWriter, r *http.Request) {
	m, err := h.tiers.GetActiveWarehouse(r.Context(), r.PathValue("warehouse"))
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
	wh, err := h.tiers.GetActiveWarehouse(r.Context(), r.PathValue("warehouse"))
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
	if site, err := h.tiers.GetActiveSite(r.Context(), siteID); err == nil {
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
