//go:build integration

// Tests real PostgreSQL map_db persistence against the running Docker Timescale/Postgres container:
//
//	$env:DATABASE_URL="postgres://sfp:<password>@localhost:5432/sfp?sslmode=disable"
//	go test -tags integration -v -run TestPGStore ./test/integration/...
package integration

import (
	"context"
	"os"
	"testing"
	"time"

	"smartfactory/internal/spatial"
	"smartfactory/pkg/canonical"
)

func TestPGStoreMapLifecycle(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL not set; skipping PostgreSQL map_db integration test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	st, err := spatial.OpenPGStore(ctx, dsn)
	if err != nil {
		t.Skipf("PostgreSQL not reachable: %v", err)
	}
	defer st.Close()

	testSite := "IT_" + canonical.NewID()[:6]
	d1, err := st.CreateDraft(ctx, spatial.GenerateWarehouseMap(spatial.GenerateRequest{Site: testSite, Name: "IT v1"}))
	if err != nil {
		t.Fatalf("CreateDraft v1: %v", err)
	}
	p1, err := st.Publish(ctx, d1.ID)
	if err != nil || p1.Status != spatial.StatusPublished {
		t.Fatalf("Publish v1: %+v err=%v", p1, err)
	}

	d2, err := st.CreateDraft(ctx, spatial.GenerateWarehouseMap(spatial.GenerateRequest{Site: testSite, Name: "IT v2"}))
	if err != nil {
		t.Fatalf("CreateDraft v2: %v", err)
	}
	if _, err := st.Publish(ctx, d2.ID); err != nil {
		t.Fatalf("Publish v2: %v", err)
	}
	if _, err := st.Rollback(ctx, p1.ID); err != nil {
		t.Fatalf("Rollback v1: %v", err)
	}

	active, err := st.GetActive(ctx, testSite)
	if err != nil || active.ID != p1.ID || len(active.Nodes) == 0 {
		t.Fatalf("GetActive after rollback = %+v err=%v", active, err)
	}
}
