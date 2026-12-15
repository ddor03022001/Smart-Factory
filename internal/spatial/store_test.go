package spatial

import (
	"context"
	"errors"
	"testing"
)

func TestMemStoreLifecyclePublishAndRollback(t *testing.T) {
	ctx := context.Background()
	st := NewMemStore()

	if _, err := st.GetActive(ctx, "SITE01"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("initial active err = %v, want ErrNotFound", err)
	}

	// Create & edit Draft v1.
	d1, err := st.CreateDraft(ctx, GenerateWarehouseMap(GenerateRequest{Site: "SITE01", Name: "V1"}))
	if err != nil || d1.Version != 1 || d1.Status != StatusDraft {
		t.Fatalf("d1 = %+v err=%v", d1, err)
	}
	d1.Name = "V1-edited"
	d1, err = st.UpdateDraft(ctx, d1.ID, d1)
	if err != nil || d1.Name != "V1-edited" {
		t.Fatalf("update d1 = %+v err=%v", d1, err)
	}

	// Publish v1 -> becomes active; cannot edit afterwards.
	p1, err := st.Publish(ctx, d1.ID)
	if err != nil || p1.Status != StatusPublished || p1.PublishedAt == nil {
		t.Fatalf("publish v1 = %+v err=%v", p1, err)
	}
	if _, err := st.UpdateDraft(ctx, p1.ID, p1); !errors.Is(err, ErrNotEditable) {
		t.Fatalf("editing published err = %v, want ErrNotEditable", err)
	}

	// Create & publish v2 -> archives v1.
	d2, _ := st.CreateDraft(ctx, GenerateWarehouseMap(GenerateRequest{Site: "SITE01", Name: "V2"}))
	if d2.Version != 2 {
		t.Fatalf("v2 version = %d", d2.Version)
	}
	p2, err := st.Publish(ctx, d2.ID)
	if err != nil || p2.Status != StatusPublished {
		t.Fatalf("publish v2 = %+v err=%v", p2, err)
	}
	old1, _ := st.Get(ctx, p1.ID)
	if old1.Status != StatusArchived {
		t.Fatalf("v1 status = %s, want ARCHIVED", old1.Status)
	}

	// Rollback to v1 -> v1 becomes PUBLISHED, v2 becomes ARCHIVED.
	rb, err := st.Rollback(ctx, p1.ID)
	if err != nil || rb.Status != StatusPublished {
		t.Fatalf("rollback = %+v err=%v", rb, err)
	}
	active, _ := st.GetActive(ctx, "SITE01")
	if active.ID != p1.ID {
		t.Fatalf("active after rollback = %s, want %s", active.ID, p1.ID)
	}
	list, _ := st.List(ctx, "SITE01")
	if len(list) != 2 || list[0].Version != 2 || list[1].Version != 1 {
		t.Fatalf("list order = %+v", list)
	}
}
