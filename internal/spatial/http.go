package spatial

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
)

// Route pairs an HTTP method and Go 1.22+ ServeMux path with its handler.
// Exposed via Routes() so OpenAPI coverage tests verify every registered endpoint.
type Route struct {
	Method  string
	Path    string
	Handler http.HandlerFunc
}

// Handler exposes the Spatial Engine REST API (3-tier /sites, /warehouses, /spatial
// plus temporary deprecated v1 /maps routes kept until web/ops-console migrates in Step 4).
type Handler struct {
	defaultSite string
	store       Store
	tiers       TierStore
	corsOrigin  string
}

// NewHandler constructs the routed HTTP handler using store (if store also implements
// TierStore, such as *PGStore, it is reused for 3-tier routes; otherwise an in-memory TierStore is wired).
func NewHandler(defaultSite string, store Store) http.Handler {
	tiers, ok := store.(TierStore)
	if !ok {
		tiers = NewMemTierStore()
	}
	return NewAPI(defaultSite, store, tiers, "").HTTPHandler()
}

// NewAPI builds the Spatial Engine API controller with explicit legacy & 3-tier stores.
func NewAPI(defaultSite string, store Store, tiers TierStore, corsOrigin string) *Handler {
	return &Handler{defaultSite: defaultSite, store: store, tiers: tiers, corsOrigin: corsOrigin}
}

// Routes returns the complete authoritative route list for spatial-engine.
func (h *Handler) Routes() []Route {
	routes := []Route{
		{Method: http.MethodGet, Path: "/healthz", Handler: func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("ok"))
		}},
	}
	routes = append(routes, h.tierRoutes()...)
	// Temporary deprecated v1 routes (kept until web/ops-console migrates in Step 4).
	routes = append(routes,
		Route{http.MethodGet, "/api/v1/maps", h.list},
		Route{http.MethodPost, "/api/v1/maps", h.createDraft},
		Route{http.MethodGet, "/api/v1/maps/active", h.getActive},
		Route{http.MethodPost, "/api/v1/maps/generate", h.generate},
		Route{http.MethodPost, "/api/v1/maps/import", h.importJSON},
		Route{http.MethodPost, "/api/v1/maps/active/transform", h.transform},
		Route{http.MethodPost, "/api/v1/maps/active/locate", h.locate},
		Route{http.MethodGet, "/api/v1/maps/{id}", h.getByID},
		Route{http.MethodPut, "/api/v1/maps/{id}", h.updateDraft},
		Route{http.MethodPost, "/api/v1/maps/{id}/publish", h.publish},
		Route{http.MethodPost, "/api/v1/maps/{id}/rollback", h.rollback},
	)
	return routes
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

func (h *Handler) site(r *http.Request) string {
	if s := r.URL.Query().Get("site"); s != "" {
		return s
	}
	return h.defaultSite
}

func (h *Handler) list(w http.ResponseWriter, r *http.Request) {
	items, err := h.store.List(r.Context(), h.site(r))
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	if items == nil {
		items = []MapSummary{}
	}
	writeJSON(w, http.StatusOK, items)
}

func (h *Handler) createDraft(w http.ResponseWriter, r *http.Request) {
	var m FactoryMap
	if err := decodeJSON(r, &m); err != nil {
		writeErr(w, http.StatusBadRequest, "malformed JSON body")
		return
	}
	if m.Site == "" {
		m.Site = h.defaultSite
	}
	created, err := h.store.CreateDraft(r.Context(), m)
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, created)
}

func (h *Handler) getActive(w http.ResponseWriter, r *http.Request) {
	m, err := h.store.GetActive(r.Context(), h.site(r))
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, m)
}

func (h *Handler) getByID(w http.ResponseWriter, r *http.Request) {
	m, err := h.store.Get(r.Context(), r.PathValue("id"))
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, m)
}

func (h *Handler) updateDraft(w http.ResponseWriter, r *http.Request) {
	var m FactoryMap
	if err := decodeJSON(r, &m); err != nil {
		writeErr(w, http.StatusBadRequest, "malformed JSON body")
		return
	}
	if m.Site == "" {
		m.Site = h.defaultSite
	}
	updated, err := h.store.UpdateDraft(r.Context(), r.PathValue("id"), m)
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

func (h *Handler) publish(w http.ResponseWriter, r *http.Request) {
	m, err := h.store.Publish(r.Context(), r.PathValue("id"))
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, m)
}

func (h *Handler) rollback(w http.ResponseWriter, r *http.Request) {
	m, err := h.store.Rollback(r.Context(), r.PathValue("id"))
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, m)
}

