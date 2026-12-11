// Package canonical defines the vendor-neutral message model and MQTT topic
// tree shared by the core platform and every device adapter.
package canonical

import (
	"errors"
	"fmt"
	"strings"
)

// Root is the topic prefix for every platform message.
const Root = "factory/v1"

// Kind is the trailing topic segment of a device topic.
type Kind string

const (
	KindCmd       Kind = "cmd"
	KindTelemetry Kind = "telemetry"
	KindAck       Kind = "ack"
	KindStatus    Kind = "status"
)

// ZoneLeaf is the trailing segment of a zone-level safety topic.
type ZoneLeaf string

const (
	ZoneEStop   ZoneLeaf = "estop"   // supervisor -> devices
	ZoneTrigger ZoneLeaf = "trigger" // anyone -> supervisor
	ZoneResult  ZoneLeaf = "result"  // supervisor -> anyone
)

// ErrInvalidTopic is returned for malformed topic segments or topics.
var ErrInvalidTopic = errors.New("invalid topic")

// DeviceRef identifies one device in the factory hierarchy.
type DeviceRef struct {
	Site  string `json:"site"`
	Zone  string `json:"zone"`
	Class string `json:"class"`
	ID    string `json:"id"`
}

// Validate checks that every segment is usable inside an MQTT topic.
func (d DeviceRef) Validate() error {
	for name, v := range map[string]string{"site": d.Site, "zone": d.Zone, "class": d.Class, "id": d.ID} {
		if err := validSegment(v); err != nil {
			return fmt.Errorf("%w: %s %q", ErrInvalidTopic, name, v)
		}
	}
	return nil
}

// Topic returns factory/v1/{site}/{zone}/{class}/{id}/{kind}.
func (d DeviceRef) Topic(k Kind) string {
	return strings.Join([]string{Root, d.Site, d.Zone, d.Class, d.ID, string(k)}, "/")
}

// ZoneTopic returns factory/v1/{site}/{zone}/safety/{leaf}.
func ZoneTopic(site, zone string, leaf ZoneLeaf) string {
	return strings.Join([]string{Root, site, zone, "safety", string(leaf)}, "/")
}

// DeviceFilter returns a subscription filter for one kind across a zone.
// An empty site or zone becomes a single-level wildcard.
func DeviceFilter(site, zone string, k Kind) string {
	if site == "" {
		site = "+"
	}
	if zone == "" {
		zone = "+"
	}
	return strings.Join([]string{Root, site, zone, "+", "+", string(k)}, "/")
}

// ParseDeviceTopic splits a device topic into its DeviceRef and Kind.
func ParseDeviceTopic(topic string) (DeviceRef, Kind, error) {
	p := strings.Split(topic, "/")
	if len(p) != 7 || p[0]+"/"+p[1] != Root {
		return DeviceRef{}, "", fmt.Errorf("%w: %q", ErrInvalidTopic, topic)
	}
	ref := DeviceRef{Site: p[2], Zone: p[3], Class: p[4], ID: p[5]}
	if err := ref.Validate(); err != nil {
		return DeviceRef{}, "", err
	}
	return ref, Kind(p[6]), nil
}

func validSegment(s string) error {
	if s == "" || strings.ContainsAny(s, "/+# \t\r\n") {
		return ErrInvalidTopic
	}
	return nil
}
