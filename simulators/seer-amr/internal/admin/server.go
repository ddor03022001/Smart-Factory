package admin

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"virtual_amr/internal/mapstore"
	"virtual_amr/internal/protocol"
	"virtual_amr/internal/sim"
)

//go:embed web/*
var webFS embed.FS

// Server exposes the Simulator Admin REST API, WebSocket feed, and embedded 2D Web UI.
type Server struct {
	addr     string
	engine   *sim.Engine
	tcpMgr   *protocol.ServerManager
	httpSrv  *http.Server
	upgrader websocket.Upgrader

	wsMu      sync.Mutex
	wsClients map[*websocket.Conn]struct{}
}

// NewServer creates a new Admin & Visualizer HTTP server.
func NewServer(port int, engine *sim.Engine, tcpMgr *protocol.ServerManager) *Server {
	s := &Server{
		addr:   fmt.Sprintf(":%d", port),
		engine: engine,
		tcpMgr: tcpMgr,
		upgrader: websocket.Upgrader{
			CheckOrigin: func(r *http.Request) bool { return true },
		},
		wsClients: make(map[*websocket.Conn]struct{}),
	}

	mux := http.NewServeMux()
	// Admin REST API
	mux.HandleFunc("/sim/api/state", s.handleState)
	mux.HandleFunc("/sim/api/map", s.handleMapData)
	mux.HandleFunc("/sim/api/maps", s.handleListMaps)
	mux.HandleFunc("/sim/api/map/switch", s.handleSwitchMap)
	mux.HandleFunc("/sim/api/pose", s.handlePose)
	mux.HandleFunc("/sim/api/navigate", s.handleNavigate)
	mux.HandleFunc("/sim/api/motion", s.handleOpenLoop)
	mux.HandleFunc("/sim/api/battery", s.handleBattery)
	mux.HandleFunc("/sim/api/speed-scale", s.handleSpeedScale)
	mux.HandleFunc("/sim/api/slam", s.handleSlam)
	mux.HandleFunc("/sim/api/faults/block", s.handleFaultBlock)
	mux.HandleFunc("/sim/api/faults/emergency", s.handleFaultEmergency)
	mux.HandleFunc("/sim/api/faults/alarm", s.handleFaultAlarm)
	mux.HandleFunc("/sim/api/faults/motor", s.handleFaultMotor)
	mux.HandleFunc("/sim/api/faults/task-desync", s.handleFaultTaskDesync)
	mux.HandleFunc("/sim/api/faults/hw-estop-policy", s.handleFaultHWEStopPolicy)
	mux.HandleFunc("/sim/api/obstacles", s.handleObstacles)
	mux.HandleFunc("/sim/api/obstacles/", s.handleObstacleByID)
	mux.HandleFunc("/sim/api/network", s.handleNetwork)
	mux.HandleFunc("/sim/api/network/disconnect", s.handleNetworkDisconnect)
	mux.HandleFunc("/sim/api/logs", s.handleLogs)
	mux.HandleFunc("/sim/ws", s.handleWS)

	// Embedded Web UI
	sub, err := fs.Sub(webFS, "web")
	if err == nil {
		mux.Handle("/", http.FileServer(http.FS(sub)))
	}

	s.httpSrv = &http.Server{
		Addr:    s.addr,
		Handler: withCORS(mux),
	}
	return s
}

// Start runs the HTTP server and 10Hz WebSocket telemetry broadcaster until ctx is canceled.
func (s *Server) Start(ctx context.Context) error {
	go s.broadcastLoop(ctx)

	go func() {
		<-ctx.Done()
		shutCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = s.httpSrv.Shutdown(shutCtx)
	}()

	log.Printf("[ADMIN] Web 2D Visualizer & Fault API listening on http://localhost%s", s.addr)
	go func() {
		if err := s.httpSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Printf("[ADMIN] HTTP server error: %v", err)
		}
	}()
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
			clientCount := len(s.wsClients)
			s.wsMu.Unlock()
			if clientCount == 0 {
				continue
			}

			snap := s.engine.Snapshot()
			scan := s.engine.ScanLidar()
			msg := map[string]interface{}{
				"type":         "telemetry",
				"state":        snap,
				"laser_origin": [2]float64{scan.OriginX, scan.OriginY},
				"laser_points": scan.WorldPoints,
				"ports":        s.tcpMgr.PortStatuses(),
				"network":      s.tcpMgr.GetNetworkFaults(),
				"logs":         s.tcpMgr.RecentCommands(30),
			}
			payload, err := json.Marshal(msg)
			if err != nil {
				continue
			}

			s.wsMu.Lock()
			for c := range s.wsClients {
				_ = c.SetWriteDeadline(time.Now().Add(1 * time.Second))
				if err := c.WriteMessage(websocket.TextMessage, payload); err != nil {
					_ = c.Close()
					delete(s.wsClients, c)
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
	s.wsClients[conn] = struct{}{}
	s.wsMu.Unlock()

	go func() {
		defer func() {
			s.wsMu.Lock()
			delete(s.wsClients, conn)
			s.wsMu.Unlock()
			_ = conn.Close()
		}()
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				return
			}
		}
	}()
}

