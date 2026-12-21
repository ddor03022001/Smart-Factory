package seer

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestBindingsParseFormatsAndReverseLookup(t *testing.T) {
	cases := []struct {
		name string
		raw  string
	}{
		{"kv map", `{"PORT-HANDOVER-01":"LM1","STATION-A":"LM17"}`},
		{"entry array", `[{"locationId":"PORT-HANDOVER-01","vendorStationId":"LM1"},{"locationId":"STATION-A","vendorStationId":"LM17"}]`},
		{"versioned wrapper array", `{"mapVersion":2,"layerId":"layer-amr-seer","bindings":[{"locationId":"PORT-HANDOVER-01","vendorStationId":"LM1"},{"locationId":"STATION-A","vendorStationId":"LM17"}]}`},
		{"versioned wrapper map", `{"mapVersion":2,"layerId":"layer-amr-seer","bindings":{"PORT-HANDOVER-01":"LM1","STATION-A":"LM17"}}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			bs := NewBindingsStore("", "")
			if err := bs.LoadJSON([]byte(tc.raw)); err != nil {
				t.Fatalf("LoadJSON: %v", err)
			}
			st, err := bs.Resolve("STATION-A")
			if err != nil || st != "LM17" {
				t.Fatalf("Resolve(STATION-A) = %q, %v", st, err)
			}
			if _, err := bs.Resolve("UNKNOWN-LOC"); !errors.Is(err, ErrUnknownLocation) {
				t.Fatalf("Resolve(UNKNOWN-LOC) err = %v, want ErrUnknownLocation", err)
			}
			if loc, ok := bs.LocationForStation("LM1"); !ok || loc != "PORT-HANDOVER-01" {
				t.Fatalf("LocationForStation(LM1) = %q, %v", loc, ok)
			}
		})
	}
}

func TestBindingsRejectsMismatchedMapVersionOrLayerID(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "bindings.json")
	cache := filepath.Join(dir, "bindings.cache.json")

	bs := NewVersionedBindingsStore(src, cache, "layer-amr-seer", 3)

	// Wrong mapVersion -> rejected, store remains empty.
	_ = os.WriteFile(src, []byte(`{"mapVersion":2,"layerId":"layer-amr-seer","bindings":{"LOC-1":"LM1"}}`), 0o644)
	if err := bs.Reload(); !errors.Is(err, ErrBindingsMismatch) {
		t.Fatalf("wrong mapVersion err = %v, want ErrBindingsMismatch", err)
	}
	if _, err := bs.Resolve("LOC-1"); !errors.Is(err, ErrNoBindings) {
		t.Fatalf("Resolve after mismatch = %v, want ErrNoBindings", err)
	}

	// Wrong layerId -> rejected.
	_ = os.WriteFile(src, []byte(`{"mapVersion":3,"layerId":"other-layer","bindings":{"LOC-1":"LM1"}}`), 0o644)
	if err := bs.Reload(); !errors.Is(err, ErrBindingsMismatch) {
		t.Fatalf("wrong layerId err = %v, want ErrBindingsMismatch", err)
	}

	// Missing metadata -> rejected when expected values are configured.
	_ = os.WriteFile(src, []byte(`{"LOC-1":"LM1"}`), 0o644)
	if err := bs.Reload(); !errors.Is(err, ErrBindingsMismatch) {
		t.Fatalf("missing metadata err = %v, want ErrBindingsMismatch", err)
	}

	// Exact match -> succeeds and records metadata.
	_ = os.WriteFile(src, []byte(`{"mapVersion":3,"layerId":"layer-amr-seer","bindings":{"LOC-1":"LM1"}}`), 0o644)
	if err := bs.Reload(); err != nil {
		t.Fatalf("matching Reload: %v", err)
	}
	lid, ver := bs.Metadata()
	if lid != "layer-amr-seer" || ver != 3 {
		t.Fatalf("Metadata = (%q, %d), want (layer-amr-seer, 3)", lid, ver)
	}

	// Subsequent reload with mismatched mapVersion fails AND retains last-known-good snapshot.
	_ = os.WriteFile(src, []byte(`{"mapVersion":99,"layerId":"layer-amr-seer","bindings":{"LOC-9":"LM9"}}`), 0o644)
	if err := bs.Reload(); !errors.Is(err, ErrBindingsMismatch) {
		t.Fatalf("mismatched reload err = %v, want ErrBindingsMismatch", err)
	}
	if st, err := bs.Resolve("LOC-1"); err != nil || st != "LM1" {
		t.Fatalf("last-known-good lost after mismatch reload: %q, %v", st, err)
	}
}

func TestBindingsEmptyRejectsAndRetainsLastKnownGoodOnCorruptReload(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "bindings.json")
	cache := filepath.Join(dir, "bindings.cache.json")

	bs := NewVersionedBindingsStore(src, cache, "layer-amr-seer", 1)
	if _, err := bs.Resolve("LOC-1"); !errors.Is(err, ErrNoBindings) {
		t.Fatalf("empty Resolve err = %v, want ErrNoBindings", err)
	}

	if err := os.WriteFile(src, []byte(`{"mapVersion":1,"layerId":"layer-amr-seer","bindings":{"LOC-1":"LM1","LOC-2":"LM5"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := bs.Reload(); err != nil {
		t.Fatalf("initial Reload: %v", err)
	}

	// Corrupt source file -> Reload returns error AND keeps last-known-good snapshot in memory.
	if err := os.WriteFile(src, []byte(`{corrupt json`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := bs.Reload(); err == nil {
		t.Fatal("expected error on corrupt reload")
	}
	if st, err := bs.Resolve("LOC-2"); err != nil || st != "LM5" {
		t.Fatalf("lost last-known-good after corrupt reload: %q, %v", st, err)
	}

	// Restart when primary source is deleted -> recovers matching snapshot from cachePath.
	_ = os.Remove(src)
	bs2 := NewVersionedBindingsStore(src, cache, "layer-amr-seer", 1)
	if err := bs2.Reload(); !errors.Is(err, ErrLoadedFromCache) {
		t.Fatalf("restart fallback err = %v, want ErrLoadedFromCache", err)
	}
	if st, err := bs2.Resolve("LOC-1"); err != nil || st != "LM1" {
		t.Fatalf("recovered Resolve(LOC-1) = %q, %v", st, err)
	}
}
