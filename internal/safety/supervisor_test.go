package safety

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"smartfactory/pkg/bus/membus"
	"smartfactory/pkg/canonical"
	"smartfactory/test/testutil"
)

func cfg() Config {
	return Config{Site: "S", Zone: "Z", Timeout: 200 * time.Millisecond, StaleAfter: time.Minute}
}

func ref(id string) canonical.DeviceRef {
	return canonical.DeviceRef{Site: "S", Zone: "Z", Class: "shuttle", ID: id}
}

func telemetry(c *membus.Client, id string, stopped bool) {
	b, _ := json.Marshal(canonical.Telemetry{DeviceID: id, Stopped: stopped})
	_ = c.Publish(ref(id).Topic(canonical.KindTelemetry), b, false)
}

// obeyOnEStop makes the device report stopped as soon as an E-Stop arrives.
func obeyOnEStop(c *membus.Client, id string) {
	_ = c.Subscribe(canonical.ZoneTopic("S", "Z", canonical.ZoneEStop), func(string, []byte) {
		telemetry(c, id, true)
	})
}

func TestNewValidates(t *testing.T) {
	if _, err := New(Config{}, membus.NewHub().Connect(nil), nil); err == nil {
		t.Fatal("empty config accepted")
	}
}

func TestTriggerCompletesWhenAllDevicesStop(t *testing.T) {
	hub := membus.NewHub()
	sup, _ := New(cfg(), hub.Connect(nil), nil)
	if err := sup.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"A", "B", "C"} {
		dev := hub.Connect(nil)
		obeyOnEStop(dev, id)
		telemetry(dev, id, false) // moving
	}

	res, err := sup.Trigger(context.Background(), "test")
	if err != nil {
		t.Fatal(err)
	}
	if !res.Complete || res.Total != 3 || res.Stopped != 3 || len(res.Pending) != 0 {
		t.Fatalf("result = %+v", res)
	}
}

func TestTriggerReportsStuckDevice(t *testing.T) {
	hub := membus.NewHub()
	sup, _ := New(cfg(), hub.Connect(nil), nil)
	_ = sup.Start(context.Background())
	good, stuck := hub.Connect(nil), hub.Connect(nil)
	obeyOnEStop(good, "GOOD")
	telemetry(good, "GOOD", false)
	telemetry(stuck, "STUCK", false) // ignores E-Stop

	res, _ := sup.Trigger(context.Background(), "test")
	if res.Complete || res.Total != 2 || res.Stopped != 1 || len(res.Pending) != 1 || res.Pending[0] != "STUCK" {
		t.Fatalf("result = %+v", res)
	}
}

func TestStaleTelemetryBeforeTriggerDoesNotCount(t *testing.T) {
	hub := membus.NewHub()
	sup, _ := New(cfg(), hub.Connect(nil), nil)
	_ = sup.Start(context.Background())
	dev := hub.Connect(nil)
	telemetry(dev, "A", true) // already stopped, but silent afterwards

	res, _ := sup.Trigger(context.Background(), "test")
	if res.Complete || len(res.Pending) != 1 {
		t.Fatalf("stale stopped telemetry counted: %+v", res)
	}
}

func TestTelemetryWithStaleFlagNeverConfirmsStopped(t *testing.T) {
	hub := membus.NewHub()
	sup, _ := New(cfg(), hub.Connect(nil), nil)
	_ = sup.Start(context.Background())

	dev := hub.Connect(nil)
	// Device responds to E-Stop with Stale=true (even with Stopped=true): must NOT be treated as confirmed stopped.
	_ = dev.Subscribe(canonical.ZoneTopic("S", "Z", canonical.ZoneEStop), func(string, []byte) {
		b, _ := json.Marshal(canonical.Telemetry{DeviceID: "AMR1", Stopped: true, Stale: true})
		_ = dev.Publish(ref("AMR1").Topic(canonical.KindTelemetry), b, false)
	})
	telemetry(dev, "AMR1", false)

	res, err := sup.Trigger(context.Background(), "stale check")
	if err != nil {
		t.Fatal(err)
	}
	if res.Complete || res.Total != 1 || res.Stopped != 0 || len(res.Pending) != 1 || res.Pending[0] != "AMR1" {
		t.Fatalf("stale telemetry falsely confirmed stopped: %+v", res)
	}
}

func TestOfflineAndStaleDevicesAreNotAwaited(t *testing.T) {
	hub := membus.NewHub()
	c := cfg()
	c.StaleAfter = 50 * time.Millisecond
	sup, _ := New(c, hub.Connect(nil), nil)
	_ = sup.Start(context.Background())

	gone := hub.Connect(nil)
	telemetry(gone, "OFF", false)
	st, _ := json.Marshal(canonical.Status{DeviceID: "OFF", Presence: canonical.PresenceOffline})
	_ = gone.Publish(ref("OFF").Topic(canonical.KindStatus), st, true)

	silent := hub.Connect(nil)
	telemetry(silent, "OLD", false)
	time.Sleep(80 * time.Millisecond)

	res, _ := sup.Trigger(context.Background(), "test")
	if !res.Complete || res.Total != 0 {
		t.Fatalf("result = %+v", res)
	}
}

func TestTriggerTopicPublishesResult(t *testing.T) {
	hub := membus.NewHub()
	sup, _ := New(cfg(), hub.Connect(nil), nil)
	_ = sup.Start(context.Background())
	dev := hub.Connect(nil)
	obeyOnEStop(dev, "A")
	telemetry(dev, "A", false)

	obs := hub.Connect(nil)
	results := testutil.Collect(t, obs, canonical.ZoneTopic("S", "Z", canonical.ZoneResult))
	payload, _ := json.Marshal(canonical.SafetyTrigger{Zone: "Z", Reason: "door", Source: "test"})
	_ = obs.Publish(canonical.ZoneTopic("S", "Z", canonical.ZoneTrigger), payload, false)

	testutil.Eventually(t, time.Second, func() bool { return len(results.All()) == 1 }, "safety result")
	var r canonical.SafetyResult
	_ = json.Unmarshal(results.All()[0].Payload, &r)
	if !r.Complete || r.Reason != "door" || r.Total != 1 {
		t.Fatalf("result = %+v", r)
	}
}
