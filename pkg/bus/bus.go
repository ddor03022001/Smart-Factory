// Package bus abstracts the message broker (MQTT in production, in-memory in
// tests) so the platform and adapters never depend on a concrete client.
package bus

import "strings"

// Handler receives one message. It may be called from any goroutine.
type Handler func(topic string, payload []byte)

// Will is the message the broker publishes if the client disconnects abruptly.
type Will struct {
	Topic   string
	Payload []byte
	Retain  bool
}

// Bus is the minimal publish/subscribe contract (QoS 1 semantics).
type Bus interface {
	Publish(topic string, payload []byte, retain bool) error
	Subscribe(filter string, h Handler) error
	Close() error
}

// Match reports whether an MQTT topic filter ('+' and '#') matches a topic.
func Match(filter, topic string) bool {
	f := strings.Split(filter, "/")
	t := strings.Split(topic, "/")
	for i, seg := range f {
		if seg == "#" {
			return true
		}
		if i >= len(t) {
			return false
		}
		if seg != "+" && seg != t[i] {
			return false
		}
	}
	return len(f) == len(t)
}
