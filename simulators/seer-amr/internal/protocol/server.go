package protocol

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"math/rand"
	"net"
	"strconv"
	"sync"
	"time"
)

// RequestContext carries metadata for an incoming SEER TCP request.
type RequestContext struct {
	Role       PortRole
	RemoteAddr string
	RemoteIP   string
	Seq        uint16
	ReqID      uint16
	Body       []byte
}

// HandlerFunc processes a SEER request and returns (resID, responseBody, error).
type HandlerFunc func(req *RequestContext) (uint16, []byte, error)

// CommandLogEntry records a processed command for observability in the Admin UI.
type CommandLogEntry struct {
	Timestamp  int64    `json:"timestamp"`
	Role       PortRole `json:"role"`
	RemoteAddr string   `json:"remote_addr"`
	ReqID      uint16   `json:"req_id"`
	ResID      uint16   `json:"res_id"`
	Name       string   `json:"name"`
	Seq        uint16   `json:"seq"`
	ReqBytes   int      `json:"req_bytes"`
	ResBytes   int      `json:"res_bytes"`
	DurationMs float64  `json:"duration_ms"`
	Dropped    bool     `json:"dropped,omitempty"`
}

// NetworkFaultConfig controls synthetic network faults for testing resilience.
type NetworkFaultConfig struct {
	LatencyMs    int              `json:"latency_ms"`
	DropRate     float64          `json:"drop_rate"` // [0.0, 1.0]
	BlockedPorts map[PortRole]bool `json:"blocked_ports"`
}

// PortSpec defines one TCP listener endpoint.
type PortSpec struct {
	Role PortRole
	Port int
}

// PortInfo describes live listener status for the Admin API.
type PortInfo struct {
	Role        PortRole `json:"role"`
	Port        int      `json:"port"`
	Connections int      `json:"connections"`
	Blocked     bool     `json:"blocked"`
}

// ServerManager manages all 5 SEER TCP port listeners and fault injection.
type ServerManager struct {
	bindAddr string
	specs    []PortSpec
	handler  HandlerFunc

	mu          sync.RWMutex
	listeners   map[PortRole]net.Listener
	boundPorts  map[PortRole]int
	conns       map[PortRole]map[net.Conn]struct{}
	lastPeerIP  string
	faults      NetworkFaultConfig
	logRing     []CommandLogEntry
	logCapacity int
	rng         *rand.Rand
	stopOnce    sync.Once
	stopCh      chan struct{}
}

// NewServerManager creates a multi-port SEER TCP server.
func NewServerManager(bindAddr string, specs []PortSpec, handler HandlerFunc) *ServerManager {
	return &ServerManager{
		bindAddr:    bindAddr,
		specs:       specs,
		handler:     handler,
		listeners:   make(map[PortRole]net.Listener),
		boundPorts:  make(map[PortRole]int),
		conns:       make(map[PortRole]map[net.Conn]struct{}),
		faults:      NetworkFaultConfig{BlockedPorts: make(map[PortRole]bool)},
		logRing:     make([]CommandLogEntry, 0, 200),
		logCapacity: 200,
		rng:         rand.New(rand.NewSource(time.Now().UnixNano())),
		stopCh:      make(chan struct{}),
	}
}

// Start binds all configured TCP ports and begins accepting connections.
func (m *ServerManager) Start(ctx context.Context) error {
	for _, spec := range m.specs {
		addr := net.JoinHostPort(m.bindAddr, strconv.Itoa(spec.Port))
		ln, err := net.Listen("tcp", addr)
		if err != nil {
			m.Stop()
			return fmt.Errorf("listen %s (%s): %w", spec.Role, addr, err)
		}
		tcpAddr := ln.Addr().(*net.TCPAddr)
		m.mu.Lock()
		m.listeners[spec.Role] = ln
		m.boundPorts[spec.Role] = tcpAddr.Port
		m.conns[spec.Role] = make(map[net.Conn]struct{})
		m.mu.Unlock()

		log.Printf("[TCP] Listening %-10s on %s", spec.Role, ln.Addr().String())
		go m.acceptLoop(ctx, spec.Role, ln)
	}

	go func() {
		select {
		case <-ctx.Done():
			m.Stop()
		case <-m.stopCh:
		}
	}()
	return nil
}

