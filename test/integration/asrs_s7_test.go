//go:build integration

// Tests the real S7 DB999 client and AS/RS adapter against a running plc-simulator:
//
//	cd simulators/asrs-plc && go run ./cmd/plcsim -s7-addr :1102 -web-addr :8090
//	go test -tags integration -v -run TestASRS ./test/integration/...
package integration

import (
	"context"
	"os"
	"strconv"
	"testing"
	"time"

	"smartfactory/internal/adapters/asrs"
	"smartfactory/pkg/canonical"
	"smartfactory/test/testutil"
)

func plcEndpoint() (string, int) {
	host := os.Getenv("PLC_HOST")
	if host == "" {
		host = "127.0.0.1"
	}
	port := 1102
	if p, err := strconv.Atoi(os.Getenv("PLC_PORT")); err == nil && p > 0 {
		port = p
	}
	return host, port
}

func TestASRSS7InboundAndCancel(t *testing.T) {
	host, port := plcEndpoint()
	s7, err := asrs.NewS7Client(asrs.S7Config{
		Host: host, Port: port, Rack: 0, Slot: 1, DBNumber: 999, Timeout: 2 * time.Second,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := s7.Connect(ctx); err != nil {
		t.Skipf("S7 PLC simulator %s:%d not reachable: %v", host, port, err)
	}
	defer s7.Close()

	ref := canonical.DeviceRef{Site: "SITE01", Zone: "ZONE_A", Class: "asrs", ID: "GANTRY_001"}
	adapter, err := asrs.NewAdapter(asrs.Config{Ref: ref, PollInterval: 50 * time.Millisecond}, s7, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := adapter.Connect(ctx); err != nil {
		t.Fatal(err)
	}

	testutil.Eventually(t, 2*time.Second, func() bool {
		return adapter.Snapshot().Status == canonical.StatusIdle
	}, "AS/RS adapter reaches IDLE with Clock 1Hz alive")

	if err := adapter.Execute(ctx, canonical.Command{
		CommandID: canonical.NewID(), DeviceID: ref.ID, Type: canonical.CmdInbound,
		Params: map[string]any{"row": 1, "rack": 1, "level": 1},
	}); err != nil {
		t.Fatalf("INBOUND failed: %v", err)
	}

	testutil.Eventually(t, 3*time.Second, func() bool {
		s := adapter.Snapshot()
		return s.Status == canonical.StatusBusy || s.YMM > 0 || s.ZMM > 0
	}, "PLC starts moving for INBOUND job")

	if err := adapter.Execute(ctx, canonical.Command{
		CommandID: canonical.NewID(), DeviceID: ref.ID, Type: canonical.CmdCancel,
	}); err != nil {
		t.Fatalf("CANCEL failed: %v", err)
	}
}
