package s7adapter

import (
	"context"
	"encoding/binary"
	"fmt"
	"log/slog"
	"math"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/otfabric/go-s7comm/server"
	"github.com/otfabric/go-s7comm/wire"

	"plc-simulator/internal/config"
	"plc-simulator/internal/db"
)

// Server exposes DB1 over Siemens S7comm (ISO-on-TCP) and keeps it synchronized with db.Memory.
type Server struct {
	cfg        config.S7Config
	mem        *db.Memory
	srv        *server.Server
	logger     *slog.Logger
	hostWriteM sync.Mutex

	boundAddr     atomic.Value
	lastWriteUnix atomic.Int64
	readOnlyDenies atomic.Int64
}

// New creates an S7 Server adapter backed by db.Memory.
func New(cfg config.S7Config, mem *db.Memory, logger *slog.Logger) (*Server, error) {
	if logger == nil {
		logger = slog.Default()
	}
	a := &Server{
		cfg:    cfg,
		mem:    mem,
		logger: logger,
	}
	a.boundAddr.Store("")

	srv, err := server.New(server.Config{
		Logger: logger,
		OnWrite: func(_ context.Context, it server.Item, _ []byte) byte {
			return a.handleClientWrite(it)
		},
	})
	if err != nil {
		return nil, fmt.Errorf("create s7 server: %w", err)
	}
	if err := srv.RegisterDB(cfg.DBNumber, mem.RawSlice(0, mem.Size()), server.AreaOptions{}); err != nil {
		return nil, fmt.Errorf("register DB%d: %w", cfg.DBNumber, err)
	}
	a.srv = srv
	return a, nil
}

func (a *Server) handleClientWrite(it server.Item) byte {
	if it.Area != server.AreaDB || it.DB != a.cfg.DBNumber {
		return wire.RetCodeAccessFault
	}
	if a.cfg.EnforceReadOnly && it.Start+it.Size > a.mem.GatewayWritableEndByte() {
		a.readOnlyDenies.Add(1)
		a.logger.Warn("blocked S7 client write to read-only DB1 region",
			"client", it.Client.String(),
			"start", it.Start,
			"size", it.Size,
			"bit", it.Bit,
		)
		return wire.RetCodeAccessFault
	}
	a.lastWriteUnix.Store(time.Now().UnixMilli())
	return wire.RetCodeSuccess
}

// Start binds the TCP listener (trying FallbackAddr if primary fails) and serves until ctx is cancelled.
func (a *Server) Start(ctx context.Context) (string, error) {
	var lc net.ListenConfig
	ln, err := lc.Listen(ctx, "tcp", a.cfg.ListenAddr)
	if err != nil && a.cfg.FallbackAddr != "" && a.cfg.FallbackAddr != a.cfg.ListenAddr {
		a.logger.Warn("failed to bind primary S7 address, falling back",
			"primary", a.cfg.ListenAddr,
			"fallback", a.cfg.FallbackAddr,
			"error", err,
		)
		ln, err = lc.Listen(ctx, "tcp", a.cfg.FallbackAddr)
	}
	if err != nil {
		return "", fmt.Errorf("listen S7 (%s): %w", a.cfg.ListenAddr, err)
	}

	addr := ln.Addr().String()
	a.boundAddr.Store(addr)

	go func() {
		if err := a.srv.Serve(ctx, &cotpCompatListener{Listener: ln}); err != nil && err != server.ErrServerClosed && ctx.Err() == nil {
			a.logger.Error("S7 server stopped unexpectedly", "error", err)
		}
	}()
	return addr, nil
}

// Close shuts down the S7 server and closes active connections.
func (a *Server) Close() error {
	return a.srv.Close()
}

// BoundAddr returns the active TCP listen address (empty before Start).
func (a *Server) BoundAddr() string {
	v, _ := a.boundAddr.Load().(string)
	return v
}

// ReadOnlyDeniedCount returns how many unauthorized client writes to RO DB1 bytes were rejected.
func (a *Server) ReadOnlyDeniedCount() int64 {
	return a.readOnlyDenies.Load()
}

// PullGatewayInputs copies Group I writable bytes (0..GatewayWritableEndByte) from the S7 server into db.Memory.
func (a *Server) PullGatewayInputs() error {
	end := a.mem.GatewayWritableEndByte()
	if end <= 0 {
		return nil
	}
	raw, err := a.srv.Read(server.AreaDB, a.cfg.DBNumber, 0, end)
	if err != nil {
		return err
	}
	a.mem.ApplyRange(0, raw)
	return nil
}

// PushPLCOutputs publishes PLC-owned bytes (GatewayWritableEndByte..Size) from db.Memory to the S7 server.
func (a *Server) PushPLCOutputs() error {
	start := a.mem.GatewayWritableEndByte()
	total := a.mem.Size()
	if start >= total {
		return nil
	}
	slice := a.mem.RawSlice(start, total)
	return a.srv.Write(server.AreaDB, a.cfg.DBNumber, start, slice)
}

// PushAll overwrites the entire DB inside the S7 server with current db.Memory contents (used on reset).
func (a *Server) PushAll() error {
	slice := a.mem.RawSlice(0, a.mem.Size())
	return a.srv.Write(server.AreaDB, a.cfg.DBNumber, 0, slice)
}

// WriteSignalFromHost applies a host-initiated change (from Web UI or Scenario) to both db.Memory and S7 server memory.
func (a *Server) WriteSignalFromHost(nameOrID string, value any) error {
	sig, ok := a.mem.Lookup(nameOrID)
	if !ok {
		return fmt.Errorf("unknown signal %q", nameOrID)
	}

	a.hostWriteM.Lock()
	defer a.hostWriteM.Unlock()

	if err := a.mem.SetValue(sig.ID, value); err != nil {
		return err
	}

	// If this belongs to Group I (gateway writable region), mirror immediately to srv memory
	// so PullGatewayInputs on the next tick does not overwrite the host action.
	if sig.ByteOffset < a.mem.GatewayWritableEndByte() {
		span := byteSpan(sig.DataType)
		if sig.DataType == "Bool" {
			cur, err := a.srv.Read(server.AreaDB, a.cfg.DBNumber, sig.ByteOffset, 1)
			if err != nil {
				return err
			}
			bVal := a.mem.GetBool(sig.ID)
			mask := byte(1 << sig.BitOffset)
			if bVal {
				cur[0] |= mask
			} else {
				cur[0] &^= mask
			}
			return a.srv.Write(server.AreaDB, a.cfg.DBNumber, sig.ByteOffset, cur)
		}
		buf := make([]byte, span)
		switch sig.DataType {
		case "Int":
			binary.BigEndian.PutUint16(buf, uint16(a.mem.GetInt(sig.ID)))
		case "Word":
			binary.BigEndian.PutUint16(buf, a.mem.GetWord(sig.ID))
		case "DInt":
			binary.BigEndian.PutUint32(buf, uint32(a.mem.GetDInt(sig.ID)))
		case "Real":
			binary.BigEndian.PutUint32(buf, math.Float32bits(a.mem.GetReal(sig.ID)))
		}
		return a.srv.Write(server.AreaDB, a.cfg.DBNumber, sig.ByteOffset, buf)
	}
	return nil
}

func byteSpan(dt string) int {
	switch dt {
	case "Bool":
		return 1
	case "Int", "Word":
		return 2
	case "DInt", "Real":
		return 4
	default:
		return 0
	}
}
