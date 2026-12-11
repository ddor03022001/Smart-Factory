package adaptersdk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"smartfactory/pkg/bus"
	"smartfactory/pkg/canonical"
)

// Runner binds one Adapter to the bus: it consumes commands, publishes acks,
// telemetry and presence, and applies zone E-Stop broadcasts immediately.
type Runner struct {
	adapter  Adapter
	bus      bus.Bus
	ref      canonical.DeviceRef
	interval time.Duration
	log      *slog.Logger
}

// NewRunner validates the adapter identity and telemetry interval.
func NewRunner(a Adapter, b bus.Bus, interval time.Duration, log *slog.Logger) (*Runner, error) {
	ref := a.Ref()
	if err := ref.Validate(); err != nil {
		return nil, err
	}
	if interval <= 0 {
		return nil, errors.New("adaptersdk: telemetry interval must be > 0")
	}
	if log == nil {
		log = slog.Default()
	}
	return &Runner{adapter: a, bus: b, ref: ref, interval: interval, log: log.With("device", ref.ID)}, nil
}

// Run blocks until ctx is cancelled. On a graceful stop it publishes OFFLINE.
func (r *Runner) Run(ctx context.Context) error {
	if err := r.adapter.Connect(ctx); err != nil {
		return fmt.Errorf("adaptersdk: connect %s: %w", r.ref.ID, err)
	}
	defer r.adapter.Close()

	if err := r.bus.Subscribe(r.ref.Topic(canonical.KindCmd), func(_ string, p []byte) {
		r.onCommand(ctx, p)
	}); err != nil {
		return err
	}
	if err := r.bus.Subscribe(canonical.ZoneTopic(r.ref.Site, r.ref.Zone, canonical.ZoneEStop), func(string, []byte) {
		r.estop("zone estop")
	}); err != nil {
		return err
	}
	if err := r.publishStatus(canonical.PresenceOnline); err != nil {
		return err
	}

	t := time.NewTicker(r.interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return r.publishStatus(canonical.PresenceOffline)
		case <-t.C:
			r.publishTelemetry()
		}
	}
}

func (r *Runner) onCommand(ctx context.Context, payload []byte) {
	var cmd canonical.Command
	if err := json.Unmarshal(payload, &cmd); err != nil {
		r.ack("", false, "malformed payload")
		return
	}
	if err := cmd.Validate(); err != nil {
		r.ack(cmd.CommandID, false, err.Error())
		return
	}
	if cmd.DeviceID != r.ref.ID {
		r.ack(cmd.CommandID, false, "deviceId mismatch")
		return
	}
	if cmd.Type == canonical.CmdEStop {
		r.estop("command " + cmd.CommandID)
		r.ack(cmd.CommandID, true, "")
		return
	}
	if err := r.adapter.Execute(ctx, cmd); err != nil {
		r.ack(cmd.CommandID, false, err.Error())
		return
	}
	r.ack(cmd.CommandID, true, "")
	r.publishTelemetry()
}

// estop is the fast path: stop first, then report immediately.
func (r *Runner) estop(why string) {
	if err := r.adapter.EmergencyStop(); err != nil {
		r.log.Error("emergency stop failed", "why", why, "err", err)
	}
	r.publishTelemetry()
}

func (r *Runner) ack(commandID string, ok bool, reason string) {
	r.publish(canonical.KindAck, canonical.Ack{
		CommandID: commandID, DeviceID: r.ref.ID, Accepted: ok, Reason: reason, Timestamp: time.Now().UTC(),
	}, false)
}

func (r *Runner) publishTelemetry() {
	t := r.adapter.Snapshot()
	t.DeviceID = r.ref.ID
	t.Timestamp = time.Now().UTC()
	r.publish(canonical.KindTelemetry, t, false)
}

func (r *Runner) publishStatus(p canonical.Presence) error {
	return r.publish(canonical.KindStatus, canonical.Status{
		DeviceID: r.ref.ID, Presence: p, Timestamp: time.Now().UTC(),
	}, true)
}

func (r *Runner) publish(k canonical.Kind, v any, retain bool) error {
	b, err := json.Marshal(v)
	if err != nil {
		r.log.Error("marshal", "kind", k, "err", err)
		return err
	}
	if err := r.bus.Publish(r.ref.Topic(k), b, retain); err != nil {
		r.log.Error("publish", "kind", k, "err", err)
		return err
	}
	return nil
}
