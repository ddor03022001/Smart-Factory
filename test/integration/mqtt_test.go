//go:build integration

// Package integration tests the real MQTT client against a running broker:
//
//	docker compose -f deploy/docker-compose.yml up -d emqx
//	go test -tags integration ./test/integration/...
//
// MQTT_URL overrides the default tcp://localhost:1883.
package integration

import (
	"os"
	"testing"
	"time"

	"smartfactory/pkg/bus"
	"smartfactory/pkg/bus/mqttbus"
	"smartfactory/test/testutil"
)

func brokerURL() string {
	if u := os.Getenv("MQTT_URL"); u != "" {
		return u
	}
	return "tcp://localhost:1883"
}

func connect(t *testing.T, id string, will *bus.Will) *mqttbus.Client {
	t.Helper()
	c, err := mqttbus.Connect(mqttbus.Config{URL: brokerURL(), ClientID: id, Will: will})
	if err != nil {
		t.Skipf("broker %s not reachable: %v", brokerURL(), err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func TestPublishSubscribeRoundTrip(t *testing.T) {
	sub := connect(t, "it-sub-"+t.Name(), nil)
	pub := connect(t, "it-pub-"+t.Name(), nil)
	col := testutil.Collect(t, sub, "it/roundtrip/+")
	if err := pub.Publish("it/roundtrip/a", []byte("hello"), false); err != nil {
		t.Fatal(err)
	}
	testutil.Eventually(t, 3*time.Second, func() bool { return len(col.All()) == 1 }, "message delivered")
	if m := col.All()[0]; m.Topic != "it/roundtrip/a" || string(m.Payload) != "hello" {
		t.Fatalf("got %+v", m)
	}
}

func TestRetainedMessageReplayed(t *testing.T) {
	pub := connect(t, "it-ret-pub-"+t.Name(), nil)
	if err := pub.Publish("it/retained/x", []byte("v"), true); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pub.Publish("it/retained/x", nil, true) })

	late := connect(t, "it-ret-sub-"+t.Name(), nil)
	col := testutil.Collect(t, late, "it/retained/#")
	testutil.Eventually(t, 3*time.Second, func() bool { return len(col.All()) == 1 }, "retained replay")
}
