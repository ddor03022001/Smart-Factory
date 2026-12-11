package canonical

import (
	"errors"
	"testing"
)

func TestDeviceRefTopicRoundTrip(t *testing.T) {
	ref := DeviceRef{Site: "S1", Zone: "Z1", Class: "shuttle", ID: "SH_001"}
	topic := ref.Topic(KindTelemetry)
	if want := "factory/v1/S1/Z1/shuttle/SH_001/telemetry"; topic != want {
		t.Fatalf("topic = %q, want %q", topic, want)
	}
	got, kind, err := ParseDeviceTopic(topic)
	if err != nil || got != ref || kind != KindTelemetry {
		t.Fatalf("parse = %+v %q %v", got, kind, err)
	}
}

func TestParseDeviceTopicRejects(t *testing.T) {
	for _, tc := range []string{
		"", "factory/v1/S1/Z1/safety/estop", "other/v1/S1/Z1/shuttle/A/cmd",
		"factory/v1/S1/Z1/shuttle/A/cmd/extra", "factory/v1/S1/+/shuttle/A/cmd",
	} {
		if _, _, err := ParseDeviceTopic(tc); !errors.Is(err, ErrInvalidTopic) {
			t.Errorf("ParseDeviceTopic(%q) err = %v, want ErrInvalidTopic", tc, err)
		}
	}
}

func TestDeviceRefValidate(t *testing.T) {
	bad := []DeviceRef{
		{"", "Z", "c", "i"}, {"S", "Z/1", "c", "i"}, {"S", "Z", "c+", "i"}, {"S", "Z", "c", "a b"}, {"S", "Z", "c", "#"},
	}
	for _, r := range bad {
		if err := r.Validate(); err == nil {
			t.Errorf("Validate(%+v) = nil, want error", r)
		}
	}
	if err := (DeviceRef{"S", "Z", "c", "i"}).Validate(); err != nil {
		t.Errorf("valid ref rejected: %v", err)
	}
}

func TestFiltersAndZoneTopics(t *testing.T) {
	if got, want := DeviceFilter("S1", "", KindStatus), "factory/v1/S1/+/+/+/status"; got != want {
		t.Errorf("filter = %q, want %q", got, want)
	}
	if got, want := ZoneTopic("S1", "Z1", ZoneEStop), "factory/v1/S1/Z1/safety/estop"; got != want {
		t.Errorf("zone topic = %q, want %q", got, want)
	}
}
