package adaptersdk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"smartfactory/pkg/bus"
	"smartfactory/pkg/canonical"
)

const normalQueueSize = 32

// Runner binds one Adapter to the bus: it consumes commands, publishes acks,
// telemetry and presence, and applies zone E-Stop broadcasts immediately.
type Runner struct {
	adapter  Adapter
	bus      bus.Bus
	ref      canonical.DeviceRef
	interval time.Duration
	log      *slog.Logger

	presMu     sync.Mutex
	presActive bool
	presKnown  bool
	presOnline bool

	usePriority bool
	normalCh    chan canonical.Command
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
	ps, hasPresence := r.adapter.(PresenceSource)
	if hasPresence {
		ps.OnPresenceChange(r.onPresenceChange)
	}
	if pa, ok := r.adapter.(PriorityAdapter); ok && pa.PriorityControl() {
		r.usePriority = true
		r.normalCh = make(chan canonical.Command, normalQueueSize)
	}

	if err := r.adapter.Connect(ctx); err != nil {
		return fmt.Errorf("adaptersdk: connect %s: %w", r.ref.ID, err)
	}
	defer r.adapter.Close()

	var wg sync.WaitGroup
	if r.usePriority {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r.normalWorker(ctx)
		}()
	}

	if err := r.bus.Subscribe(r.ref.Topic(canonical.KindCmd), func(_ string, p []byte) {
		r.onCommand(ctx, p)
	}); err != nil {
		return err
	}
	if err := r.bus.Subscribe(canonical.ZoneTopic(r.ref.Site, r.ref.Zone, canonical.ZoneEStop), func(string, []byte) {
		r.drainQueue("aborted by zone estop")
		r.estop("zone estop")
	}); err != nil {
		return err
	}

	initialOnline := true
	if hasPresence {
		initialOnline = ps.Online()
	}
	if err := r.activatePresence(initialOnline); err != nil {
		return err
	}

	t := time.NewTicker(r.interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			err := r.deactivatePresence()
			wg.Wait()
			return err
		case <-t.C:
			r.publishTelemetry()
		}
	}
}

func (r *Runner) normalWorker(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case cmd := <-r.normalCh:
			if ctx.Err() != nil {
				return
			}
			r.execAndAck(ctx, cmd)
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
		r.drainQueue("aborted by emergency stop")
		r.estop("command " + cmd.CommandID)
		r.ack(cmd.CommandID, true, "")
		return
	}
	if !r.usePriority || isPriorityCommand(cmd.Type) {
		if r.usePriority && (cmd.Type == canonical.CmdStop || cmd.Type == canonical.CmdCancel) {
			r.drainQueue("aborted by " + string(cmd.Type))
		}
		r.execAndAck(ctx, cmd)
		return
	}
	select {
	case r.normalCh <- cmd:
	default:
		r.ack(cmd.CommandID, false, "command queue full")
	}
}

func (r *Runner) execAndAck(ctx context.Context, cmd canonical.Command) {
	if err := r.adapter.Execute(ctx, cmd); err != nil {
		r.ack(cmd.CommandID, false, err.Error())
		return
	}
	r.ack(cmd.CommandID, true, "")
	r.publishTelemetry()
}

func (r *Runner) drainQueue(reason string) {
	if r.normalCh == nil {
		return
	}
	for {
		select {
		case dropped := <-r.normalCh:
			r.ack(dropped.CommandID, false, reason)
		default:
			return
		}
	}
}

func isPriorityCommand(t canonical.CommandType) bool {
	switch t {
	case canonical.CmdEStop, canonical.CmdStop, canonical.CmdCancel, canonical.CmdPause:
		return true
	default:
		return false
	}
}

func (r *Runner) activatePresence(online bool) error {
	r.presMu.Lock()
	defer r.presMu.Unlock()
	r.presActive = true
	r.presKnown = true
	r.presOnline = online
	p := canonical.PresenceOffline
	if online {
		p = canonical.PresenceOnline
	}
	return r.publishStatus(p)
}

func (r *Runner) deactivatePresence() error {
	r.presMu.Lock()
	defer r.presMu.Unlock()
	r.presActive = false
	r.presKnown = true
	r.presOnline = false
	return r.publishStatus(canonical.PresenceOffline)
}

func (r *Runner) onPresenceChange(online bool) {
	r.presMu.Lock()
	defer r.presMu.Unlock()
	if !r.presActive || (r.presKnown && r.presOnline == online) {
		return
	}
	r.presKnown = true
	r.presOnline = online
	p := canonical.PresenceOffline
	if online {
		p = canonical.PresenceOnline
	}
	if err := r.publishStatus(p); err != nil {
		r.log.Error("publish presence failed", "presence", p, "err", err)
	}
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
