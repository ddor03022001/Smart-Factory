package membus

import (
	"sync/atomic"
	"testing"

	"smartfactory/pkg/bus"
)

func TestPublishSubscribeWildcard(t *testing.T) {
	hub := NewHub()
	a, b := hub.Connect(nil), hub.Connect(nil)
	var n atomic.Int32
	if err := b.Subscribe("x/+/y", func(string, []byte) { n.Add(1) }); err != nil {
		t.Fatal(err)
	}
	_ = a.Publish("x/1/y", []byte("p"), false)
	_ = a.Publish("x/1/z", []byte("p"), false)
	if n.Load() != 1 {
		t.Fatalf("deliveries = %d, want 1", n.Load())
	}
}

func TestRetainedReplayAndClear(t *testing.T) {
	hub := NewHub()
	pub := hub.Connect(nil)
	_ = pub.Publish("r/t", []byte("v1"), true)

	var got []string
	sub := hub.Connect(nil)
	_ = sub.Subscribe("r/#", func(_ string, p []byte) { got = append(got, string(p)) })
	if len(got) != 1 || got[0] != "v1" {
		t.Fatalf("replay = %v", got)
	}

	_ = pub.Publish("r/t", nil, true) // clear
	late := hub.Connect(nil)
	cnt := 0
	_ = late.Subscribe("r/#", func(string, []byte) { cnt++ })
	if cnt != 0 {
		t.Fatalf("cleared retained still replayed")
	}
}

func TestDropPublishesWillCloseDoesNot(t *testing.T) {
	hub := NewHub()
	var wills []string
	watcher := hub.Connect(nil)
	_ = watcher.Subscribe("will/#", func(topic string, _ []byte) { wills = append(wills, topic) })

	graceful := hub.Connect(&bus.Will{Topic: "will/graceful", Payload: []byte("x")})
	_ = graceful.Close()
	abrupt := hub.Connect(&bus.Will{Topic: "will/abrupt", Payload: []byte("x"), Retain: true})
	abrupt.Drop()
	abrupt.Drop() // idempotent

	if len(wills) != 1 || wills[0] != "will/abrupt" {
		t.Fatalf("wills = %v, want only will/abrupt", wills)
	}
	if err := abrupt.Publish("a", nil, false); err != ErrClosed {
		t.Fatalf("publish after drop err = %v, want ErrClosed", err)
	}
}

func TestPayloadIsCopied(t *testing.T) {
	hub := NewHub()
	c := hub.Connect(nil)
	var got []byte
	_ = c.Subscribe("t", func(_ string, p []byte) { got = p })
	buf := []byte("abc")
	_ = c.Publish("t", buf, false)
	buf[0] = 'z'
	if string(got) != "abc" {
		t.Fatalf("payload aliased: %q", got)
	}
}