func (s *Server) handleState(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"state":   s.engine.Snapshot(),
		"ports":   s.tcpMgr.PortStatuses(),
		"network": s.tcpMgr.GetNetworkFaults(),
	})
}

func (s *Server) handleMapData(w http.ResponseWriter, r *http.Request) {
	md := s.engine.MapStore().Active()
	if md == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "no active map"})
		return
	}

	// Downsample normalPosList to max ~12000 points for smooth browser rendering
	wallStep := 1
	if len(md.NormalPos) > 12000 {
		wallStep = len(md.NormalPos) / 12000
	}
	walls := make([][2]float64, 0, len(md.NormalPos)/wallStep+1)
	for i := 0; i < len(md.NormalPos); i += wallStep {
		p := md.NormalPos[i]
		walls = append(walls, [2]float64{p.X, p.Y})
	}

	curves := make([]map[string]interface{}, 0, len(md.Curves))
	for _, c := range md.Curves {
		pts := make([][2]float64, 0, len(c.Samples))
		step := 1
		if len(c.Samples) > 25 {
			step = len(c.Samples) / 25
		}
		for i := 0; i < len(c.Samples); i += step {
			pts = append(pts, [2]float64{c.Samples[i].X, c.Samples[i].Y})
		}
		if len(c.Samples) > 0 {
			last := c.Samples[len(c.Samples)-1]
			pts = append(pts, [2]float64{last.X, last.Y})
		}
		curves = append(curves, map[string]interface{}{
			"id":     c.ID,
			"from":   c.From,
			"to":     c.To,
			"points": pts,
		})
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"name":     md.Name,
		"md5":      md.MD5,
		"header":   md.Header,
		"stations": md.Stations,
		"curves":   curves,
		"walls":    walls,
	})
}

func (s *Server) handleListMaps(w http.ResponseWriter, r *http.Request) {
	names, metas := s.engine.MapStore().ListMaps()
	active := ""
	if md := s.engine.MapStore().Active(); md != nil {
		active = md.Name
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"current_map": active,
		"maps":        names,
		"files":       metas,
	})
}

func (s *Server) handleSwitchMap(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}
	var req struct {
		MapName string `json:"map_name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.MapName == "" {
		writeError(w, http.StatusBadRequest, "map_name required")
		return
	}
	if err := s.engine.SwitchMap(req.MapName); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true, "current_map": req.MapName})
}

func (s *Server) handlePose(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}
	var req struct {
		Station string  `json:"station"`
		X       float64 `json:"x"`
		Y       float64 `json:"y"`
		Angle   float64 `json:"angle"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.engine.TeleportPose(req.Station, req.X, req.Y, req.Angle); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true, "state": s.engine.Snapshot()})
}

func (s *Server) handleNavigate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}
	var req struct {
		Action   string `json:"action"` // go | pause | resume | cancel | stop
		TargetID string `json:"target_id"`
		SourceID string `json:"source_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var err error
	switch strings.ToLower(req.Action) {
	case "", "go":
		err = s.engine.StartPureFixedPath(req.SourceID, req.TargetID)
	case "pause":
		err = s.engine.PauseNavigation()
	case "resume":
		err = s.engine.ResumeNavigation()
	case "cancel":
		err = s.engine.CancelNavigation()
	case "stop":
		s.engine.StopRobot()
	default:
		writeError(w, http.StatusBadRequest, "unknown action")
		return
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true})
}

func (s *Server) handleOpenLoop(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}
	var req struct {
		Vx       float64 `json:"vx"`
		Vy       float64 `json:"vy"`
		W        float64 `json:"w"`
		Duration float64 `json:"duration"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.engine.StartOpenLoopMotion(req.Vx, req.Vy, req.W, 0, 0, req.Duration); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true})
}

func (s *Server) handleBattery(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}
	var req struct {
		Level       *float64 `json:"level"`
		Charging    *bool    `json:"charging"`
		DrainFactor *float64 `json:"drain_factor"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.engine.SetBattery(req.Level, req.Charging, req.DrainFactor)
	writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true, "state": s.engine.Snapshot()})
}

func (s *Server) handleSpeedScale(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}
	var req struct {
		Scale float64 `json:"scale"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Scale <= 0 {
		writeError(w, http.StatusBadRequest, "scale > 0 required")
		return
	}
	s.engine.SetTimeScale(req.Scale)
	writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true, "time_scale": req.Scale})
}

func (s *Server) handleSlam(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}
	var req struct {
		Enable   bool   `json:"enable"`
		SlamType int    `json:"slam_type"`
		TargetIP string `json:"target_ip"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.Enable {
		ip := req.TargetIP
		if ip == "" {
			ip = s.tcpMgr.LastPeerIP()
		}
		s.engine.StartSlam(req.SlamType, true, ip)
	} else {
		s.engine.StopSlam()
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true})
}

func (s *Server) handleFaultBlock(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}
	var req struct {
		Blocked bool    `json:"blocked"`
		Reason  int     `json:"reason"`
		X       float64 `json:"x"`
		Y       float64 `json:"y"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.engine.SetManualBlock(req.Blocked, req.Reason, req.X, req.Y)
	writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true})
}

