package seer

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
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

	// 2. Write-ahead RecordPending (OutcomeUnknown) -> SetCommandOutcome(OutcomeAccepted) + latch persisted.
	if err := st.SetSoftEStopLatched(false); err != nil {
		t.Fatalf("SetSoftEStopLatched(false): %v", err)
	}
	if err := st.RecordPending("cmd-001", "MOVE", "LM17"); err != nil {
		t.Fatalf("RecordPending: %v", err)
	}
	if got, ok := st.HasCommand("cmd-001"); !ok || got.Outcome != OutcomeUnknown {
		t.Fatalf("pending cmd-001 = %+v, ok=%v, want OutcomeUnknown", got, ok)
	}
	if err := st.SetCommandOutcome("cmd-001", OutcomeAccepted); err != nil {
		t.Fatalf("SetCommandOutcome: %v", err)
	}
	if err := st.RecordPending("cmd-uncertain", "MOVE", "LM5"); err != nil {
		t.Fatalf("RecordPending uncertain: %v", err)
	}
	if err := st.SetSoftEStopLatched(true); err != nil {
		t.Fatalf("SetSoftEStopLatched(true): %v", err)
	}

	// 3. Re-open after simulated restart -> restores SoftEStopLatched=true, ACCEPTED, and UNKNOWN!
	st2, err := OpenStateStore(path)
	if err != nil {
		t.Fatalf("reopen valid state: %v", err)
	}
	if !st2.SoftEStopLatched() {
		t.Fatal("expected SoftEStopLatched=true restored after restart")
	}
	if got, ok := st2.HasCommand("cmd-001"); !ok || got.TargetStation != "LM17" || got.Outcome != OutcomeAccepted {
		t.Fatalf("restored cmd-001 = %+v, ok=%v", got, ok)
	}
	if got, ok := st2.HasCommand("cmd-uncertain"); !ok || got.Outcome != OutcomeUnknown {
		t.Fatalf("restored cmd-uncertain = %+v, ok=%v, want OutcomeUnknown", got, ok)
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

func TestStateStoreEnforcesMaxSizeAndTTLPruning(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "bounded-state.json")
	fakeNow := time.Date(2026, 12, 21, 8, 0, 0, 0, time.UTC)

	st, _ := OpenStateStoreWithOptions(path, StateOptions{
		MaxSeen: 3,
		TTL:     time.Hour,
		Now:     func() time.Time { return fakeNow },
	})
	_ = st.SetSoftEStopLatched(false)

	// Insert 5 entries -> only newest 3 survive FIFO eviction.
	for i := 1; i <= 5; i++ {
		if err := st.RecordPending(fmt.Sprintf("c%d", i), "MOVE", "LM1"); err != nil {
			t.Fatal(err)
		}
		fakeNow = fakeNow.Add(time.Minute)
	}
	if st.Len() != 3 {
		t.Fatalf("Len = %d, want 3", st.Len())
	}
	if _, ok := st.HasCommand("c1"); ok {
		t.Fatal("c1 should have been evicted by MaxSeen=3")
	}
	if _, ok := st.HasCommand("c2"); ok {
		t.Fatal("c2 should have been evicted by MaxSeen=3")
	}
	if _, ok := st.HasCommand("c5"); !ok {
		t.Fatal("c5 should be retained")
	}

	// Advance clock by 2 hours (> TTL) -> all expired entries pruned on lookup & reload!
	fakeNow = fakeNow.Add(2 * time.Hour)
	if _, ok := st.HasCommand("c5"); ok {
		t.Fatal("c5 should have expired past 1h TTL")
	}
	if st.Len() != 0 {
		t.Fatalf("Len after TTL expiry = %d, want 0", st.Len())
	}

	st2, err := OpenStateStoreWithOptions(path, StateOptions{
		MaxSeen: 3,
		TTL:     time.Hour,
		Now:     func() time.Time { return fakeNow },
	})
	if err != nil {
		t.Fatalf("reopen after TTL: %v", err)
	}
	if st2.Len() != 0 {
		t.Fatalf("reopened Len after TTL = %d, want 0", st2.Len())
	}
}
