package spatial

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
)

// Handler exposes the Spatial Engine REST API on /api/v1/maps/*.
type Handler struct {
	defaultSite string
	store       Store
}

// NewHandler constructs the routed HTTP handler.
func NewHandler(defaultSite string, store Store) http.Handler {
	h := &Handler{defaultSite: defaultSite, store: store}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})
	mux.HandleFunc("GET /api/v1/maps", h.list)
	mux.HandleFunc("POST /api/v1/maps", h.createDraft)
	mux.HandleFunc("GET /api/v1/maps/active", h.getActive)
	mux.HandleFunc("POST /api/v1/maps/generate", h.generate)
	mux.HandleFunc("POST /api/v1/maps/import", h.importJSON)
	mux.HandleFunc("POST /api/v1/maps/active/transform", h.transform)
	mux.HandleFunc("POST /api/v1/maps/active/locate", h.locate)
	mux.HandleFunc("GET /api/v1/maps/{id}", h.getByID)
	mux.HandleFunc("PUT /api/v1/maps/{id}", h.updateDraft)
	mux.HandleFunc("POST /api/v1/maps/{id}/publish", h.publish)
	mux.HandleFunc("POST /api/v1/maps/{id}/rollback", h.rollback)
	return mux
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
	case errors.Is(err, ErrNotFound):
		writeErr(w, http.StatusNotFound, err.Error())
	case errors.Is(err, ErrInvalidMap), errors.Is(err, ErrSingularMatrix):
		writeErr(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, ErrNotEditable):
		writeErr(w, http.StatusConflict, err.Error())
	default:
		writeErr(w, http.StatusInternalServerError, err.Error())
	}
}
