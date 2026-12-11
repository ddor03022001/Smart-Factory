package tests

import (
	"context"
	"encoding/binary"
	"log/slog"
	"math"
	"path/filepath"
	"testing"
	"time"

	"github.com/robinson/gos7"

	"plc-simulator/internal/app"
)

func TestGos7ClientCommunicatesWithSimulatorDB1(t *testing.T) {
	cfgDir := filepath.Join("..", "config")
	rt, err := app.NewRuntime(cfgDir, "127.0.0.1:0", slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	rt.SetTimeScale(6.0)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	boundAddr, err := rt.Start(ctx)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer rt.Close()

	handler := gos7.NewTCPClientHandler(boundAddr, 0, 1)
	handler.Timeout = 3 * time.Second
	if err := handler.Connect(); err != nil {
		t.Fatalf("gos7 Connect(%s) failed: %v", boundAddr, err)
	}
	defer handler.Close()

	client := gos7.NewClient(handler)

	// 1. Read entire DB999 (300 bytes) and verify Group III geometry + Group IV power values.
	buf := make([]byte, 300)
	if err := client.AGReadDB(999, 0, len(buf), buf); err != nil {
		t.Fatalf("AGReadDB failed: %v", err)
	}
	numRow := int16(binary.BigEndian.Uint16(buf[30:32]))
	numLevel := int16(binary.BigEndian.Uint16(buf[32:34]))
	outfeedY := int32(binary.BigEndian.Uint32(buf[38:42]))
	if numRow != 6 || numLevel != 12 || outfeedY != 10000 {
		t.Fatalf("unexpected DB999 Group III values: rows=%d levels=%d outfeedY=%d", numRow, numLevel, outfeedY)
	}
	vL1N := math.Float32frombits(binary.BigEndian.Uint32(buf[242:246]))
	if vL1N < 200 || vL1N > 250 {
		t.Fatalf("unexpected DB999 Group IV Voltage_L1_N = %v", vL1N)
	}

	// 2. Verify Gateway write to Read-Only area (Byte 30 = Number_Row) is refused by S7 server.
	roWrite := []byte{0x00, 0x63}
	if err := client.AGWriteDB(999, 30, 2, roWrite); err == nil {
		t.Fatalf("expected error writing to read-only DB999 byte 30")
	}
	if rt.S7.ReadOnlyDeniedCount() == 0 {
		t.Fatalf("expected ReadOnlyDeniedCount > 0 after blocked RO write")
	}

	// 3. Write inbound coordinates [2, 1, 2] + StorageIn_Request=1 + Clock Send PLC echo via S7 WriteDB.
	gwBuf := make([]byte, 16)
	gwBuf[0] = (1 << 0) | (1 << 1) // Clock Send PLC (0.0) + StorageIn_Request (0.1)
	binary.BigEndian.PutUint16(gwBuf[2:4], 2) // StorageIn_Row
	binary.BigEndian.PutUint16(gwBuf[4:6], 1) // StorageIn_Rack
	binary.BigEndian.PutUint16(gwBuf[6:8], 2) // StorageIn_Level
	if err := client.AGWriteDB(999, 0, len(gwBuf), gwBuf); err != nil {
		t.Fatalf("AGWriteDB Group I failed: %v", err)
	}

	// 4. Poll DB999 over S7 protocol, mirroring Clock 1Hz -> Clock Send PLC, until StorageIn_Done == 1.
	ackSeen := false
	doneSeen := false
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if err := client.AGReadDB(999, 16, 12, buf[16:28]); err != nil {
			t.Fatalf("AGReadDB Group II failed: %v", err)
		}
		b16 := buf[16]
		b18 := buf[18]
		clk1Hz := (b16 & (1 << 0)) != 0
		inAck := (b18 & (1 << 0)) != 0
		inDone := (b18 & (1 << 2)) != 0

		// Echo Clock 1Hz and clear StorageIn_Request once Ack is observed.
		var byte0 byte
		if clk1Hz {
			byte0 |= 1 << 0
		}
		if inAck {
			ackSeen = true
		} else if !ackSeen {
			byte0 |= 1 << 1
		}
		_ = client.AGWriteDB(999, 0, 1, []byte{byte0})

		if inDone {
			doneSeen = true
			break
		}
		time.Sleep(40 * time.Millisecond)
	}

	if !ackSeen {
		t.Fatalf("never observed StorageIn_Request_Ack=1 over S7")
	}
	if !doneSeen {
		t.Fatalf("never observed StorageIn_Done=1 over S7")
	}
}
