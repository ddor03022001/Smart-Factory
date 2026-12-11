package config

import (
	"testing"
	"time"
)

func TestLoadDefaults(t *testing.T) {
	for _, k := range []string{"SITE_ID", "ZONE_ID", "TELEMETRY_INTERVAL_MS", "SAFETY_TIMEOUT_MS", "STALE_AFTER_MS"} {
		t.Setenv(k, "")
	}
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if c.Site != "SITE01" || c.Zone != "ZONE_A" || c.TelemetryInterval != 200*time.Millisecond || c.SafetyTimeout != time.Second {
		t.Fatalf("defaults = %+v", c)
	}
}

func TestLoadOverridesAndErrors(t *testing.T) {
	t.Setenv("SITE_ID", "CL01")
	t.Setenv("SAFETY_TIMEOUT_MS", "250")
	c, err := Load()
	if err != nil || c.Site != "CL01" || c.SafetyTimeout != 250*time.Millisecond {
		t.Fatalf("got %+v err=%v", c, err)
	}
	for _, bad := range []string{"abc", "0", "-5"} {
		t.Setenv("SAFETY_TIMEOUT_MS", bad)
		if _, err := Load(); err == nil {
			t.Errorf("SAFETY_TIMEOUT_MS=%q accepted", bad)
		}
	}
	t.Setenv("SAFETY_TIMEOUT_MS", "250")
	t.Setenv("PLC_PORT", "0")
	if _, err := Load(); err == nil {
		t.Error("PLC_PORT=0 accepted")
	}
	t.Setenv("PLC_PORT", "102")
	t.Setenv("PLC_DB_NUMBER", "999")
	c, err = Load()
	if err != nil || c.PLCPort != 102 || c.PLCDBNumber != 999 || c.PLCRack != 0 || c.PLCSlot != 1 {
		t.Fatalf("PLC config = %+v err=%v", c, err)
	}
}
