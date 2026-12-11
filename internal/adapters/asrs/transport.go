package asrs

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/robinson/gos7"
)

// Transport abstracts the Siemens S7 DB999 link so tests can substitute an in-memory PLC.
type Transport interface {
	Connect(ctx context.Context) error
	IsConnected() bool
	ReadSnapshot() (Snapshot, error)
	WriteGroupI(mutate func(g *GroupI)) error
	Close() error
}

// S7Config configures one Siemens S7comm (ISO-on-TCP) connection.
type S7Config struct {
	Host     string
	Port     int
	Rack     int
	Slot     int
	DBNumber int
	Timeout  time.Duration
}

// S7Client implements Transport over S7comm using robinson/gos7.
type S7Client struct {
	cfg S7Config
	log *slog.Logger

	mu        sync.Mutex
	handler   *gos7.TCPClientHandler
	client    gos7.Client
	connected bool
	groupI    GroupI
}

// NewS7Client validates cfg and builds an S7 DB999 client.
func NewS7Client(cfg S7Config, log *slog.Logger) (*S7Client, error) {
	if cfg.Host == "" || cfg.Port <= 0 || cfg.DBNumber <= 0 {
		return nil, fmt.Errorf("asrs: host, port and dbNumber are required")
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 3 * time.Second
	}
	if log == nil {
		log = slog.Default()
	}
	return &S7Client{cfg: cfg, log: log}, nil
}

func (s *S7Client) endpoint() string { return fmt.Sprintf("%s:%d", s.cfg.Host, s.cfg.Port) }

// IsConnected reports whether the S7 TCP link is currently up.
func (s *S7Client) IsConnected() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.connected
}

// Connect opens the S7 session and seeds cached Group I bits from the PLC.
func (s *S7Client) Connect(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.connected && s.handler != nil {
		return nil
	}
	s.closeLocked()

	h := gos7.NewTCPClientHandler(s.endpoint(), s.cfg.Rack, s.cfg.Slot)
	h.Timeout = s.cfg.Timeout
	h.IdleTimeout = 60 * time.Second
	if err := h.ConnectContext(ctx); err != nil {
		return fmt.Errorf("asrs: connect S7 %s: %w", s.endpoint(), err)
	}
	s.handler = h
	s.client = gos7.NewClient(h)
	s.connected = true

	buf := make([]byte, DBSize)
	if err := s.client.AGReadDB(s.cfg.DBNumber, 0, len(buf), buf); err == nil {
		if snap, err := DecodeDB999(buf); err == nil {
			s.groupI = snap.GroupI
		}
	}
	s.log.Info("connected to PLC S7", "endpoint", s.endpoint(), "db", s.cfg.DBNumber)
	return nil
}

// ReadSnapshot performs one batch read of DB999 bytes 0..299.
func (s *S7Client) ReadSnapshot() (Snapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.connected || s.client == nil {
		return Snapshot{}, fmt.Errorf("asrs: PLC not connected")
	}
	buf := make([]byte, DBSize)
	if err := s.client.AGReadDB(s.cfg.DBNumber, 0, len(buf), buf); err != nil {
		s.disconnectLocked(err)
		return Snapshot{}, fmt.Errorf("asrs: read DB%d: %w", s.cfg.DBNumber, err)
	}
	return DecodeDB999(buf)
}

// WriteGroupI mutates the cached Group I header and writes it to DB999.
// On a rising Inbound/Outbound trigger, coordinates (bytes 2..15) are written
// before the command bits (bytes 0..1) so the PLC never latches stale coordinates.
func (s *S7Client) WriteGroupI(mutate func(g *GroupI)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.connected || s.client == nil {
		return fmt.Errorf("asrs: PLC not connected")
	}
	prev := s.groupI
	mutate(&s.groupI)
	payload := EncodeGroupI(s.groupI)

	risingCmd := (!prev.StorageInRequest && s.groupI.StorageInRequest) ||
		(!prev.StorageOutRequest && s.groupI.StorageOutRequest)
	if risingCmd {
		if err := s.client.AGWriteDB(s.cfg.DBNumber, 2, len(payload)-2, payload[2:]); err != nil {
			s.groupI = prev
			s.disconnectLocked(err)
			return fmt.Errorf("asrs: write coords DB%d: %w", s.cfg.DBNumber, err)
		}
		if err := s.client.AGWriteDB(s.cfg.DBNumber, 0, 2, payload[0:2]); err != nil {
			s.groupI = prev
			s.disconnectLocked(err)
			return fmt.Errorf("asrs: write cmd bits DB%d: %w", s.cfg.DBNumber, err)
		}
		return nil
	}
	if err := s.client.AGWriteDB(s.cfg.DBNumber, 0, len(payload), payload); err != nil {
		s.groupI = prev
		s.disconnectLocked(err)
		return fmt.Errorf("asrs: write GroupI DB%d: %w", s.cfg.DBNumber, err)
	}
	return nil
}

// Close closes the underlying S7 TCP session.
func (s *S7Client) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closeLocked()
}

func (s *S7Client) disconnectLocked(err error) {
	if s.connected {
		s.log.Warn("PLC S7 connection lost", "endpoint", s.endpoint(), "err", err)
	}
	_ = s.closeLocked()
}

func (s *S7Client) closeLocked() error {
	s.connected = false
	if s.handler == nil {
		return nil
	}
	err := s.handler.Close()
	s.handler, s.client = nil, nil
	return err
}
