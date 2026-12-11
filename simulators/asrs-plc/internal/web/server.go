package web

import (
	"context"
	"embed"
	"encoding/json"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"plc-simulator/internal/app"
)

//go:embed static/*
var staticFiles embed.FS

// Server serves the Web Dashboard, REST control endpoints, and WebSocket stream.
type Server struct {
	rt         *app.Runtime
	listenAddr string
	logger     *slog.Logger
	httpSrv    *http.Server
	upgrader   websocket.Upgrader
	wsMu       sync.Mutex
	clients    map[*websocket.Conn]struct{}
}

// NewServer creates the HTTP/WebSocket dashboard server.
func NewServer(rt *app.Runtime, listenAddr string, logger *slog.Logger) *Server {
	if logger == nil {
		logger = slog.Default()
	}
	return &Server{
		rt:         rt,
		listenAddr: listenAddr,
		logger:     logger,
		upgrader: websocket.Upgrader{
			CheckOrigin: func(*http.Request) bool { return true },
		},
		clients: make(map[*websocket.Conn]struct{}),
	}
}

// Start binds HTTP listener and streams snapshots over WebSocket until ctx is cancelled.
func (s *Server) Start(ctx context.Context) (string, error) {
	mux := http.NewServeMux()

	sub, err := fs.Sub(staticFiles, "static")
	if err != nil {
		return "", err
	}
	mux.Handle("/", http.FileServer(http.FS(sub)))
	mux.HandleFunc("/ws", s.handleWS)
	mux.HandleFunc("/api/snapshot", s.handleSnapshot)
	mux.HandleFunc("/api/scenarios", s.handleScenarios)
	mux.HandleFunc("/api/scenarios/start", s.handleScenarioStart)
	mux.HandleFunc("/api/scenarios/stop", s.handleScenarioStop)
	mux.HandleFunc("/api/signal", s.handleSetSignal)
	mux.HandleFunc("/api/mode", s.handleSetMode)
	mux.HandleFunc("/api/fault/error", s.handleSetErrorBit)
	mux.HandleFunc("/api/fault/warning", s.handleSetWarningBit)
	mux.HandleFunc("/api/fault/reset", s.handleResetError)
	mux.HandleFunc("/api/clock", s.handleClockConfig)
	mux.HandleFunc("/api/timescale", s.handleTimeScale)
	mux.HandleFunc("/api/cell", s.handleSetCell)
	mux.HandleFunc("/api/reset", s.handleResetAll)

	ln, err := net.Listen("tcp", s.listenAddr)
	if err != nil {
		return "", err
	}

	s.httpSrv = &http.Server{Handler: mux}
	go func() {
		if err := s.httpSrv.Serve(ln); err != nil && err != http.ErrServerClosed {
			s.logger.Error("web server stopped", "error", err)
		}
	}()
	go s.broadcastLoop(ctx)

	return ln.Addr().String(), nil
}

// Close shuts down the HTTP server and closes active WebSocket clients.
func (s *Server) Close(ctx context.Context) error {
	s.wsMu.Lock()
	for c := range s.clients {
		_ = c.Close()
	}
	s.clients = make(map[*websocket.Conn]struct{})
	s.wsMu.Unlock()
	if s.httpSrv != nil {
		return s.httpSrv.Shutdown(ctx)
	}
	return nil
}

func (s *Server) broadcastLoop(ctx context.Context) {
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.wsMu.Lock()
			hasClients := len(s.clients) > 0
			if !hasClients {
				s.wsMu.Unlock()
				continue
			}
			payload, err := json.Marshal(s.rt.Snapshot())
			if err != nil {
				s.wsMu.Unlock()
				continue
			}
			for c := range s.clients {
				_ = c.SetWriteDeadline(time.Now().Add(2 * time.Second))
				if err := c.WriteMessage(websocket.TextMessage, payload); err != nil {
					_ = c.Close()
					delete(s.clients, c)
				}
			}
			s.wsMu.Unlock()
		}
	}
}

func (s *Server) handleWS(w http.ResponseWriter, r *http.Request) {
	conn, err := s.upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	s.wsMu.Lock()
	s.clients[conn] = struct{}{}
	s.wsMu.Unlock()

	// Send initial frame immediately.
	if payload, err := json.Marshal(s.rt.Snapshot()); err == nil {
		_ = conn.WriteMessage(websocket.TextMessage, payload)
	}

	for {
		if _, _, err := conn.ReadMessage(); err != nil {
			s.wsMu.Lock()
			delete(s.clients, conn)
			s.wsMu.Unlock()
			_ = conn.Close()
			return
		}
	}
}

func (s *Server) handleSnapshot(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.rt.Snapshot())
}

func (s *Server) handleScenarios(w http.ResponseWriter, r *http.Request) {
	list, err := s.rt.Runner.ListScenarios()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) handleScenarioStart(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ID string `json:"id"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if err := s.rt.Runner.Start(context.Background(), body.ID); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleScenarioStop(w http.ResponseWriter, r *http.Request) {
	s.rt.Runner.Stop()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleSetSignal(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Signal string `json:"signal"`
		Value  any    `json:"value"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if err := s.rt.WriteSignal(body.Signal, body.Value); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleSetMode(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Mode string `json:"mode"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if err := s.rt.SetMode(body.Mode); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleSetErrorBit(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Word string `json:"word"`
		Bit  int    `json:"bit"`
		On   bool   `json:"on"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if err := s.rt.SetErrorBit(body.Word, body.Bit, body.On); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleSetWarningBit(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Word string `json:"word"`
		Bit  int    `json:"bit"`
		On   bool   `json:"on"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if err := s.rt.SetWarningBit(body.Word, body.Bit, body.On); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleResetError(w http.ResponseWriter, r *http.Request) {
	s.rt.ResetError()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleClockConfig(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Frozen       *bool   `json:"frozen"`
		WatchdogMode *string `json:"watchdog_mode"`
		AutoEcho     *bool   `json:"auto_echo"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if body.Frozen != nil {
		s.rt.SetClockFrozen(*body.Frozen)
	}
	if body.WatchdogMode != nil {
		s.rt.SetClockWatchdogMode(*body.WatchdogMode)
	}
	if body.AutoEcho != nil {
		s.rt.SetAutoEchoClock(*body.AutoEcho)
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleTimeScale(w http.ResponseWriter, r *http.Request) {
	var body struct {
		TimeScale float64 `json:"time_scale"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	s.rt.SetTimeScale(body.TimeScale)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleSetCell(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Row      int  `json:"row"`
		Rack     int  `json:"rack"`
		Level    int  `json:"level"`
		Occupied bool `json:"occupied"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if err := s.rt.SetCell(body.Row, body.Rack, body.Level, body.Occupied); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleResetAll(w http.ResponseWriter, r *http.Request) {
	s.rt.ResetAll()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func decodeJSON(r *http.Request, out any) error {
	defer r.Body.Close()
	return json.NewDecoder(r.Body).Decode(out)
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, err error) {
	writeJSON(w, code, map[string]string{"error": err.Error()})
}
