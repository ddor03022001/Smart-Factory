package spatial

import (
	"context"
	"errors"
	"testing"
)

func TestMemStoreSiteAndWarehouseLifecycle(t *testing.T) {
	ctx := context.Background()
	st := NewMemStore()
	siteDemo, whDemo := GenerateDemo(DemoRequest{SiteID: "S1", WarehouseID: "WH_01"})

	if _, err := st.GetActiveSite(ctx, "S1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("initial active site err = %v, want ErrNotFound", err)
	}
	if _, err := st.GetActiveWarehouse(ctx, "WH_01"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("initial active warehouse err = %v, want ErrNotFound", err)
	}

	// SiteMap lifecycle: Draft v1 -> Update -> Publish v1 -> reject edit -> Publish v2 archives v1.
	sd1, err := st.CreateSiteDraft(ctx, siteDemo)
	if err != nil || sd1.Version != 1 || sd1.Status != StatusDraft {
		t.Fatalf("CreateSiteDraft = %+v err=%v", sd1, err)
	}
	sd1.Name = "Site Renamed"
	sd1, err = st.UpdateSiteDraft(ctx, sd1.ID, sd1)
	if err != nil || sd1.Name != "Site Renamed" {
		t.Fatalf("UpdateSiteDraft = %+v err=%v", sd1, err)
	}
	sp1, err := st.PublishSite(ctx, sd1.ID)
	if err != nil || sp1.Status != StatusPublished || sp1.PublishedAt == nil {
		t.Fatalf("PublishSite v1 = %+v err=%v", sp1, err)
	}
	if _, err := st.UpdateSiteDraft(ctx, sp1.ID, sp1); !errors.Is(err, ErrNotEditable) {
		t.Fatalf("edit published site err = %v, want ErrNotEditable", err)
	}
	sd2, _ := st.CreateSiteDraft(ctx, siteDemo)
	if _, err := st.PublishSite(ctx, sd2.ID); err != nil {
		t.Fatalf("PublishSite v2: %v", err)
	}
	oldSite, _ := st.GetSite(ctx, sp1.ID)
	if oldSite.Status != StatusArchived {
		t.Fatalf("old site status = %s, want ARCHIVED", oldSite.Status)
	}
	if _, err := st.PublishSite(ctx, sp1.ID); !errors.Is(err, ErrNotEditable) {
		t.Fatalf("publish archived site err = %v, want ErrNotEditable", err)
	}
	siteList, _ := st.ListSites(ctx, "S1")
	if len(siteList) != 2 || siteList[0].Version != 2 || siteList[1].Version != 1 {
		t.Fatalf("site list order = %+v", siteList)
	}

	// WarehouseMap lifecycle (globally-unique warehouseId, no site param).
	wd1, err := st.CreateWarehouseDraft(ctx, whDemo)
	if err != nil || wd1.Version != 1 || wd1.Status != StatusDraft {
		t.Fatalf("CreateWarehouseDraft = %+v err=%v", wd1, err)
	}
	wd1.Name = "WH Renamed"
	wd1, err = st.UpdateWarehouseDraft(ctx, wd1.ID, wd1)
	if err != nil || wd1.Name != "WH Renamed" {
		t.Fatalf("UpdateWarehouseDraft = %+v err=%v", wd1, err)
	}
	wp1, err := st.PublishWarehouse(ctx, wd1.ID)
	if err != nil || wp1.Status != StatusPublished {
		t.Fatalf("PublishWarehouse v1 = %+v err=%v", wp1, err)
	}
	if _, err := st.UpdateWarehouseDraft(ctx, wp1.ID, wp1); !errors.Is(err, ErrNotEditable) {
		t.Fatalf("edit published warehouse err = %v, want ErrNotEditable", err)
	}
	active, err := st.GetActiveWarehouse(ctx, "WH_01")
	if err != nil || active.ID != wp1.ID {
		t.Fatalf("GetActiveWarehouse = %+v err=%v", active, err)
	}
	wd2, _ := st.CreateWarehouseDraft(ctx, whDemo)
	if _, err := st.PublishWarehouse(ctx, wd2.ID); err != nil {
		t.Fatalf("PublishWarehouse v2: %v", err)
	}
	oldWH, _ := st.GetWarehouse(ctx, wp1.ID)
	if oldWH.Status != StatusArchived {
		t.Fatalf("old warehouse status = %s, want ARCHIVED", oldWH.Status)
	}
	if _, err := st.PublishWarehouse(ctx, wp1.ID); !errors.Is(err, ErrNotEditable) {
		t.Fatalf("publish archived warehouse err = %v, want ErrNotEditable", err)
	}
	list, _ := st.ListWarehouses(ctx, "WH_01")
	if len(list) != 2 || list[0].Version != 2 || list[1].Version != 1 {
		t.Fatalf("warehouse list order = %+v", list)
	}
}