// Stop shuts down all listeners and active TCP connections.
func (m *ServerManager) Stop() {
	m.stopOnce.Do(func() {
		close(m.stopCh)
		m.mu.Lock()
		defer m.mu.Unlock()
		for _, ln := range m.listeners {
			_ = ln.Close()
		}
		for _, connMap := range m.conns {
			for c := range connMap {
				_ = c.Close()
			}
		}
	})
}

// BoundPort returns the actual TCP port bound for a role (useful when Port=0 in tests).
func (m *ServerManager) BoundPort(role PortRole) int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.boundPorts[role]
}

// LastPeerIP returns the most recent client IP connected over TCP (used for auto UDP SLAM).
func (m *ServerManager) LastPeerIP() string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.lastPeerIP
}

// SetNetworkFaults updates latency, packet drop rate, and blocked port flags.
func (m *ServerManager) SetNetworkFaults(cfg NetworkFaultConfig) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if cfg.LatencyMs < 0 {
		cfg.LatencyMs = 0
	}
	if cfg.DropRate < 0 {
		cfg.DropRate = 0
	}
	if cfg.DropRate > 1 {
		cfg.DropRate = 1
	}
	if cfg.BlockedPorts == nil {
		cfg.BlockedPorts = make(map[PortRole]bool)
	}
	m.faults = cfg
}

// GetNetworkFaults returns a copy of current network fault settings.
func (m *ServerManager) GetNetworkFaults() NetworkFaultConfig {
	m.mu.RLock()
	defer m.mu.RUnlock()
	blocked := make(map[PortRole]bool, len(m.faults.BlockedPorts))
	for k, v := range m.faults.BlockedPorts {
		blocked[k] = v
	}
	return NetworkFaultConfig{
		LatencyMs:    m.faults.LatencyMs,
		DropRate:     m.faults.DropRate,
		BlockedPorts: blocked,
	}
}

// DisconnectPort forcefully closes all active TCP connections on a specific role (or all if role == "").
func (m *ServerManager) DisconnectPort(role PortRole) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	closed := 0
	for r, connMap := range m.conns {
		if role != "" && r != role {
			continue
		}
		for c := range connMap {
			_ = c.Close()
			closed++
		}
	}
	return closed
}

// PortStatuses returns live connection counts and status for all ports.
func (m *ServerManager) PortStatuses() []PortInfo {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]PortInfo, 0, len(m.specs))
	for _, spec := range m.specs {
		out = append(out, PortInfo{
			Role:        spec.Role,
			Port:        m.boundPorts[spec.Role],
			Connections: len(m.conns[spec.Role]),
			Blocked:     m.faults.BlockedPorts[spec.Role],
		})
	}
	return out
}

// RecentCommands returns the latest N command logs (newest last).
func (m *ServerManager) RecentCommands(limit int) []CommandLogEntry {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if limit <= 0 || limit >= len(m.logRing) {
		cp := make([]CommandLogEntry, len(m.logRing))
		copy(cp, m.logRing)
		return cp
	}
	start := len(m.logRing) - limit
	cp := make([]CommandLogEntry, limit)
	copy(cp, m.logRing[start:])
	return cp
}

func (m *ServerManager) acceptLoop(ctx context.Context, role PortRole, ln net.Listener) {
	for {
		conn, err := ln.Accept()
		if err != nil {
			select {
			case <-m.stopCh:
				return
			case <-ctx.Done():
				return
			default:
				if errors.Is(err, net.ErrClosed) {
					return
				}
				log.Printf("[TCP %s] Accept error: %v", role, err)
				continue
			}
		}

		if tcpConn, ok := conn.(*net.TCPConn); ok {
			_ = tcpConn.SetKeepAlive(true)
			_ = tcpConn.SetKeepAlivePeriod(30 * time.Second)
			_ = tcpConn.SetNoDelay(true)
		}

		// If port is fault-blocked, reject immediately
		m.mu.RLock()
		isBlocked := m.faults.BlockedPorts[role]
		m.mu.RUnlock()
		if isBlocked {
			_ = conn.Close()
			continue
		}

		host, _, _ := net.SplitHostPort(conn.RemoteAddr().String())
		m.mu.Lock()
		m.conns[role][conn] = struct{}{}
		if host != "" {
			m.lastPeerIP = host
		}
		m.mu.Unlock()

		log.Printf("[TCP %s] Client connected: %s", role, conn.RemoteAddr().String())
		go m.handleConn(role, conn, host)
	}
}