type generatePayload struct {
	GenerateRequest
	Publish bool `json:"publish"`
}

func (h *Handler) generate(w http.ResponseWriter, r *http.Request) {
	var req generatePayload
	if r.ContentLength != 0 {
		if err := decodeJSON(r, &req); err != nil {
			writeErr(w, http.StatusBadRequest, "malformed JSON body")
			return
		}
	}
	if req.Site == "" {
		req.Site = h.defaultSite
	}
	draft := GenerateWarehouseMap(req.GenerateRequest)
	saved, err := h.store.CreateDraft(r.Context(), draft)
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	if req.Publish {
		saved, err = h.store.Publish(r.Context(), saved.ID)
		if err != nil {
			writeStoreErr(w, err)
			return
		}
	}
	writeJSON(w, http.StatusCreated, saved)
}

func (h *Handler) importJSON(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(http.MaxBytesReader(nil, r.Body, 4<<20))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "unable to read request body")
		return
	}
	parsed, err := ImportMapJSON(h.site(r), raw)
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	saved, err := h.store.CreateDraft(r.Context(), parsed)
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, saved)
}

type transformRequest struct {
	Site        string   `json:"site,omitempty"`
	DeviceClass string   `json:"deviceClass"`
	DeviceID    string   `json:"deviceId,omitempty"`
	Local       *Point3D `json:"local,omitempty"`
	World       *Point3D `json:"world,omitempty"`
}

func (h *Handler) transform(w http.ResponseWriter, r *http.Request) {
	var req transformRequest
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "malformed JSON body")
		return
	}
	if req.Local == nil && req.World == nil {
		writeErr(w, http.StatusBadRequest, "either local or world point is required")
		return
	}
	site := req.Site
	if site == "" {
		site = h.site(r)
	}
	m, err := h.store.GetActive(r.Context(), site)
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	frame, found := m.FrameFor(req.DeviceClass, req.DeviceID)
	resp := map[string]any{"frame": frame, "frameMatched": found}
	if req.Local != nil {
		world, err := frame.LocalToWorld(*req.Local)
		if err != nil {
			writeErr(w, http.StatusUnprocessableEntity, err.Error())
			return
		}
		resp["local"] = *req.Local
		resp["world"] = world
	} else if req.World != nil {
		local, err := frame.WorldToLocal(*req.World)
		if err != nil {
			writeErr(w, http.StatusUnprocessableEntity, err.Error())
			return
		}
		resp["world"] = *req.World
		resp["local"] = local
	}
	writeJSON(w, http.StatusOK, resp)
}

type locateRequest struct {
	Site        string   `json:"site,omitempty"`
	SubMapID    string   `json:"subMapId"`
	DeviceClass string   `json:"deviceClass,omitempty"`
	DeviceID    string   `json:"deviceId,omitempty"`
	Local       *Point3D `json:"local,omitempty"`
	World       *Point3D `json:"world,omitempty"`
	MaxDistMM   float64  `json:"maxDistMm,omitempty"`
}

func (h *Handler) locate(w http.ResponseWriter, r *http.Request) {
	var req locateRequest
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "malformed JSON body")
		return
	}
	if req.Local == nil && req.World == nil {
		writeErr(w, http.StatusBadRequest, "either local or world point is required")
		return
	}
	site := req.Site
	if site == "" {
		site = h.site(r)
	}
	m, err := h.store.GetActive(r.Context(), site)
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	if req.SubMapID == "" && len(m.SubMaps) > 0 {
		req.SubMapID = m.SubMaps[0].ID
	}
	var world Point3D
	if req.World != nil {
		world = *req.World
	} else {
		world, err = m.ToWorld(req.DeviceClass, req.DeviceID, *req.Local)
		if err != nil {
			writeErr(w, http.StatusUnprocessableEntity, err.Error())
			return
		}
	}
	pt2 := Point2D{X: world.X, Y: world.Y}
	zones := m.ZonesAt(req.SubMapID, pt2, "")
	safeAreas := m.ZonesAt(req.SubMapID, pt2, ZoneSafeArea)
	if zones == nil {
		zones = []Zone{}
	}
	if safeAreas == nil {
		safeAreas = []Zone{}
	}
	resp := map[string]any{
		"subMapId":  req.SubMapID,
		"world":     world,
		"zones":     zones,
		"safeAreas": safeAreas,
	}
	if node, dist, ok := m.NearestNode(req.SubMapID, pt2, req.MaxDistMM); ok {
		resp["nearestNode"] = node
		resp["distanceMm"] = dist
	}
	writeJSON(w, http.StatusOK, resp)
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
