// Package api exposes the core REST API (device inventory, manual commands,
// zone E-Stop trigger). It only reads the registry and publishes to the bus.
package api

import (
	"encoding/json"
	"net/http"
	"time"

	"smartfactory/internal/registry"
	"smartfactory/pkg/bus"
	"smartfactory/pkg/canonical"
)

// Server holds the API dependencies.
type Server struct {
	site string
	reg  *registry.Registry
	bus  bus.Bus
}

// New returns the routed handler. site scopes zone E-Stop triggers.
func New(site string, reg *registry.Registry, b bus.Bus) http.Handler {
	s := &Server{site: site, reg: reg, bus: b}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	mux.HandleFunc("GET /api/v1/devices", s.listDevices)
	mux.HandleFunc("GET /api/v1/devices/{id}", s.getDevice)
	mux.HandleFunc("POST /api/v1/devices/{id}/commands", s.sendCommand)
	mux.HandleFunc("POST /api/v1/zones/{zone}/estop", s.zoneEStop)
	mux.HandleFunc("GET /api/v1/events", s.listEvents)
	return mux
}

func (s *Server) listEvents(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.reg.Events())
}

type commandRequest struct {
	Type   canonical.CommandType `json:"type"`
	Params map[string]any        `json:"params"`
}

type estopRequest struct {
	Reason string `json:"reason"`
}

func (s *Server) listDevices(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.reg.List())
}

func (s *Server) getDevice(w http.ResponseWriter, r *http.Request) {
	d, ok := s.reg.Get(r.PathValue("id"))
	if !ok {
		writeErr(w, http.StatusNotFound, "device not found")
		return
	}
	writeJSON(w, http.StatusOK, d)
}

func (s *Server) sendCommand(w http.ResponseWriter, r *http.Request) {
	d, ok := s.reg.Get(r.PathValue("id"))
	if !ok {
		writeErr(w, http.StatusNotFound, "device not found")
		return
	}
	var req commandRequest
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "malformed JSON body")
		return
	}
	cmd := canonical.Command{
		CommandID: canonical.NewID(), DeviceID: d.Ref.ID, Type: req.Type,
		Params: req.Params, IssuedAt: time.Now().UTC(), TraceID: r.Header.Get("X-Trace-Id"),
	}
	if err := cmd.Validate(); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	payload, _ := json.Marshal(cmd)
	if err := s.bus.Publish(d.Ref.Topic(canonical.KindCmd), payload, false); err != nil {
		writeErr(w, http.StatusBadGateway, "bus unavailable")
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"commandId": cmd.CommandID})
}

func (s *Server) zoneEStop(w http.ResponseWriter, r *http.Request) {
	var req estopRequest
	if r.ContentLength != 0 {
		if err := decode(r, &req); err != nil {
			writeErr(w, http.StatusBadRequest, "malformed JSON body")
			return
		}
	}
	zone := r.PathValue("zone")
	if req.Reason == "" {
		req.Reason = "manual"
	}
	payload, _ := json.Marshal(canonical.SafetyTrigger{Zone: zone, Reason: req.Reason, Source: "api", Timestamp: time.Now().UTC()})
	if err := s.bus.Publish(canonical.ZoneTopic(s.site, zone, canonical.ZoneTrigger), payload, false); err != nil {
		writeErr(w, http.StatusBadGateway, "bus unavailable")
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"zone": zone, "status": "triggered"})
}

func decode(r *http.Request, v any) error {
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<20))
	dec.DisallowUnknownFields()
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
