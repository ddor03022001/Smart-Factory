package adaptersdk_test

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"smartfactory/pkg/adaptersdk"
	"smartfactory/pkg/bus/membus"
	"smartfactory/pkg/canonical"
	"smartfactory/test/testutil"
)

var ref = canonical.DeviceRef{Site: "S", Zone: "Z", Class: "stub", ID: "DEV1"}

// stubAdapter keeps pkg/adaptersdk tests self-contained without depending on simulators/.
type stubAdapter struct {
	ref    canonical.DeviceRef
	mu     sync.Mutex
	x      float64
	moving bool
	estop  bool
}

func (s *stubAdapter) Ref() canonical.DeviceRef        { return s.ref }
func (s *stubAdapter) Connect(context.Context) error   { return nil }
func (s *stubAdapter) Close() error                    { return nil }
func (s *stubAdapter) EmergencyStop() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.estop, s.moving = true, false
	return nil
}

func (s *stubAdapter) Execute(_ context.Context, c canonical.Command) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c.Type == canonical.CmdResume {
		s.estop = false
		return nil
	}
	if s.estop {
		return errors.New("latched in estop")
	}
	switch c.Type {
	case canonical.CmdMove:
		s.x, _ = c.Float("x")
		s.moving = true
	case canonical.CmdStop:
		s.moving = false
	default:
		return errors.New("unsupported")
	}
	return nil
}

func (s *stubAdapter) Snapshot() canonical.Telemetry {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := canonical.StatusIdle
	switch {
	case s.estop:
		st = canonical.StatusEStop
	case s.moving:
		st = canonical.StatusBusy
	}
	return canonical.Telemetry{DeviceID: s.ref.ID, Status: st, XMM: s.x, Battery: 100, Stopped: !s.moving}
}

func startRunner(t *testing.T, hub *membus.Hub) (cancel func(), done <-chan error) {
	t.Helper()
	r, err := adaptersdk.NewRunner(&stubAdapter{ref: ref}, hub.Connect(adaptersdk.WillFor(ref)), 20*time.Millisecond, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, c := context.WithCancel(context.Background())
	ch := make(chan error, 1)
	go func() { ch <- r.Run(ctx) }()
	return c, ch
}

func send(t *testing.T, c *membus.Client, cmd canonical.Command) {
	t.Helper()
	b, _ := json.Marshal(cmd)
	if err := c.Publish(ref.Topic(canonical.KindCmd), b, false); err != nil {
		t.Fatal(err)
	}
}

func acks(c *testutil.Collector) []canonical.Ack {
	var out []canonical.Ack
	for _, m := range c.All() {
		var a canonical.Ack
		if json.Unmarshal(m.Payload, &a) == nil {
			out = append(out, a)
		}
	}
	return out
}

func TestNewRunnerValidation(t *testing.T) {
	hub := membus.NewHub()
	bad := &stubAdapter{ref: canonical.DeviceRef{Site: "S", Zone: "Z/1", Class: "c", ID: "i"}}
	if _, err := adaptersdk.NewRunner(bad, hub.Connect(nil), time.Second, nil); err == nil {
		t.Error("invalid ref accepted")
	}
	if _, err := adaptersdk.NewRunner(&stubAdapter{ref: ref}, hub.Connect(nil), 0, nil); err == nil {
		t.Error("zero interval accepted")
	}
}

func TestPresenceAndGracefulOffline(t *testing.T) {
	hub := membus.NewHub()
	obs := hub.Connect(nil)
	status := testutil.Collect(t, obs, ref.Topic(canonical.KindStatus))
	cancel, done := startRunner(t, hub)

	testutil.Eventually(t, time.Second, func() bool { return len(status.All()) >= 1 }, "ONLINE status")
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("Run: %v", err)
	}
	msgs := status.All()
	var first, last canonical.Status
	_ = json.Unmarshal(msgs[0].Payload, &first)
	_ = json.Unmarshal(msgs[len(msgs)-1].Payload, &last)
	if first.Presence != canonical.PresenceOnline || last.Presence != canonical.PresenceOffline {
		t.Fatalf("presence sequence %s ... %s", first.Presence, last.Presence)
	}
}

