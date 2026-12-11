package tests

import (
	"context"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"plc-simulator/internal/app"
)

func TestAllPresetScenariosPass(t *testing.T) {
	cfgDir := filepath.Join("..", "config")
	rt, err := app.NewRuntime(cfgDir, "127.0.0.1:0", slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatalf("NewRuntime failed: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if _, err := rt.Start(ctx); err != nil {
		t.Fatalf("rt.Start failed: %v", err)
	}
	defer rt.Close()

	scenarios, err := rt.Runner.ListScenarios()
	if err != nil {
		t.Fatalf("ListScenarios failed: %v", err)
	}
	if len(scenarios) < 13 {
		t.Fatalf("expected at least 13 scenarios, found %d", len(scenarios))
	}

	for _, sc := range scenarios {
		t.Run(sc.ID, func(t *testing.T) {
			runCtx, runCancel := context.WithTimeout(ctx, 45*time.Second)
			defer runCancel()
			if err := rt.Runner.RunSync(runCtx, sc); err != nil {
				t.Fatalf("scenario %s failed: %v (phase=%s)", sc.ID, err, rt.Status().Phase)
			}
		})
	}
}
