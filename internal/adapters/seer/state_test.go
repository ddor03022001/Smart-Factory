package seer

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestStateStoreMissingOrCorruptStartsLatchedAndPersistsAcrossRestart(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "seer-state.json")

	// 1. Missing state file -> starts latched (fail-safe) with ErrStateFallbackLatched.
	st, err := OpenStateStore(path)
	if !errors.Is(err, ErrStateFallbackLatched) {
		t.Fatalf("missing file err = %v, want ErrStateFallbackLatched", err)
	}
	if !st.SoftEStopLatched() {
		t.Fatal("missing state file must start with SoftEStopLatched=true")
	}

	// 2. Explicit clear + record commandId -> persisted atomically with fsync.
	if err := st.SetSoftEStopLatched(false); err != nil {
		t.Fatalf("SetSoftEStopLatched(false): %v", err)
	}
	if err := st.RecordCommand(SeenCommand{CommandID: "cmd-001", Type: "MOVE", TargetStation: "LM17"}); err != nil {
		t.Fatalf("RecordCommand: %v", err)
	}
	if err := st.SetSoftEStopLatched(true); err != nil {
		t.Fatalf("SetSoftEStopLatched(true): %v", err)
	}

	// 3. Re-open after simulated restart -> restores BOTH SoftEStopLatched=true AND cmd-001.
	st2, err := OpenStateStore(path)
	if err != nil {
		t.Fatalf("reopen valid state: %v", err)
	}
	if !st2.SoftEStopLatched() {
		t.Fatal("expected SoftEStopLatched=true restored after restart")
	}
	got, ok := st2.HasCommand("cmd-001")
	if !ok || got.TargetStation != "LM17" {
		t.Fatalf("restored cmd-001 = %+v, ok=%v", got, ok)
	}

	// 4. Corrupt state file -> starts latched (fail-safe) with ErrStateFallbackLatched!
	if err := os.WriteFile(path, []byte(`{"softEstopLatched": false, CORRUPT`), 0o644); err != nil {
		t.Fatal(err)
	}
	st3, err := OpenStateStore(path)
	if !errors.Is(err, ErrStateFallbackLatched) {
		t.Fatalf("corrupt file err = %v, want ErrStateFallbackLatched", err)
	}
	if !st3.SoftEStopLatched() {
		t.Fatal("corrupt state file must start with SoftEStopLatched=true")
	}
}
