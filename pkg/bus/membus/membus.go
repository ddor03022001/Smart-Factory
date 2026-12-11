// Package membus is an in-process broker with MQTT semantics (wildcards,
// retained messages, last-will) used by tests and the single-binary dev mode.
package membus

import (
	"errors"
	"sync"

	"smartfactory/pkg/bus"
)

// ErrClosed is returned when a closed client is used.
var ErrClosed = errors.New("membus: client closed")

type subscription struct {
	client *Client
	filter string
	h      bus.Handler
}

// Hub is the shared broker. Delivery is synchronous in the publisher's
// goroutine; handlers must not block for long.
type Hub struct {
	mu       sync.RWMutex
	subs     []subscription
	retained map[string][]byte
}

// NewHub creates an empty broker.
func NewHub() *Hub { return &Hub{retained: map[string][]byte{}} }

// Client is one connection to the Hub; it implements bus.Bus.
type Client struct {
	hub    *Hub
	will   *bus.Will
	mu     sync.Mutex
	closed bool
}

// Connect registers a client; will may be nil.
func (h *Hub) Connect(will *bus.Will) *Client { return &Client{hub: h, will: will} }

func (c *Client) isClosed() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closed
}

// Publish delivers to matching subscribers; retained payloads are stored
// (an empty retained payload clears the topic).
func (c *Client) Publish(topic string, payload []byte, retain bool) error {
	if c.isClosed() {
		return ErrClosed
	}
	c.hub.publish(topic, payload, retain)
	return nil
}

// Subscribe registers h and replays matching retained messages.
func (c *Client) Subscribe(filter string, h bus.Handler) error {
	if c.isClosed() {
		return ErrClosed
	}
	hub := c.hub
	hub.mu.Lock()
	hub.subs = append(hub.subs, subscription{client: c, filter: filter, h: h})
	type msg struct {
		topic   string
		payload []byte
	}
	var replay []msg
	for t, p := range hub.retained {
		if bus.Match(filter, t) {
			replay = append(replay, msg{t, p})
		}
	}
	hub.mu.Unlock()
	for _, m := range replay {
		h(m.topic, m.payload)
	}
	return nil
}

// Close disconnects gracefully (the will is NOT published).
func (c *Client) Close() error {
	c.mu.Lock()
	c.closed = true
	c.mu.Unlock()
	c.hub.drop(c)
	return nil
}

// Drop simulates an abrupt connection loss: the will is published.
func (c *Client) Drop() {
	c.mu.Lock()
	already := c.closed
	c.closed = true
	c.mu.Unlock()
	if already {
		return
	}
	c.hub.drop(c)
	if c.will != nil {
		c.hub.publish(c.will.Topic, c.will.Payload, c.will.Retain)
	}
}

func (h *Hub) drop(c *Client) {
	h.mu.Lock()
	defer h.mu.Unlock()
	kept := h.subs[:0]
	for _, s := range h.subs {
		if s.client != c {
			kept = append(kept, s)
		}
	}
	h.subs = kept
}

func (h *Hub) publish(topic string, payload []byte, retain bool) {
	cp := append([]byte(nil), payload...)
	h.mu.Lock()
	if retain {
		if len(cp) == 0 {
			delete(h.retained, topic)
		} else {
			h.retained[topic] = cp
		}
	}
	var targets []bus.Handler
	for _, s := range h.subs {
		if bus.Match(s.filter, topic) {
			targets = append(targets, s.h)
		}
	}
	h.mu.Unlock()
	for _, fn := range targets {
		fn(topic, cp)
	}
}
