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
		{"layer wrapper", `{"id":"layer-amr","bindings":[{"locationId":"PORT-HANDOVER-01","vendorStationId":"LM1"},{"locationId":"STATION-A","vendorStationId":"LM17"}]}`},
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

func TestBindingsEmptyRejectsAndRetainsLastKnownGoodOnCorruptReload(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "bindings.json")
	cache := filepath.Join(dir, "bindings.cache.json")

	// Empty store rejects Resolve with ErrNoBindings.
	bs := NewBindingsStore(src, cache)
	if _, err := bs.Resolve("LOC-1"); !errors.Is(err, ErrNoBindings) {
		t.Fatalf("empty Resolve err = %v, want ErrNoBindings", err)
	}

	// Write valid source -> Reload succeeds and persists cache.
	if err := os.WriteFile(src, []byte(`{"LOC-1":"LM1","LOC-2":"LM5"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := bs.Reload(); err != nil {
		t.Fatalf("initial Reload: %v", err)
	}
	if st, err := bs.Resolve("LOC-2"); err != nil || st != "LM5" {
		t.Fatalf("Resolve(LOC-2) = %q, %v", st, err)
	}

	// Corrupt source file -> Reload returns error AND keeps last-known-good snapshot in memory!
	if err := os.WriteFile(src, []byte(`{corrupt json`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := bs.Reload(); err == nil {
		t.Fatal("expected error on corrupt reload")
	}
	if st, err := bs.Resolve("LOC-2"); err != nil || st != "LM5" {
		t.Fatalf("lost last-known-good after corrupt reload: %q, %v", st, err)
	}

	// Simulate restart when primary source is deleted -> fresh store recovers from cachePath!
	_ = os.Remove(src)
	bs2 := NewBindingsStore(src, cache)
	if err := bs2.Reload(); !errors.Is(err, ErrLoadedFromCache) {
		t.Fatalf("restart fallback err = %v, want ErrLoadedFromCache", err)
	}
	if st, err := bs2.Resolve("LOC-1"); err != nil || st != "LM1" {
		t.Fatalf("recovered Resolve(LOC-1) = %q, %v", st, err)
	}
}
