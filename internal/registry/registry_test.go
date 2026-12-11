package registry

import (
	"encoding/json"
	"testing"

	"smartfactory/pkg/bus/membus"
	"smartfactory/pkg/canonical"
)

func TestRegistryTracksTelemetryAndPresence(t *testing.T) {
	hub := membus.NewHub()
	reg := New()
	if err := reg.Watch(hub.Connect(nil)); err != nil {
		t.Fatal(err)
	}
	pub := hub.Connect(nil)
	b := canonical.DeviceRef{Site: "S", Zone: "Z", Class: "shuttle", ID: "B"}
	a := canonical.DeviceRef{Site: "S", Zone: "Z", Class: "shuttle", ID: "A"}

	st, _ := json.Marshal(canonical.Status{DeviceID: "A", Presence: canonical.PresenceOnline})
	_ = pub.Publish(a.Topic(canonical.KindStatus), st, true)
	tl, _ := json.Marshal(canonical.Telemetry{DeviceID: "A", XMM: 5})
	_ = pub.Publish(a.Topic(canonical.KindTelemetry), tl, false)
	_ = pub.Publish(b.Topic(canonical.KindTelemetry), tl, false)

	list := reg.List()
	if len(list) != 2 || list[0].Ref.ID != "A" || list[1].Ref.ID != "B" {
		t.Fatalf("list = %+v", list)
	}
	d, ok := reg.Get("A")
	if !ok || !d.Online || d.Telemetry == nil || d.Telemetry.XMM != 5 || d.LastSeen.IsZero() {
		t.Fatalf("A = %+v ok=%v", d, ok)
	}
	if d, _ := reg.Get("B"); d.Online {
		t.Error("B online without status message")
	}

	off, _ := json.Marshal(canonical.Status{DeviceID: "A", Presence: canonical.PresenceOffline})
	_ = pub.Publish(a.Topic(canonical.KindStatus), off, true)
	if d, _ := reg.Get("A"); d.Online {
		t.Error("A still online after OFFLINE")
	}
	if _, ok := reg.Get("nope"); ok {
		t.Error("unknown device found")
	}
}

func TestRegistryIgnoresGarbage(t *testing.T) {
	hub := membus.NewHub()
	reg := New()
	_ = reg.Watch(hub.Connect(nil))
	pub := hub.Connect(nil)
	ref := canonical.DeviceRef{Site: "S", Zone: "Z", Class: "c", ID: "X"}
	_ = pub.Publish(ref.Topic(canonical.KindTelemetry), []byte("{bad"), false)
	if len(reg.List()) != 0 {
		t.Fatal("garbage created an entry")
	}
}