func (m *ServerManager) handleConn(role PortRole, conn net.Conn, remoteIP string) {
	defer func() {
		m.mu.Lock()
		delete(m.conns[role], conn)
		m.mu.Unlock()
		_ = conn.Close()
		log.Printf("[TCP %s] Client disconnected: %s", role, conn.RemoteAddr().String())
	}()

	var writeMu sync.Mutex

	for {
		frame, err := ReadFrame(conn)
		if err != nil {
			if !errors.Is(err, io.EOF) && !errors.Is(err, net.ErrClosed) {
				select {
				case <-m.stopCh:
				default:
					log.Printf("[TCP %s] Read error (%s): %v", role, conn.RemoteAddr(), err)
				}
			}
			return
		}

		start := time.Now()
		m.mu.Lock()
		latency := m.faults.LatencyMs
		dropRate := m.faults.DropRate
		blocked := m.faults.BlockedPorts[role]
		shouldDrop := dropRate > 0 && m.rng.Float64() < dropRate
		m.mu.Unlock()

		if blocked {
			return
		}
		if latency > 0 {
			select {
			case <-time.After(time.Duration(latency) * time.Millisecond):
			case <-m.stopCh:
				return
			}
		}

		if shouldDrop {
			m.recordLog(CommandLogEntry{
				Timestamp:  time.Now().UnixMilli(),
				Role:       role,
				RemoteAddr: conn.RemoteAddr().String(),
				ReqID:      frame.MsgType,
				ResID:      ResponseID(frame.MsgType),
				Name:       CommandName(frame.MsgType, role),
				Seq:        frame.Seq,
				ReqBytes:   len(frame.Body),
				DurationMs: float64(time.Since(start).Microseconds()) / 1000.0,
				Dropped:    true,
			})
			continue
		}

		req := &RequestContext{
			Role:       role,
			RemoteAddr: conn.RemoteAddr().String(),
			RemoteIP:   remoteIP,
			Seq:        frame.Seq,
			ReqID:      frame.MsgType,
			Body:       frame.Body,
		}

		resID, resBody, hErr := m.handler(req)
		if hErr != nil {
			log.Printf("[TCP %s] Handler error for ReqID=%d: %v", role, frame.MsgType, hErr)
			continue
		}

		writeMu.Lock()
		_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
		wErr := WriteFrame(conn, resID, frame.Seq, resBody)
		_ = conn.SetWriteDeadline(time.Time{})
		writeMu.Unlock()
		if wErr != nil {
			log.Printf("[TCP %s] Write error (%s): %v", role, conn.RemoteAddr(), wErr)
			return
		}

		// Skip noisy 10Hz polling logs if desired? Keep non-trivial or sample; keeping all in ring buffer (cap 200) is fast and useful.
		if !isHighFreqPolling(frame.MsgType) || len(m.logRing) < 20 {
			m.recordLog(CommandLogEntry{
				Timestamp:  time.Now().UnixMilli(),
				Role:       role,
				RemoteAddr: conn.RemoteAddr().String(),
				ReqID:      frame.MsgType,
				ResID:      resID,
				Name:       CommandName(frame.MsgType, role),
				Seq:        frame.Seq,
				ReqBytes:   len(frame.Body),
				ResBytes:   len(resBody),
				DurationMs: float64(time.Since(start).Microseconds()) / 1000.0,
			})
		}
	}
}

func isHighFreqPolling(reqID uint16) bool {
	switch reqID {
	case ReqLocation, ReqSpeed, ReqBlock, ReqEmergency, ReqLocalization, ReqNavigationStatus, ReqQueryRobotAlarmStatus, ReqRobotStatusAll1, ReqRobotStatusAll2, ReqLaser:
		return true
	default:
		return false
	}
}

func (m *ServerManager) recordLog(entry CommandLogEntry) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.logRing) >= m.logCapacity {
		copy(m.logRing, m.logRing[1:])
		m.logRing[len(m.logRing)-1] = entry
	} else {
		m.logRing = append(m.logRing, entry)
	}
}