func TestCommandAckAndTelemetry(t *testing.T) {
	hub := membus.NewHub()
	obs := hub.Connect(nil)
	ackC := testutil.Collect(t, obs, ref.Topic(canonical.KindAck))
	telC := testutil.Collect(t, obs, ref.Topic(canonical.KindTelemetry))
	cancel, _ := startRunner(t, hub)
	defer cancel()
	testutil.Eventually(t, time.Second, func() bool { return len(telC.All()) > 0 }, "first telemetry")

	send(t, obs, canonical.Command{CommandID: "ok1", DeviceID: "DEV1", Type: canonical.CmdMove, Params: map[string]any{"x": 100, "y": 0}})
	send(t, obs, canonical.Command{CommandID: "bad1", DeviceID: "DEV1", Type: canonical.CmdMove})
	send(t, obs, canonical.Command{CommandID: "wrong", DeviceID: "OTHER", Type: canonical.CmdStop})

	testutil.Eventually(t, time.Second, func() bool { return len(acks(ackC)) >= 3 }, "3 acks")
	got := map[string]bool{}
	for _, a := range acks(ackC) {
		got[a.CommandID] = a.Accepted
	}
	if !got["ok1"] || got["bad1"] || got["wrong"] {
		t.Fatalf("acks = %v", got)
	}
	testutil.Eventually(t, time.Second, func() bool {
		ms := telC.All()
		var tl canonical.Telemetry
		_ = json.Unmarshal(ms[len(ms)-1].Payload, &tl)
		return tl.XMM == 100 && !tl.Stopped
	}, "telemetry reflects MOVE")
}

func TestMalformedPayloadIsRejected(t *testing.T) {
	hub := membus.NewHub()
	obs := hub.Connect(nil)
	ackC := testutil.Collect(t, obs, ref.Topic(canonical.KindAck))
	status := testutil.Collect(t, obs, ref.Topic(canonical.KindStatus))
	cancel, _ := startRunner(t, hub)
	defer cancel()
	testutil.Eventually(t, time.Second, func() bool { return len(status.All()) >= 1 }, "runner online")
	_ = obs.Publish(ref.Topic(canonical.KindCmd), []byte("{not json"), false)
	testutil.Eventually(t, time.Second, func() bool { return len(acks(ackC)) == 1 && !acks(ackC)[0].Accepted }, "reject ack")
}

func TestZoneEStopStopsDeviceImmediately(t *testing.T) {
	hub := membus.NewHub()
	obs := hub.Connect(nil)
	telC := testutil.Collect(t, obs, ref.Topic(canonical.KindTelemetry))
	status := testutil.Collect(t, obs, ref.Topic(canonical.KindStatus))
	cancel, _ := startRunner(t, hub)
	defer cancel()
	testutil.Eventually(t, time.Second, func() bool { return len(status.All()) >= 1 }, "runner online")
	send(t, obs, canonical.Command{CommandID: "m", DeviceID: "DEV1", Type: canonical.CmdMove, Params: map[string]any{"x": 100000, "y": 0}})
	testutil.Eventually(t, time.Second, func() bool {
		ms := telC.All()
		if len(ms) == 0 {
			return false
		}
		var tl canonical.Telemetry
		_ = json.Unmarshal(ms[len(ms)-1].Payload, &tl)
		return !tl.Stopped
	}, "device moving")

	before := len(telC.All())
	_ = obs.Publish(canonical.ZoneTopic("S", "Z", canonical.ZoneEStop), []byte(`{}`), false)
	msgs := telC.All()
	if len(msgs) <= before {
		t.Fatal("no telemetry published synchronously after estop")
	}
	var tl canonical.Telemetry
	_ = json.Unmarshal(msgs[len(msgs)-1].Payload, &tl)
	if tl.Status != canonical.StatusEStop || !tl.Stopped {
		t.Fatalf("telemetry after estop: %+v", tl)
	}
}

func TestWillMarksOfflineOnAbruptDrop(t *testing.T) {
	hub := membus.NewHub()
	obs := hub.Connect(nil)
	status := testutil.Collect(t, obs, ref.Topic(canonical.KindStatus))
	conn := hub.Connect(adaptersdk.WillFor(ref))
	conn.Drop()
	ms := status.All()
	if len(ms) != 1 {
		t.Fatalf("status msgs = %d", len(ms))
	}
	var st canonical.Status
	_ = json.Unmarshal(ms[0].Payload, &st)
	if st.Presence != canonical.PresenceOffline || st.DeviceID != "DEV1" {
		t.Fatalf("will = %+v", st)
	}
}

type priorityPresenceStub struct {
	ref           canonical.DeviceRef
	mu            sync.Mutex
	online        bool
	presenceCb    func(bool)
	moveStarted   chan struct{}
	releaseMove   chan struct{}
	priorityCalls []canonical.CommandType
}

