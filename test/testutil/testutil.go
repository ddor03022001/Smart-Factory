// Package testutil holds helpers shared by unit, e2e and integration tests.
package testutil

import (
	"sync"
	"testing"
	"time"

	"smartfactory/pkg/bus"
)

// Eventually polls cond every 5ms until it is true or timeout elapses.
func Eventually(t *testing.T, timeout time.Duration, cond func() bool, msg string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timeout waiting for: %s", msg)
}

// Message is one captured bus message.
type Message struct {
	Topic   string
	Payload []byte
}

// Collector records every message matching a filter.
type Collector struct {
	mu   sync.Mutex
	msgs []Message
}

// Collect subscribes b to filter and records deliveries.
func Collect(t *testing.T, b bus.Bus, filter string) *Collector {
	t.Helper()
	c := &Collector{}
	if err := b.Subscribe(filter, func(topic string, p []byte) {
		c.mu.Lock()
		c.msgs = append(c.msgs, Message{topic, p})
		c.mu.Unlock()
	}); err != nil {
		t.Fatalf("subscribe %s: %v", filter, err)
	}
	return c
}

// All returns a copy of the captured messages.
func (c *Collector) All() []Message {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]Message(nil), c.msgs...)
}
