package canonical

import (
	"encoding/json"
	"errors"
	"testing"
)

func TestCommandValidate(t *testing.T) {
	base := func(typ CommandType, p map[string]any) Command {
		return Command{CommandID: "c1", DeviceID: "d1", Type: typ, Params: p}
	}
	tests := []struct {
		name string
		cmd  Command
		ok   bool
	}{
		{"move ok", base(CmdMove, map[string]any{"x": 1.0, "y": 2}), true},
		{"move locationId ok", base(CmdMove, map[string]any{"locationId": "LOC-01"}), true},
		{"move locationId empty", base(CmdMove, map[string]any{"locationId": "   "}), false},
		{"move locationId wrong type", base(CmdMove, map[string]any{"locationId": 42}), false},
		{"move missing y", base(CmdMove, map[string]any{"x": 1.0}), false},
		{"move wrong type", base(CmdMove, map[string]any{"x": "1", "y": 2.0}), false},
		{"lift ok", base(CmdLift, map[string]any{"up": true}), true},
		{"lift missing", base(CmdLift, nil), false},
		{"inbound ok", base(CmdInbound, map[string]any{"row": 2, "rack": 1, "level": 3}), true},
		{"inbound fractional", base(CmdInbound, map[string]any{"row": 1.5, "rack": 1, "level": 1}), false},
		{"inbound bad rack", base(CmdInbound, map[string]any{"row": 1, "rack": 3, "level": 1}), false},
		{"outbound ok default area", base(CmdOutbound, map[string]any{"row": 2.0, "rack": 2.0, "level": 1.0}), true},
		{"outbound ok area 1", base(CmdOutbound, map[string]any{"row": 2, "rack": 1, "level": 1, "area": 1}), true},
		{"outbound bad area", base(CmdOutbound, map[string]any{"row": 2, "rack": 1, "level": 1, "area": 2}), false},
		{"pause", base(CmdPause, nil), true},
		{"cancel", base(CmdCancel, nil), true},
		{"stop", base(CmdStop, nil), true},
		{"estop", base(CmdEStop, nil), true},
		{"resume", base(CmdResume, nil), true},
		{"unknown", base("FLY", nil), false},
		{"no id", Command{DeviceID: "d1", Type: CmdStop}, false},
		{"no device", Command{CommandID: "c1", Type: CmdStop}, false},
	}
	for _, tc := range tests {
		err := tc.cmd.Validate()
		if (err == nil) != tc.ok {
			t.Errorf("%s: err = %v, ok want %v", tc.name, err, tc.ok)
		}
		if err != nil && !errors.Is(err, ErrInvalidCommand) {
			t.Errorf("%s: error does not wrap ErrInvalidCommand", tc.name)
		}
	}
}

func TestCommandJSONRoundTripKeepsNumericParams(t *testing.T) {
	in := Command{CommandID: "c", DeviceID: "d", Type: CmdMove, Params: map[string]any{"x": 10, "y": 20}}
	raw, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	var out Command
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	if err := out.Validate(); err != nil {
		t.Fatalf("round-tripped command invalid: %v", err)
	}
	if x, _ := out.Float("x"); x != 10 {
		t.Errorf("x = %v, want 10", x)
	}
}

func TestNewIDUnique(t *testing.T) {
	a, b := NewID(), NewID()
	if a == b || len(a) != 16 {
		t.Fatalf("ids %q %q", a, b)
	}
}

func TestCommandStringAndTelemetryAMRFieldsRoundTrip(t *testing.T) {
	cmd := Command{CommandID: "c2", DeviceID: "VAMR-001", Type: CmdMove, Params: map[string]any{"locationId": "PORT-HANDOVER-01"}}
	rawCmd, err := json.Marshal(cmd)
	if err != nil {
		t.Fatal(err)
	}
	var decCmd Command
	if err := json.Unmarshal(rawCmd, &decCmd); err != nil {
		t.Fatal(err)
	}
	if err := decCmd.Validate(); err != nil {
		t.Fatalf("decoded move locationId invalid: %v", err)
	}
	if loc, ok := decCmd.String("locationId"); !ok || loc != "PORT-HANDOVER-01" {
		t.Fatalf("String(locationId) = %q, %v", loc, ok)
	}

	// Verify omitempty keeps legacy telemetry JSON clean and preserves AMR fields when set.
	legacy := Telemetry{DeviceID: "SH1", Status: StatusIdle, Battery: 100, Stopped: true}
	rawLegacy, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	var legacyMap map[string]any
	_ = json.Unmarshal(rawLegacy, &legacyMap)
	for _, omitted := range []string{"headingDeg", "currentLocation", "stale"} {
		if _, exists := legacyMap[omitted]; exists {
			t.Errorf("legacy telemetry unexpectedly includes %q", omitted)
		}
	}

	amr := Telemetry{
		DeviceID: "VAMR-001", Status: StatusBusy, XMM: 1200, YMM: 3400,
		HeadingDeg: 90.5, CurrentLocation: "LOC-01", Battery: 85, Stopped: false, Stale: true,
	}
	rawAMR, err := json.Marshal(amr)
	if err != nil {
		t.Fatal(err)
	}
	var decAMR Telemetry
	if err := json.Unmarshal(rawAMR, &decAMR); err != nil {
		t.Fatal(err)
	}
	if decAMR.HeadingDeg != 90.5 || decAMR.CurrentLocation != "LOC-01" || !decAMR.Stale {
		t.Fatalf("decoded AMR telemetry = %+v", decAMR)
	}
}
