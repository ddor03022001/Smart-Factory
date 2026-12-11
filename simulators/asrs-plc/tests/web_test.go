package tests

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"plc-simulator/internal/app"
	"plc-simulator/internal/web"
)

func TestWebDashboardAndControlAPI(t *testing.T) {
	cfgDir := filepath.Join("..", "config")
	rt, err := app.NewRuntime(cfgDir, "127.0.0.1:0", slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if _, err := rt.Start(ctx); err != nil {
		t.Fatalf("rt.Start: %v", err)
	}
	defer rt.Close()

	srv := web.NewServer(rt, "127.0.0.1:0", slog.New(slog.DiscardHandler))
	addr, err := srv.Start(ctx)
	if err != nil {
		t.Fatalf("web Start: %v", err)
	}
	defer func() {
		shutCtx, shutCancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer shutCancel()
		_ = srv.Close(shutCtx)
	}()

	base := "http://" + addr

	// 1. Index HTML serves embedded UI.
	resp, err := http.Get(base + "/")
	if err != nil {
		t.Fatalf("GET /: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), "PLC SIMULATOR") || !strings.Contains(string(body), "snap.readonly_denies") {
		t.Fatalf("unexpected GET / response: status=%d", resp.StatusCode)
	}

	// 2. Snapshot returns 69 signals.
	resp, err = http.Get(base + "/api/snapshot")
	if err != nil {
		t.Fatalf("GET /api/snapshot: %v", err)
	}
	var snap app.FullSnapshot
	if err := json.NewDecoder(resp.Body).Decode(&snap); err != nil {
		_ = resp.Body.Close()
		t.Fatalf("decode snapshot: %v", err)
	}
	_ = resp.Body.Close()
	if len(snap.Signals) != 69 {
		t.Fatalf("expected 69 signals in snapshot, got %d", len(snap.Signals))
	}

	// 3. Scenarios list returns all 13 presets.
	resp, err = http.Get(base + "/api/scenarios")
	if err != nil {
		t.Fatalf("GET /api/scenarios: %v", err)
	}
	var list []map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&list); err != nil {
		_ = resp.Body.Close()
		t.Fatalf("decode scenarios: %v", err)
	}
	_ = resp.Body.Close()
	if len(list) != 13 {
		t.Fatalf("expected 13 scenarios, got %d", len(list))
	}

	// 4. Error bit injection triggers FAULTED, and ResetError restores IDLE ready state.
	errResp, err := http.Post(base+"/api/fault/error", "application/json", strings.NewReader(`{"word":"error_w1","bit":0,"on":true}`))
	if err != nil || errResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/fault/error failed: %v", err)
	}
	_ = errResp.Body.Close()
	time.Sleep(120 * time.Millisecond)
	if got := rt.Status().Phase; got != "FAULTED" {
		t.Fatalf("expected FAULTED phase after error bit 0, got %s", got)
	}

	resetResp, err := http.Post(base+"/api/fault/reset", "application/json", strings.NewReader(`{}`))
	if err != nil || resetResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/fault/reset failed: %v", err)
	}
	_ = resetResp.Body.Close()
	if got := rt.Status().Phase; got != "IDLE" {
		t.Fatalf("expected IDLE phase after reset, got %s", got)
	}
}