func (p *priorityPresenceStub) Ref() canonical.DeviceRef      { return p.ref }
func (p *priorityPresenceStub) Connect(context.Context) error { return nil }
func (p *priorityPresenceStub) Close() error                  { return nil }
func (p *priorityPresenceStub) PriorityControl() bool         { return true }
func (p *priorityPresenceStub) Online() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.online
}
func (p *priorityPresenceStub) OnPresenceChange(fn func(bool)) {
	p.mu.Lock()
	p.presenceCb = fn
	p.mu.Unlock()
}
func (p *priorityPresenceStub) setOnline(v bool) {
	p.mu.Lock()
	p.online = v
	cb := p.presenceCb
	p.mu.Unlock()
	if cb != nil {
		cb(v)
	}
}
func (p *priorityPresenceStub) EmergencyStop() error { return nil }
func (p *priorityPresenceStub) Snapshot() canonical.Telemetry {
	return canonical.Telemetry{DeviceID: p.ref.ID, Status: canonical.StatusIdle, Battery: 100, Stopped: true}
}
func (p *priorityPresenceStub) Execute(ctx context.Context, c canonical.Command) error {
	switch c.Type {
	case canonical.CmdMove:
		select {
		case p.moveStarted <- struct{}{}:
		default:
		}
		select {
		case <-p.releaseMove:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	case canonical.CmdStop, canonical.CmdCancel, canonical.CmdPause:
		p.mu.Lock()
		p.priorityCalls = append(p.priorityCalls, c.Type)
		p.mu.Unlock()
		return nil
	default:
		return nil
	}
}

func TestPresenceSourcePublishesImmediateOfflineAndRecovery(t *testing.T) {
	hub := membus.NewHub()
	obs := hub.Connect(nil)
	status := testutil.Collect(t, obs, ref.Topic(canonical.KindStatus))

	ad := &priorityPresenceStub{ref: ref, online: true}
	r, err := adaptersdk.NewRunner(ad, hub.Connect(adaptersdk.WillFor(ref)), 50*time.Millisecond, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = r.Run(ctx) }()

	testutil.Eventually(t, time.Second, func() bool { return len(status.All()) == 1 }, "initial ONLINE")

	// Duplicate true is ignored; dropping vendor link immediately emits OFFLINE; reconnect emits ONLINE.
	ad.setOnline(true)
	ad.setOnline(false)
	testutil.Eventually(t, time.Second, func() bool { return len(status.All()) == 2 }, "immediate OFFLINE")
	ad.setOnline(true)
	testutil.Eventually(t, time.Second, func() bool { return len(status.All()) == 3 }, "recovered ONLINE")

	var seq []canonical.Presence
	for _, m := range status.All() {
		var st canonical.Status
		_ = json.Unmarshal(m.Payload, &st)
		seq = append(seq, st.Presence)
	}
	if seq[0] != canonical.PresenceOnline || seq[1] != canonical.PresenceOffline || seq[2] != canonical.PresenceOnline {
		t.Fatalf("presence sequence = %v, want [ONLINE OFFLINE ONLINE]", seq)
	}
}

func TestPriorityCommandsBypassBlockedNormalQueue(t *testing.T) {
	hub := membus.NewHub()
	obs := hub.Connect(nil)
	ackC := testutil.Collect(t, obs, ref.Topic(canonical.KindAck))
	status := testutil.Collect(t, obs, ref.Topic(canonical.KindStatus))

	ad := &priorityPresenceStub{
		ref:         ref,
		online:      true,
		moveStarted: make(chan struct{}, 1),
		releaseMove: make(chan struct{}),
	}
	r, err := adaptersdk.NewRunner(ad, hub.Connect(adaptersdk.WillFor(ref)), 50*time.Millisecond, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = r.Run(ctx) }()

	testutil.Eventually(t, time.Second, func() bool { return len(status.All()) >= 1 }, "runner online")

	// Start a slow MOVE that blocks the normal worker, plus a second queued MOVE behind it.
	send(t, obs, canonical.Command{CommandID: "m1", DeviceID: "DEV1", Type: canonical.CmdMove, Params: map[string]any{"locationId": "LOC-1"}})
	select {
	case <-ad.moveStarted:
	case <-time.After(time.Second):
		t.Fatal("m1 never started on normal worker")
	}
	send(t, obs, canonical.Command{CommandID: "m2", DeviceID: "DEV1", Type: canonical.CmdMove, Params: map[string]any{"locationId": "LOC-2"}})

	// Send PAUSE, STOP, and CANCEL while m1 is STILL blocked: all must ack immediately and m2 must be drained!
	send(t, obs, canonical.Command{CommandID: "p1", DeviceID: "DEV1", Type: canonical.CmdPause})
	send(t, obs, canonical.Command{CommandID: "s1", DeviceID: "DEV1", Type: canonical.CmdStop})
	send(t, obs, canonical.Command{CommandID: "c1", DeviceID: "DEV1", Type: canonical.CmdCancel})

	testutil.Eventually(t, time.Second, func() bool {
		got := map[string]canonical.Ack{}
		for _, a := range acks(ackC) {
			got[a.CommandID] = a
		}
		return got["p1"].Accepted && got["s1"].Accepted && got["c1"].Accepted && !got["m2"].Accepted && got["m2"].CommandID == "m2"
	}, "priority commands acked and queued m2 drained before m1 unblocks")

	close(ad.releaseMove)
	testutil.Eventually(t, time.Second, func() bool {
		for _, a := range acks(ackC) {
			if a.CommandID == "m1" && a.Accepted {
				return true
			}
		}
		return false
	}, "m1 acked after unblock")
}
