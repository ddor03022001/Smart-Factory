// Package mqttbus implements bus.Bus on top of an MQTT 3.1.1 broker (EMQX).
package mqttbus

import (
	"errors"
	"fmt"
	"sync"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"

	"smartfactory/pkg/bus"
)

const (
	qos         = 1
	opTimeout   = 5 * time.Second
	defaultKeep = 15 * time.Second
)

// Config describes one broker connection.
type Config struct {
	URL       string // e.g. tcp://localhost:1883
	ClientID  string
	Username  string
	Password  string
	KeepAlive time.Duration // default 15s
	Will      *bus.Will
}

type subscription struct {
	filter string
	h      bus.Handler
}

// Client implements bus.Bus.
type Client struct {
	cli  mqtt.Client
	mu   sync.Mutex
	subs []subscription
}

// Connect dials the broker and returns once connected. Reconnects and
// resubscribes automatically afterwards.
func Connect(cfg Config) (*Client, error) {
	if cfg.URL == "" || cfg.ClientID == "" {
		return nil, errors.New("mqttbus: URL and ClientID are required")
	}
	if cfg.KeepAlive <= 0 {
		cfg.KeepAlive = defaultKeep
	}
	c := &Client{}
	o := mqtt.NewClientOptions().
		AddBroker(cfg.URL).
		SetClientID(cfg.ClientID).
		SetUsername(cfg.Username).
		SetPassword(cfg.Password).
		SetKeepAlive(cfg.KeepAlive).
		SetCleanSession(true).
		SetAutoReconnect(true).
		SetOrderMatters(false).
		SetConnectTimeout(opTimeout)
	if cfg.Will != nil {
		o.SetWill(cfg.Will.Topic, string(cfg.Will.Payload), qos, cfg.Will.Retain)
	}
	o.SetOnConnectHandler(func(mqtt.Client) { c.resubscribe() })
	c.cli = mqtt.NewClient(o)
	if err := wait(c.cli.Connect()); err != nil {
		return nil, fmt.Errorf("mqttbus: connect %s: %w", cfg.URL, err)
	}
	return c, nil
}

// Publish sends payload with QoS 1.
func (c *Client) Publish(topic string, payload []byte, retain bool) error {
	return wait(c.cli.Publish(topic, qos, retain, payload))
}

// Subscribe registers h for filter; it is restored after reconnects.
func (c *Client) Subscribe(filter string, h bus.Handler) error {
	c.mu.Lock()
	c.subs = append(c.subs, subscription{filter, h})
	c.mu.Unlock()
	return c.subscribe(filter, h)
}

// Close disconnects gracefully (no will is sent).
func (c *Client) Close() error {
	c.cli.Disconnect(250)
	return nil
}

func (c *Client) subscribe(filter string, h bus.Handler) error {
	return wait(c.cli.Subscribe(filter, qos, func(_ mqtt.Client, m mqtt.Message) {
		h(m.Topic(), m.Payload())
	}))
}

func (c *Client) resubscribe() {
	c.mu.Lock()
	subs := append([]subscription(nil), c.subs...)
	c.mu.Unlock()
	for _, s := range subs {
		_ = c.subscribe(s.filter, s.h) // retried on the next reconnect
	}
}

func wait(t mqtt.Token) error {
	if !t.WaitTimeout(opTimeout) {
		return errors.New("mqttbus: operation timed out")
	}
	return t.Error()
}
