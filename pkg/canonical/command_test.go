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
