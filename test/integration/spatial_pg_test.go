//go:build integration

// Tests real PostgreSQL map_db persistence (site_maps + warehouse_maps) against Docker Postgres:
//
//	$env:DATABASE_URL="postgres://sfp:<password>@localhost:5432/sfp?sslmode=disable"
//	go test -tags integration -v -run TestPGStore ./test/integration/...
package integration

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"smartfactory/internal/spatial"
	"smartfactory/pkg/canonical"
)

func TestPGStoreThreeTierLifecycle(t *testing.T) {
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

	suffix := canonical.NewID()[:6]
	testSite := "IT_SITE_" + suffix
	testWH := "IT_WH_" + suffix
	siteDemo, whDemo := spatial.GenerateDemo(spatial.DemoRequest{
		SiteID: testSite, WarehouseID: testWH, Name: "IT Warehouse v1",
	})

	// Tier 1: SiteMap Draft -> Update -> Publish v1 -> reject edit -> Publish v2 archives v1.
	sd1, err := st.CreateSiteDraft(ctx, siteDemo)
	if err != nil || sd1.Version != 1 || sd1.Status != spatial.StatusDraft {
		t.Fatalf("CreateSiteDraft v1: %+v err=%v", sd1, err)
	}
	sd1.Name = "IT Site v1 Edited"
	sd1, err = st.UpdateSiteDraft(ctx, sd1.ID, sd1)
	if err != nil || sd1.Name != "IT Site v1 Edited" {
		t.Fatalf("UpdateSiteDraft v1: %+v err=%v", sd1, err)
	}
	sp1, err := st.PublishSite(ctx, sd1.ID)
	if err != nil || sp1.Status != spatial.StatusPublished || sp1.PublishedAt == nil {
		t.Fatalf("PublishSite v1: %+v err=%v", sp1, err)
	}
	if _, err := st.UpdateSiteDraft(ctx, sp1.ID, sp1); !errors.Is(err, spatial.ErrNotEditable) {
		t.Fatalf("edit published site err = %v, want ErrNotEditable", err)
	}
	sd2, err := st.CreateSiteDraft(ctx, siteDemo)
	if err != nil || sd2.Version != 2 {
		t.Fatalf("CreateSiteDraft v2: %+v err=%v", sd2, err)
	}
	sp2, err := st.PublishSite(ctx, sd2.ID)
	if err != nil {
		t.Fatalf("PublishSite v2: %v", err)
	}
	oldSite, err := st.GetSite(ctx, sp1.ID)
	if err != nil || oldSite.Status != spatial.StatusArchived {
		t.Fatalf("old site = %+v err=%v, want ARCHIVED", oldSite, err)
	}
	activeSite, err := st.GetActiveSite(ctx, testSite)
	if err != nil || activeSite.ID != sp2.ID {
		t.Fatalf("GetActiveSite = %+v err=%v", activeSite, err)
	}

	// Tier 2 + 3: WarehouseMap Draft -> Update -> Publish v1 -> reject edit -> Publish v2 archives v1.
	wd1, err := st.CreateWarehouseDraft(ctx, whDemo)
	if err != nil || wd1.Version != 1 || wd1.Status != spatial.StatusDraft {
		t.Fatalf("CreateWarehouseDraft v1: %+v err=%v", wd1, err)
	}
	wd1.Name = "IT Warehouse v1 Edited"
	wd1, err = st.UpdateWarehouseDraft(ctx, wd1.ID, wd1)
	if err != nil || wd1.Name != "IT Warehouse v1 Edited" {
		t.Fatalf("UpdateWarehouseDraft v1: %+v err=%v", wd1, err)
	}
	wp1, err := st.PublishWarehouse(ctx, wd1.ID)
	if err != nil || wp1.Status != spatial.StatusPublished || wp1.PublishedAt == nil {
		t.Fatalf("PublishWarehouse v1: %+v err=%v", wp1, err)
	}
	if _, err := st.UpdateWarehouseDraft(ctx, wp1.ID, wp1); !errors.Is(err, spatial.ErrNotEditable) {
		t.Fatalf("edit published warehouse err = %v, want ErrNotEditable", err)
	}
	wd2, err := st.CreateWarehouseDraft(ctx, whDemo)
	if err != nil || wd2.Version != 2 {
		t.Fatalf("CreateWarehouseDraft v2: %+v err=%v", wd2, err)
	}
	wp2, err := st.PublishWarehouse(ctx, wd2.ID)
	if err != nil {
		t.Fatalf("PublishWarehouse v2: %v", err)
	}
	oldWH, err := st.GetWarehouse(ctx, wp1.ID)
	if err != nil || oldWH.Status != spatial.StatusArchived {
		t.Fatalf("old warehouse = %+v err=%v, want ARCHIVED", oldWH, err)
	}
	activeWH, err := st.GetActiveWarehouse(ctx, testWH)
	if err != nil || activeWH.ID != wp2.ID || len(activeWH.Locations) == 0 || len(activeWH.Layers) != 2 {
		t.Fatalf("GetActiveWarehouse = %+v err=%v", activeWH, err)
	}
	list, err := st.ListWarehouses(ctx, testWH)
	if err != nil || len(list) != 2 || list[0].Version != 2 || list[1].Version != 1 {
		t.Fatalf("ListWarehouses = %+v err=%v", list, err)
	}
}