func (s *Server) handleFaultEmergency(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}
	var req struct {
		Emergency *bool `json:"emergency"`
		DriverEmc *bool `json:"driver_emc"`
		Electric  *bool `json:"electric"`
		SoftEmc   *bool `json:"soft_emc"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.engine.SetHardwareEmergency(req.Emergency, req.DriverEmc, req.Electric)
	if req.SoftEmc != nil {
		s.engine.SetSoftEmergency(*req.SoftEmc)
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true})
}

func (s *Server) handleFaultAlarm(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodPost:
		var req struct {
			Level  string `json:"level"` // fatal | error | warning | notice
			Code   string `json:"code"`
			Desc   string `json:"desc"`
			Reason string `json:"reason"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		rec := s.engine.InjectAlarm(req.Level, req.Code, req.Desc, req.Reason)
		writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true, "alarm": rec})
	case http.MethodDelete:
		level := r.URL.Query().Get("level")
		code := r.URL.Query().Get("code")
		s.engine.ClearAlarmsAdmin(level, code)
		writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true})
	default:
		writeError(w, http.StatusMethodNotAllowed, "POST or DELETE required")
	}
}

func (s *Server) handleFaultMotor(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}
	var req struct {
		MotorName string `json:"motor_name"`
		Enable    bool   `json:"enable"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.engine.SetMotorEnable(req.MotorName, req.Enable); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true})
}

func (s *Server) handleFaultTaskDesync(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		desyncStop, sticky := s.engine.TaskDesyncFault()
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"desync_stop_legs":   desyncStop,
			"sticky_active_legs": sticky,
		})
	case http.MethodPost:
		var req struct {
			DesyncStopLegs   bool `json:"desync_stop_legs"`
			StickyActiveLegs bool `json:"sticky_active_legs"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		s.engine.SetTaskDesyncFault(req.DesyncStopLegs, req.StickyActiveLegs)
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"ok":                 true,
			"desync_stop_legs":   req.DesyncStopLegs,
			"sticky_active_legs": req.StickyActiveLegs,
		})
	default:
		writeError(w, http.StatusMethodNotAllowed, "GET or POST required")
	}
}

func (s *Server) handleFaultHWEStopPolicy(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"cancel_task_on_hw_estop": s.engine.HardwareEStopCancelTask(),
		})
	case http.MethodPost:
		var req struct {
			CancelTaskOnHWEStop bool `json:"cancel_task_on_hw_estop"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		s.engine.SetHardwareEStopCancelTask(req.CancelTaskOnHWEStop)
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"ok":                      true,
			"cancel_task_on_hw_estop": req.CancelTaskOnHWEStop,
		})
	default:
		writeError(w, http.StatusMethodNotAllowed, "GET or POST required")
	}
}

func (s *Server) handleObstacles(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, map[string]interface{}{"obstacles": s.engine.ListObstacles()})
	case http.MethodPost:
		var req struct {
			X      float64 `json:"x"`
			Y      float64 `json:"y"`
			Radius float64 `json:"radius"`
			Label  string  `json:"label"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		obs := s.engine.AddObstacle(req.X, req.Y, req.Radius, req.Label)
		writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true, "obstacle": obs})
	case http.MethodDelete:
		s.engine.ClearObstacles()
		writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true})
	default:
		writeError(w, http.StatusMethodNotAllowed, "GET, POST or DELETE required")
	}
}

func (s *Server) handleObstacleByID(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodDelete {
		writeError(w, http.StatusMethodNotAllowed, "DELETE required")
		return
	}
	id := strings.TrimPrefix(r.URL.Path, "/sim/api/obstacles/")
	if id == "" {
		writeError(w, http.StatusBadRequest, "obstacle id required")
		return
	}
	removed := s.engine.RemoveObstacle(id)
	writeJSON(w, http.StatusOK, map[string]interface{}{"ok": removed})
}

func (s *Server) handleNetwork(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"network": s.tcpMgr.GetNetworkFaults(),
			"ports":   s.tcpMgr.PortStatuses(),
		})
	case http.MethodPost:
		var cfg protocol.NetworkFaultConfig
		if err := json.NewDecoder(r.Body).Decode(&cfg); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		s.tcpMgr.SetNetworkFaults(cfg)
		writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true, "network": s.tcpMgr.GetNetworkFaults()})
	default:
		writeError(w, http.StatusMethodNotAllowed, "GET or POST required")
	}
}

func (s *Server) handleNetworkDisconnect(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}
	var req struct {
		Role protocol.PortRole `json:"role"` // empty = disconnect all ports
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	closed := s.tcpMgr.DisconnectPort(req.Role)
	writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true, "closed_connections": closed})
}

func (s *Server) handleLogs(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"logs": s.tcpMgr.RecentCommands(100),
	})
}

func writeJSON(w http.ResponseWriter, status int, data interface{}) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func withCORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// Keep unused import check happy if mapstore types are referenced directly.
var _ = mapstore.Point2D{}
