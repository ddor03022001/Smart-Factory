// Package safety implements the zone E-Stop supervisor: a fast path that
// broadcasts an emergency stop and confirms every live device has stopped.
package safety

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"sort"
	"sync"
	"time"

	"smartfactory/pkg/bus"
	"smartfactory/pkg/canonical"
)

// Config scopes one supervisor to a single site and zone.
type Config struct {
	Site       string
	Zone       string
	Timeout    time.Duration // max wait for all devices to confirm stopped
	StaleAfter time.Duration // devices silent longer than this are not awaited
}

type devState struct {
	offline bool
	stopped bool
	seenAt  time.Time
	seq     uint64 // value of Supervisor.seq when the last telemetry arrived
}

// Supervisor tracks device telemetry and runs zone E-Stops.
type Supervisor struct {
	cfg  Config
	bus  bus.Bus
	log  *slog.Logger
	now  func() time.Time
	mu   sync.Mutex
	devs map[string]*devState
	seq  uint64 // monotonic telemetry counter (immune to clock granularity)
}

// New validates cfg.
func New(cfg Config, b bus.Bus, log *slog.Logger) (*Supervisor, error) {
	if cfg.Site == "" || cfg.Zone == "" || cfg.Timeout <= 0 || cfg.StaleAfter <= 0 {
		return nil, fmt.Errorf("safety: site, zone, timeout and staleAfter are required")
	}
	if log == nil {
		log = slog.Default()
	}
	return &Supervisor{cfg: cfg, bus: b, log: log, now: time.Now, devs: map[string]*devState{}}, nil
}

// Start subscribes to device telemetry/status and to the trigger topic.
// Triggers run asynchronously and publish a SafetyResult.
func (s *Supervisor) Start(ctx context.Context) error {
	if err := s.bus.Subscribe(canonical.DeviceFilter(s.cfg.Site, s.cfg.Zone, canonical.KindTelemetry), s.onTelemetry); err != nil {
		return err
	}
	if err := s.bus.Subscribe(canonical.DeviceFilter(s.cfg.Site, s.cfg.Zone, canonical.KindStatus), s.onStatus); err != nil {
		return err
	}
	return s.bus.Subscribe(canonical.ZoneTopic(s.cfg.Site, s.cfg.Zone, canonical.ZoneTrigger), func(_ string, p []byte) {
		var t canonical.SafetyTrigger
		if err := json.Unmarshal(p, &t); err != nil {
			s.log.Error("bad trigger payload", "err", err)
			return
		}
		go func() {
			res, err := s.Trigger(ctx, t.Reason)
			if err != nil {
				s.log.Error("trigger failed", "err", err)
				return
			}
			b, _ := json.Marshal(res)
			if err := s.bus.Publish(canonical.ZoneTopic(s.cfg.Site, s.cfg.Zone, canonical.ZoneResult), b, false); err != nil {
				s.log.Error("publish result", "err", err)
			}
		}()
	})
}

// Trigger broadcasts the E-Stop and waits until every live device reports
// Stopped (telemetry received after the trigger) or the timeout expires.
func (s *Supervisor) Trigger(ctx context.Context, reason string) (canonical.SafetyResult, error) {
	start := s.now()
	targets, baseSeq := s.targets(start)

	payload, _ := json.Marshal(canonical.EStop{Zone: s.cfg.Zone, Reason: reason, Timestamp: start.UTC()})
	if err := s.bus.Publish(canonical.ZoneTopic(s.cfg.Site, s.cfg.Zone, canonical.ZoneEStop), payload, false); err != nil {
		return canonical.SafetyResult{}, fmt.Errorf("safety: publish estop: %w", err)
	}

	wctx, cancel := context.WithTimeout(ctx, s.cfg.Timeout)
	defer cancel()
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	for {
		pending := s.pending(targets, baseSeq)
		if len(pending) == 0 || wctx.Err() != nil {
			return canonical.SafetyResult{
				Zone: s.cfg.Zone, Reason: reason, Total: len(targets), Stopped: len(targets) - len(pending),
				Pending: pending, ElapsedMS: s.now().Sub(start).Milliseconds(),
				Complete: len(pending) == 0, Timestamp: s.now().UTC(),
			}, nil
		}
		select {
		case <-wctx.Done():
		case <-tick.C:
		}
	}
}

func (s *Supervisor) onTelemetry(topic string, p []byte) {
	ref, _, err := canonical.ParseDeviceTopic(topic)
	var t canonical.Telemetry
	if err != nil || json.Unmarshal(p, &t) != nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.state(ref.ID)
	s.seq++
	// Stale telemetry can never confirm that a device has stopped.
	st.offline, st.stopped, st.seenAt, st.seq = false, t.Stopped && !t.Stale, s.now(), s.seq
}

func (s *Supervisor) onStatus(topic string, p []byte) {
	ref, _, err := canonical.ParseDeviceTopic(topic)
	var st canonical.Status
	if err != nil || json.Unmarshal(p, &st) != nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.state(ref.ID).offline = st.Presence == canonical.PresenceOffline
}

func (s *Supervisor) state(id string) *devState {
	d, ok := s.devs[id]
	if !ok {
		d = &devState{}
		s.devs[id] = d
	}
	return d
}

// targets lists devices that are online and recently seen.
func (s *Supervisor) targets(now time.Time) ([]string, uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var ids []string
	for id, d := range s.devs {
		if !d.offline && !d.seenAt.IsZero() && now.Sub(d.seenAt) <= s.cfg.StaleAfter {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	return ids, s.seq
}

func (s *Supervisor) pending(targets []string, afterSeq uint64) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for _, id := range targets {
		d := s.devs[id]
		if d.offline {
			continue // dropped off the bus: cannot confirm, cannot command
		}
		if d.seq <= afterSeq || !d.stopped {
			out = append(out, id)
		}
	}
	return out
}
