package e2e

import (
	"context"
	"encoding/json"
	"io"
	"math"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"smartfactory/internal/adapters/seer"
	"smartfactory/internal/api"
	"smartfactory/internal/registry"
	"smartfactory/internal/safety"
	"smartfactory/pkg/adaptersdk"
	"smartfactory/pkg/bus/membus"
	"smartfactory/pkg/canonical"
	"smartfactory/test/testutil"
)

// fakeSEERRobot is an in-process 5-port SEER/RBK binary TCP server used for fast,
// deterministic E2E tests on membus without Docker or external binaries.
type fakeSEERRobot struct {
	listeners   map[seer.Channel]net.Listener
	ports       map[seer.Channel]int
	wg          sync.WaitGroup
	closeOnce   sync.Once
	closed      chan struct{}
	unhangChMu  sync.Mutex
	hungStatus  bool
	unhangCh    chan struct{}
	activeConns atomic.Int64

	connMu sync.Mutex
	conns  map[net.Conn]struct{}

	mu          sync.Mutex
	status      seer.StatusAll1
	emergency   seer.EmergencyResp
	taskStatus  seer.TaskStatusResp
	pollCount   int64
	moveCount   int
	pauseCount  int
	resumeCount int
	cancelCount int
	stopCount   int
	softCount   int
}

func startFakeSEERRobot(t *testing.T) *fakeSEERRobot {
	t.Helper()
	r := &fakeSEERRobot{
		listeners: map[seer.Channel]net.Listener{},
		ports:     map[seer.Channel]int{},
		closed:    make(chan struct{}),
		conns:     map[net.Conn]struct{}{},
		status: seer.StatusAll1{
			X: 1.2, Y: -0.8, Angle: math.Pi / 2,
			BatteryLevel:   0.88,
			CurrentStation: "LM1",
			IsStop:         true,
			TaskStatus:     seer.TaskStatusNone,
		},
	}
	roles := []seer.Channel{seer.ChanStatus, seer.ChanControl, seer.ChanNavigation, seer.ChanConfig, seer.ChanOther}
	for _, role := range roles {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			r.Close()
			t.Fatalf("listen %s: %v", role, err)
		}
		r.listeners[role] = ln
		r.ports[role] = ln.Addr().(*net.TCPAddr).Port
		r.wg.Add(1)
		go r.acceptLoop(role, ln)
	}
	t.Cleanup(r.Close)
	return r
}

func (r *fakeSEERRobot) clientConfig() seer.ClientConfig {
	return seer.ClientConfig{
		Host:           "127.0.0.1",
		StatusPort:     r.ports[seer.ChanStatus],
		ControlPort:    r.ports[seer.ChanControl],
		NavigationPort: r.ports[seer.ChanNavigation],
		ConfigPort:     r.ports[seer.ChanConfig],
		OtherPort:      r.ports[seer.ChanOther],
		DialTimeout:    500 * time.Millisecond,
		ReadTimeout:    800 * time.Millisecond,
		WriteTimeout:   500 * time.Millisecond,
		BackoffMin:     10 * time.Millisecond,
		BackoffMax:     40 * time.Millisecond,
	}
}

func (r *fakeSEERRobot) Close() {
	r.closeOnce.Do(func() {
		r.SetHungStatus(false)
		close(r.closed)
		for _, ln := range r.listeners {
			_ = ln.Close()
		}
		r.DisconnectAll()
	})
	r.wg.Wait()
}

func (r *fakeSEERRobot) DisconnectAll() {
	r.connMu.Lock()
	list := make([]net.Conn, 0, len(r.conns))
	for c := range r.conns {
		list = append(list, c)
	}
	r.connMu.Unlock()
	for _, c := range list {
		_ = c.Close()
	}
}

func (r *fakeSEERRobot) ActiveConns() int64 { return r.activeConns.Load() }

func (r *fakeSEERRobot) PollCount() int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.pollCount
}

func (r *fakeSEERRobot) SetHungStatus(hung bool) {
	r.unhangChMu.Lock()
	defer r.unhangChMu.Unlock()
	if hung {
		if !r.hungStatus {
			r.hungStatus = true
			r.unhangCh = make(chan struct{})
		}
		return
	}
	if r.hungStatus {
		r.hungStatus = false
		close(r.unhangCh)
		r.unhangCh = nil
	}
}

func (r *fakeSEERRobot) SetDriverEmc(active bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.emergency.DriverEmc = active
	r.status.DriverEmc = active
}

func (r *fakeSEERRobot) SetIdle() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.status.TaskStatus = seer.TaskStatusCompleted
	r.status.IsStop = true
	r.status.VX, r.status.VY, r.status.W = 0, 0, 0
	r.taskStatus.Package.TaskStatusList = nil
}

func (r *fakeSEERRobot) SetRunningMission(target string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.status.TaskStatus = seer.TaskStatusRunning
	r.status.TargetID = target
	r.status.IsStop = false
	r.status.VX = 0.65
	r.taskStatus.Package.TargetName = target
	r.taskStatus.Package.TaskStatusList = []seer.TaskStatusItem{{TaskID: "nav-reconcile", Status: seer.TaskStatusRunning}}
}

func (r *fakeSEERRobot) counts() (moves, pauses, resumes, cancels, stops, softs int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.moveCount, r.pauseCount, r.resumeCount, r.cancelCount, r.stopCount, r.softCount
}

func (r *fakeSEERRobot) acceptLoop(role seer.Channel, ln net.Listener) {
	defer r.wg.Done()
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		r.connMu.Lock()
		r.conns[c] = struct{}{}
		r.connMu.Unlock()
		r.activeConns.Add(1)
		r.wg.Add(1)
		go r.handleConn(role, c)
	}
}

func (r *fakeSEERRobot) handleConn(role seer.Channel, c net.Conn) {
	defer func() {
		r.connMu.Lock()
		delete(r.conns, c)
		r.connMu.Unlock()
		_ = c.Close()
		r.activeConns.Add(-1)
		r.wg.Done()
	}()

	fr := seer.NewFrameReader(c, seer.DefaultMaxBodyBytes)
	for {
		frame, err := fr.ReadFrame()
		if err != nil {
			if err != io.EOF {
				return
			}
			return
		}
		if role == seer.ChanStatus {
			r.unhangChMu.Lock()
			hung := r.hungStatus
			waitCh := r.unhangCh
			r.unhangChMu.Unlock()
			if hung && waitCh != nil {
				// Keep TCP open while silently withholding response (simulates hung controller).
				select {
				case <-waitCh:
				case <-r.closed:
					return
				}
			}
		}

		resBody := r.dispatch(frame.MsgType, frame.Body)
		if err := seer.WriteFrame(c, seer.ResponseID(frame.MsgType), frame.Seq, resBody); err != nil {
			return
		}
	}
}

func (r *fakeSEERRobot) dispatch(reqID uint16, body []byte) []byte {
	r.mu.Lock()
	defer r.mu.Unlock()
	switch reqID {
	case seer.ReqRobotStatusAll1:
		r.pollCount++
		b, _ := json.Marshal(r.status)
		return b
	case seer.ReqEmergency:
		b, _ := json.Marshal(r.emergency)
		return b
	case seer.ReqTaskStatus:
		b, _ := json.Marshal(r.taskStatus)
		return b
	case seer.ReqPureFixedPath:
		var req seer.PureFixedPathReq
		_ = json.Unmarshal(body, &req)
		if req.ID == "LM_MISSING" {
			b, _ := json.Marshal(seer.BaseResp{RetCode: 40011, ErrMsg: "station not found"})
			return b
		}
		r.moveCount++
		r.status.TaskStatus = seer.TaskStatusRunning
		r.status.TargetID = req.ID
		r.status.IsStop = false
		r.status.VX = 0.65
		r.taskStatus.Package.TargetName = req.ID
		r.taskStatus.Package.TaskStatusList = []seer.TaskStatusItem{{TaskID: "nav-1", Status: seer.TaskStatusRunning}}
		b, _ := json.Marshal(seer.BaseResp{RetCode: 0})
		return b
	case seer.ReqPauseNavigation:
		r.pauseCount++
		r.status.TaskStatus = seer.TaskStatusSuspended
		r.status.IsStop = true
		r.status.VX = 0
		r.taskStatus.Package.TaskStatusList = []seer.TaskStatusItem{{TaskID: "nav-1", Status: seer.TaskStatusSuspended}}
		b, _ := json.Marshal(seer.BaseResp{RetCode: 0})
		return b
	case seer.ReqResumeNavigate:
		r.resumeCount++
		r.status.TaskStatus = seer.TaskStatusRunning
		r.status.IsStop = false
		r.status.VX = 0.65
		r.taskStatus.Package.TaskStatusList = []seer.TaskStatusItem{{TaskID: "nav-1", Status: seer.TaskStatusRunning}}
		b, _ := json.Marshal(seer.BaseResp{RetCode: 0})
		return b
	case seer.ReqCancelNavigate:
		r.cancelCount++
		r.status.TaskStatus = seer.TaskStatusCanceled
		r.status.IsStop = true
		r.status.VX = 0
		r.taskStatus.Package.TaskStatusList = nil
		b, _ := json.Marshal(seer.BaseResp{RetCode: 0})
		return b
	case seer.ReqStopRobot:
		r.stopCount++
		r.status.IsStop = true
		r.status.VX, r.status.VY, r.status.W = 0, 0, 0
		r.status.TaskStatus = seer.TaskStatusCanceled
		r.taskStatus.Package.TaskStatusList = nil
		b, _ := json.Marshal(seer.BaseResp{RetCode: 0})
		return b
	case seer.ReqSoftEmergency:
		var req seer.SoftEmergencyReq
		_ = json.Unmarshal(body, &req)
		r.softCount++
		r.emergency.SoftEmc = req.Status
		r.status.SoftEmc = req.Status
		// Mirror real SEER 1100 combined emergency flag (s.Emergency || s.SoftEmc).
		r.status.Emergency = r.emergency.Emergency || req.Status
		if req.Status {
			r.status.IsStop = true
			r.status.VX, r.status.VY, r.status.W = 0, 0, 0
		}
		b, _ := json.Marshal(seer.BaseResp{RetCode: 0})
		return b
	default:
		b, _ := json.Marshal(seer.BaseResp{RetCode: 0})
		return b
	}
}

type runningSEERAdapter struct {
	adapter  *seer.Adapter
	busConn  *membus.Client
	cancel   context.CancelFunc
	done     chan struct{}
	stopOnce sync.Once
}

func (ra *runningSEERAdapter) stop(t *testing.T) {
	t.Helper()
	ra.stopOnce.Do(func() {
		ra.cancel()
		select {
		case <-ra.done:
		case <-time.After(3 * time.Second):
			t.Fatal("timeout waiting for SEER adapter runner to exit")
		}
		_ = ra.busConn.Close()
		_ = ra.adapter.Close()
	})
}

func startSEERAdapterOnHub(
	t *testing.T,
	hub *membus.Hub,
	ref canonical.DeviceRef,
	clientCfg seer.ClientConfig,
	statePath string,
	bindings *seer.BindingsStore,
	pollInterval, staleAfter, telemInterval time.Duration,
) *runningSEERAdapter {
	t.Helper()
	st, _ := seer.OpenStateStore(statePath)
	cl, err := seer.NewClient(clientCfg)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	ad, err := seer.NewAdapter(seer.AdapterConfig{
		Ref:          ref,
		PollInterval: pollInterval,
		StaleAfter:   staleAfter,
	}, cl, bindings, st, nil)
	if err != nil {
		t.Fatalf("NewAdapter: %v", err)
	}
	conn := hub.Connect(adaptersdk.WillFor(ref))
	runner, err := adaptersdk.NewRunner(ad, conn, telemInterval, nil)
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = runner.Run(ctx)
	}()
	ra := &runningSEERAdapter{adapter: ad, busConn: conn, cancel: cancel, done: done}
	t.Cleanup(func() { ra.stop(t) })
	return ra
}

func postCommandJSON(t *testing.T, srvURL, devID, body string) (int, string) {
	t.Helper()
	resp, err := http.Post(srvURL+"/api/v1/devices/"+devID+"/commands", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out struct {
		CommandID string `json:"commandId"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out.CommandID
}

func waitAckByID(t *testing.T, acks *testutil.Collector, cmdID string) canonical.Ack {
	t.Helper()
	var found canonical.Ack
	testutil.Eventually(t, 3*time.Second, func() bool {
		for _, m := range acks.All() {
			var a canonical.Ack
			if json.Unmarshal(m.Payload, &a) == nil && a.CommandID == cmdID {
				found = a
				return true
			}
		}
		return false
	}, "ack for commandId="+cmdID)
	return found
}

func TestSEERFullLifecycleThroughRESTAndSafetySupervisor(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	robot := startFakeSEERRobot(t)
	hub := membus.NewHub()
	reg := registry.New()
	if err := reg.Watch(hub.Connect(nil)); err != nil {
		t.Fatal(err)
	}
	sup, err := safety.New(safety.Config{Site: site, Zone: zone, Timeout: 2 * time.Second, StaleAfter: time.Minute}, hub.Connect(nil), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := sup.Start(ctx); err != nil {
		t.Fatal(err)
	}
	srv := newHTTPServer(t, api.New(site, reg, hub.Connect(nil)))

	ref := canonical.DeviceRef{Site: site, Zone: zone, Class: "amr", ID: "VAMR-001"}
	bindings, _ := seer.NewStaticBindings(map[string]string{
		"PORT-HANDOVER-01": "LM1",
		"AMR-STN-04":       "LM17",
		"BAD-STATION":      "LM_MISSING",
	})
	statePath := filepath.Join(t.TempDir(), "state.json") // missing initially -> starts fail-safe latched!

	acks := testutil.Collect(t, hub.Connect(nil), ref.Topic(canonical.KindAck))
	results := testutil.Collect(t, hub.Connect(nil), canonical.ZoneTopic(site, zone, canonical.ZoneResult))

	startSEERAdapterOnHub(t, hub, ref, robot.clientConfig(), statePath, bindings, 25*time.Millisecond, time.Second, 20*time.Millisecond)

	testutil.Eventually(t, 2*time.Second, func() bool {
		d, ok := reg.Get(ref.ID)
		return ok && d.Online && d.Telemetry != nil && d.Telemetry.Status == canonical.StatusEStop && d.Telemetry.XMM == 1200 && d.Telemetry.YMM == -800
	}, "VAMR-001 online in fail-safe latched state with local mm coords")

	// 1. Missing state file -> starts latched -> MOVE rejected until explicit RESUME.
	code, cmdID := postCommandJSON(t, srv.URL, ref.ID, `{"type":"MOVE","params":{"locationId":"AMR-STN-04"}}`)
	if code != http.StatusAccepted {
		t.Fatalf("MOVE code = %d", code)
	}
	if ack := waitAckByID(t, acks, cmdID); ack.Accepted {
		t.Fatalf("MOVE accepted while latched: %+v", ack)
	}

	// 2. Explicit RESUME releases software E-Stop latch.
	_, cmdID = postCommandJSON(t, srv.URL, ref.ID, `{"type":"RESUME"}`)
	if ack := waitAckByID(t, acks, cmdID); !ack.Accepted {
		t.Fatalf("RESUME rejected: %+v", ack)
	}
	testutil.Eventually(t, 2*time.Second, func() bool {
		d, _ := reg.Get(ref.ID)
		return d.Telemetry != nil && d.Telemetry.Status == canonical.StatusIdle && d.Telemetry.Stopped
	}, "VAMR-001 reaches IDLE and Stopped=true after RESUME")

	// 3. Unknown locationId rejected without dispatching to robot.
	_, cmdID = postCommandJSON(t, srv.URL, ref.ID, `{"type":"MOVE","params":{"locationId":"UNKNOWN_LOC"}}`)
	if ack := waitAckByID(t, acks, cmdID); ack.Accepted || !strings.Contains(ack.Reason, seer.ErrUnknownLocation.Error()) {
		t.Fatalf("unknown location ack = %+v", ack)
	}

	// 4. Non-zero ret_code from robot propagates error code in rejected ack.
	_, cmdID = postCommandJSON(t, srv.URL, ref.ID, `{"type":"MOVE","params":{"locationId":"BAD-STATION"}}`)
	if ack := waitAckByID(t, acks, cmdID); ack.Accepted || !strings.Contains(ack.Reason, "40011") {
		t.Fatalf("ret_code 40011 ack = %+v", ack)
	}

	// 5. Valid MOVE -> PAUSE -> RESUME -> CANCEL lifecycle.
	_, cmdID = postCommandJSON(t, srv.URL, ref.ID, `{"type":"MOVE","params":{"locationId":"AMR-STN-04"}}`)
	if ack := waitAckByID(t, acks, cmdID); !ack.Accepted {
		t.Fatalf("MOVE rejected: %+v", ack)
	}
	testutil.Eventually(t, 2*time.Second, func() bool {
		d, _ := reg.Get(ref.ID)
		return d.Telemetry != nil && d.Telemetry.Status == canonical.StatusBusy && !d.Telemetry.Stopped && d.Telemetry.JobState == "RUNNING"
	}, "VAMR-001 running mission")

	_, cmdID = postCommandJSON(t, srv.URL, ref.ID, `{"type":"PAUSE"}`)
	if ack := waitAckByID(t, acks, cmdID); !ack.Accepted {
		t.Fatalf("PAUSE rejected: %+v", ack)
	}
	testutil.Eventually(t, 2*time.Second, func() bool {
		d, _ := reg.Get(ref.ID)
		return d.Telemetry != nil && d.Telemetry.JobState == "PAUSED" && d.Telemetry.Stopped
	}, "VAMR-001 paused")

	_, cmdID = postCommandJSON(t, srv.URL, ref.ID, `{"type":"RESUME"}`)
	if ack := waitAckByID(t, acks, cmdID); !ack.Accepted {
		t.Fatalf("RESUME paused mission rejected: %+v", ack)
	}
	testutil.Eventually(t, 2*time.Second, func() bool {
		d, _ := reg.Get(ref.ID)
		return d.Telemetry != nil && d.Telemetry.JobState == "RUNNING" && !d.Telemetry.Stopped
	}, "VAMR-001 resumed")

	_, cmdID = postCommandJSON(t, srv.URL, ref.ID, `{"type":"CANCEL"}`)
	if ack := waitAckByID(t, acks, cmdID); !ack.Accepted {
		t.Fatalf("CANCEL rejected: %+v", ack)
	}
	testutil.Eventually(t, 2*time.Second, func() bool {
		d, _ := reg.Get(ref.ID)
		return d.Telemetry != nil && d.Telemetry.JobState == "CANCELED" && d.Telemetry.Stopped
	}, "VAMR-001 canceled")

	// 6. Start a new MOVE then trigger Zone E-Stop via REST -> safety-supervisor confirms stopped.
	_, cmdID = postCommandJSON(t, srv.URL, ref.ID, `{"type":"MOVE","params":{"locationId":"AMR-STN-04"}}`)
	if ack := waitAckByID(t, acks, cmdID); !ack.Accepted {
		t.Fatalf("second MOVE rejected: %+v", ack)
	}
	testutil.Eventually(t, 2*time.Second, func() bool {
		d, _ := reg.Get(ref.ID)
		return d.Telemetry != nil && !d.Telemetry.Stopped
	}, "VAMR-001 moving before E-Stop")

	resp, err := http.Post(srv.URL+"/api/v1/zones/"+zone+"/estop", "application/json", strings.NewReader(`{"reason":"e2e safety check"}`))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("estop status = %d", resp.StatusCode)
	}
	testutil.Eventually(t, 2*time.Second, func() bool { return len(results.All()) == 1 }, "safety result published")
	var sres canonical.SafetyResult
	_ = json.Unmarshal(results.All()[0].Payload, &sres)
	if !sres.Complete || sres.Total != 1 || sres.Stopped != 1 {
		t.Fatalf("safety result = %+v", sres)
	}
}

func TestSEERRestartMidTaskCorruptStateDuplicateCommandAndHardwareEStop(t *testing.T) {
	robot := startFakeSEERRobot(t)
	hub := membus.NewHub()
	reg := registry.New()
	if err := reg.Watch(hub.Connect(nil)); err != nil {
		t.Fatal(err)
	}

	ref := canonical.DeviceRef{Site: site, Zone: zone, Class: "amr", ID: "VAMR-001"}
	bindings, _ := seer.NewStaticBindings(map[string]string{
		"PORT-HANDOVER-01": "LM1",
		"AMR-STN-04":       "LM17",
	})
	dir := t.TempDir()
	statePath := filepath.Join(dir, "state.json")

	cmdBus := hub.Connect(nil)
	acks := testutil.Collect(t, hub.Connect(nil), ref.Topic(canonical.KindAck))
	sendCmd := func(cmd canonical.Command) canonical.Ack {
		cmd.DeviceID = ref.ID
		cmd.IssuedAt = time.Now().UTC()
		b, _ := json.Marshal(cmd)
		if err := cmdBus.Publish(ref.Topic(canonical.KindCmd), b, false); err != nil {
			t.Fatal(err)
		}
		return waitAckByID(t, acks, cmd.CommandID)
	}

	// --- Part 1: Start adapter 1, RESUME, dispatch MOVE with fixed commandId ---
	ra1 := startSEERAdapterOnHub(t, hub, ref, robot.clientConfig(), statePath, bindings, 20*time.Millisecond, time.Second, 20*time.Millisecond)
	testutil.Eventually(t, 2*time.Second, func() bool {
		d, ok := reg.Get(ref.ID)
		return ok && d.Online && d.Telemetry != nil
	}, "adapter 1 online")

	if ack := sendCmd(canonical.Command{CommandID: "resume-init", Type: canonical.CmdResume}); !ack.Accepted {
		t.Fatalf("initial RESUME rejected: %+v", ack)
	}
	if ack := sendCmd(canonical.Command{CommandID: "cmd-persist-1", Type: canonical.CmdMove, Params: map[string]any{"locationId": "AMR-STN-04"}}); !ack.Accepted {
		t.Fatalf("MOVE rejected: %+v", ack)
	}
	testutil.Eventually(t, 2*time.Second, func() bool {
		d, _ := reg.Get(ref.ID)
		return d.Telemetry != nil && d.Telemetry.Status == canonical.StatusBusy && !d.Telemetry.Stopped
	}, "robot running before adapter restart")

	// Capture robot command counts BEFORE restarting adapter mid-task.
	movesBefore, pausesBefore, resumesBefore, cancelsBefore, stopsBefore, softsBefore := robot.counts()

	// Stop adapter 1 WHILE robot is actively running!
	ra1.stop(t)

	// --- Part 2: Restart adapter 2 on the same state file while robot is still running ---
	ra2 := startSEERAdapterOnHub(t, hub, ref, robot.clientConfig(), statePath, bindings, 20*time.Millisecond, time.Second, 20*time.Millisecond)
	testutil.Eventually(t, 2*time.Second, func() bool {
		d, ok := reg.Get(ref.ID)
		return ok && d.Online && d.Telemetry != nil && d.Telemetry.Status == canonical.StatusBusy && !d.Telemetry.Stopped
	}, "restarted adapter reports honest Stopped=false while robot is still moving")

	movesAfter, pausesAfter, resumesAfter, cancelsAfter, stopsAfter, softsAfter := robot.counts()
	if movesAfter != movesBefore || pausesAfter != pausesBefore || resumesAfter != resumesBefore ||
		cancelsAfter != cancelsBefore || stopsAfter != stopsBefore || softsAfter != softsBefore {
		t.Fatalf("restarting adapter mid-task must NOT auto-issue commands: before=(%d,%d,%d,%d,%d,%d) after=(%d,%d,%d,%d,%d,%d)",
			movesBefore, pausesBefore, resumesBefore, cancelsBefore, stopsBefore, softsBefore,
			movesAfter, pausesAfter, resumesAfter, cancelsAfter, stopsAfter, softsAfter)
	}

	// --- Part 3: Robot finishes mission; re-sending SAME commandId across restart MUST be rejected ---
	robot.SetIdle()
	testutil.Eventually(t, 2*time.Second, func() bool {
		d, _ := reg.Get(ref.ID)
		return d.Telemetry != nil && d.Telemetry.Status == canonical.StatusIdle && d.Telemetry.Stopped
	}, "robot returns to idle")

	// Clear collector snapshot by using a distinct check on the newly appended ack for cmd-persist-1.
	prevAckCount := len(acks.All())
	dupCmd := canonical.Command{CommandID: "cmd-persist-1", DeviceID: ref.ID, Type: canonical.CmdMove, Params: map[string]any{"locationId": "AMR-STN-04"}, IssuedAt: time.Now().UTC()}
	b, _ := json.Marshal(dupCmd)
	if err := cmdBus.Publish(ref.Topic(canonical.KindCmd), b, false); err != nil {
		t.Fatal(err)
	}
	testutil.Eventually(t, 2*time.Second, func() bool { return len(acks.All()) > prevAckCount }, "duplicate command ack")
	var dupAck canonical.Ack
	_ = json.Unmarshal(acks.All()[len(acks.All())-1].Payload, &dupAck)
	if dupAck.Accepted || !strings.Contains(dupAck.Reason, "duplicate") {
		t.Fatalf("duplicate across restart ack = %+v, want rejected duplicate", dupAck)
	}
	if m, _, _, _, _, _ := robot.counts(); m != movesBefore {
		t.Fatalf("duplicate command triggered extra 3051: got %d want %d", m, movesBefore)
	}
	ra2.stop(t)

	// --- Part 4: Corrupt state file starts fail-safe latched & RESUME fails while driver_emc=true ---
	corruptPath := filepath.Join(dir, "corrupt.json")
	if err := os.WriteFile(corruptPath, []byte("{corrupt-json"), 0o600); err != nil {
		t.Fatal(err)
	}
	robot.SetDriverEmc(true)

	ra3 := startSEERAdapterOnHub(t, hub, ref, robot.clientConfig(), corruptPath, bindings, 20*time.Millisecond, time.Second, 20*time.Millisecond)
	testutil.Eventually(t, 2*time.Second, func() bool {
		d, ok := reg.Get(ref.ID)
		return ok && d.Online && d.Telemetry != nil && d.Telemetry.Status == canonical.StatusEStop
	}, "corrupt state file starts fail-safe latched")

	if ack := sendCmd(canonical.Command{CommandID: "move-while-corrupt-latch", Type: canonical.CmdMove, Params: map[string]any{"locationId": "AMR-STN-04"}}); ack.Accepted {
		t.Fatalf("MOVE accepted on corrupt state startup: %+v", ack)
	}

	// RESUME while robot hardware E-Stop (driver_emc=true) is active MUST be rejected and keep latch!
	if ack := sendCmd(canonical.Command{CommandID: "resume-during-hw-estop", Type: canonical.CmdResume}); ack.Accepted || !strings.Contains(ack.Reason, "hardware emergency stop") {
		t.Fatalf("RESUME during driver_emc=true ack = %+v, want hardware emergency stop rejection", ack)
	}
	if ack := sendCmd(canonical.Command{CommandID: "move-still-latched", Type: canonical.CmdMove, Params: map[string]any{"locationId": "AMR-STN-04"}}); ack.Accepted {
		t.Fatalf("MOVE accepted after rejected hardware E-Stop RESUME: %+v", ack)
	}

	// Clear physical driver_emc -> RESUME succeeds -> MOVE succeeds!
	robot.SetDriverEmc(false)
	if ack := sendCmd(canonical.Command{CommandID: "resume-after-hw-clear", Type: canonical.CmdResume}); !ack.Accepted {
		t.Fatalf("RESUME after driver_emc cleared rejected: %+v", ack)
	}
	if ack := sendCmd(canonical.Command{CommandID: "move-after-clear", Type: canonical.CmdMove, Params: map[string]any{"locationId": "AMR-STN-04"}}); !ack.Accepted {
		t.Fatalf("MOVE after RESUME rejected: %+v", ack)
	}
	ra3.stop(t)
}

func TestSEERHungTCPStaleTelemetryAndSimulatorShutdownOffline(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	robot := startFakeSEERRobot(t)
	hub := membus.NewHub()
	reg := registry.New()
	if err := reg.Watch(hub.Connect(nil)); err != nil {
		t.Fatal(err)
	}
	sup, err := safety.New(safety.Config{Site: site, Zone: zone, Timeout: 250 * time.Millisecond, StaleAfter: time.Minute}, hub.Connect(nil), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := sup.Start(ctx); err != nil {
		t.Fatal(err)
	}

	ref := canonical.DeviceRef{Site: site, Zone: zone, Class: "amr", ID: "VAMR-001"}
	bindings, _ := seer.NewStaticBindings(map[string]string{"PORT-HANDOVER-01": "LM1"})
	statePath := filepath.Join(t.TempDir(), "state.json")
	stInit, _ := seer.OpenStateStore(statePath)
	if err := stInit.SetSoftEStopLatched(false); err != nil {
		t.Fatal(err)
	}

	// ReadTimeout (1.5s) > StaleAfter (150ms) so TCP genuinely stays open while status stops replying!
	cfg := robot.clientConfig()
	cfg.ReadTimeout = 1500 * time.Millisecond

	startSEERAdapterOnHub(t, hub, ref, cfg, statePath, bindings, 25*time.Millisecond, 150*time.Millisecond, 20*time.Millisecond)

	testutil.Eventually(t, 2*time.Second, func() bool {
		d, ok := reg.Get(ref.ID)
		return ok && d.Online && d.Telemetry != nil && d.Telemetry.Stopped && !d.Telemetry.Stale
	}, "VAMR-001 fresh and stationary")

	// Hang Status port while keeping TCP connection open.
	robot.SetHungStatus(true)

	testutil.Eventually(t, 2*time.Second, func() bool {
		d, ok := reg.Get(ref.ID)
		return ok && d.Telemetry != nil && d.Telemetry.Stale && !d.Telemetry.Stopped && d.Telemetry.ErrorCode == "TELEMETRY_STALE"
	}, "hung TCP produces Stale=true and Stopped=false")

	// While telemetry is stale on an open hung socket, safety-supervisor MUST NOT confirm stopped!
	res, err := sup.Trigger(ctx, "hung-robot-check")
	if err != nil {
		t.Fatalf("sup.Trigger: %v", err)
	}
	if res.Complete || len(res.Pending) != 1 || res.Pending[0] != ref.ID {
		t.Fatalf("safety result while hung = %+v, want Complete=false Pending=[%s]", res, ref.ID)
	}

	// Unhang and recover cleanly.
	robot.SetHungStatus(false)
	testutil.Eventually(t, 2*time.Second, func() bool {
		d, ok := reg.Get(ref.ID)
		return ok && d.Online && d.Telemetry != nil && !d.Telemetry.Stale
	}, "VAMR-001 recovers after unhang")

	// Shut down simulator completely mid-run -> immediate OFFLINE & Stopped=false!
	robot.Close()
	testutil.Eventually(t, 2*time.Second, func() bool {
		d, ok := reg.Get(ref.ID)
		return ok && !d.Online && d.Telemetry != nil && !d.Telemetry.Stopped
	}, "VAMR-001 reports OFFLINE and Stopped=false when simulator shuts down")
}

func TestSEERRepeatedReconnectsNoConnectionOrGoroutineLeak(t *testing.T) {
	robot := startFakeSEERRobot(t)
	hub := membus.NewHub()
	reg := registry.New()
	if err := reg.Watch(hub.Connect(nil)); err != nil {
		t.Fatal(err)
	}

	ref := canonical.DeviceRef{Site: site, Zone: zone, Class: "amr", ID: "VAMR-001"}
	bindings, _ := seer.NewStaticBindings(map[string]string{"PORT-HANDOVER-01": "LM1"})
	statePath := filepath.Join(t.TempDir(), "state.json")
	stInit, _ := seer.OpenStateStore(statePath)
	_ = stInit.SetSoftEStopLatched(false)

	cfg := robot.clientConfig()
	cfg.BackoffMin = 5 * time.Millisecond
	cfg.BackoffMax = 20 * time.Millisecond
	cfg.ReadTimeout = 200 * time.Millisecond

	baseGoroutines := runtime.NumGoroutine()
	ra := startSEERAdapterOnHub(t, hub, ref, cfg, statePath, bindings, 15*time.Millisecond, time.Second, 20*time.Millisecond)

	testutil.Eventually(t, 2*time.Second, func() bool {
		d, ok := reg.Get(ref.ID)
		return ok && d.Online && d.Telemetry != nil && !d.Telemetry.Stale && robot.PollCount() >= 2
	}, "initial steady connection")

	const cycles = 12
	for i := 0; i < cycles; i++ {
		beforePolls := robot.PollCount()
		robot.DisconnectAll()
		testutil.Eventually(t, 2*time.Second, func() bool {
			return robot.PollCount() > beforePolls+1 && robot.ActiveConns() <= 6
		}, "reconnect and resume polling after forced disconnect")
	}

	if active := robot.ActiveConns(); active == 0 || active > 6 {
		t.Fatalf("active TCP connections after %d reconnect cycles = %d, want 1..6 (no socket leak)", cycles, active)
	}

	ra.stop(t)
	testutil.Eventually(t, 2*time.Second, func() bool {
		return robot.ActiveConns() == 0
	}, "all TCP connections closed cleanly after adapter stop")

	testutil.Eventually(t, 2*time.Second, func() bool {
		return runtime.NumGoroutine() <= baseGoroutines+4
	}, "goroutine count returns to baseline without leaks")
}

func TestSEERUnknownBlocksNewMoveAlertsCoreAndReconcilesVia1110(t *testing.T) {
	robot := startFakeSEERRobot(t)
	hub := membus.NewHub()
	reg := registry.New()
	if err := reg.Watch(hub.Connect(nil)); err != nil {
		t.Fatal(err)
	}
	srv := newHTTPServer(t, api.New(site, reg, hub.Connect(nil)))

	ref := canonical.DeviceRef{Site: site, Zone: zone, Class: "amr", ID: "VAMR-001"}
	bindings, _ := seer.NewStaticBindings(map[string]string{
		"PORT-HANDOVER-01": "LM1",
		"AMR-STN-04":       "LM17",
	})
	// Pre-seed durable state with an unresolved UNKNOWN command (simulating crash mid-3051).
	statePath := filepath.Join(t.TempDir(), "state.json")
	stInit, _ := seer.OpenStateStore(statePath)
	if err := stInit.SetSoftEStopLatched(false); err != nil {
		t.Fatal(err)
	}
	if err := stInit.RecordPending("cmd-crashed-mid-3051", string(canonical.CmdMove), "LM17"); err != nil {
		t.Fatal(err)
	}

	acks := testutil.Collect(t, hub.Connect(nil), ref.Topic(canonical.KindAck))
	startSEERAdapterOnHub(t, hub, ref, robot.clientConfig(), statePath, bindings, 20*time.Millisecond, time.Second, 20*time.Millisecond)

	// 1. Core registry immediately receives UNKNOWN alert in telemetry while robot 1110 is idle/ambiguous.
	testutil.Eventually(t, 2*time.Second, func() bool {
		d, ok := reg.Get(ref.ID)
		return ok && d.Online && d.Telemetry != nil &&
			d.Telemetry.Status == canonical.StatusError &&
			d.Telemetry.ErrorCode == "COMMAND_DELIVERY_UNKNOWN" &&
			d.Telemetry.JobState == "UNKNOWN"
	}, "Core receives COMMAND_DELIVERY_UNKNOWN alert")

	// 2. Any new MOVE through REST API is rejected with UNKNOWN reason and recorded in Core events (0 robot moves!).
	code, cmdID := postCommandJSON(t, srv.URL, ref.ID, `{"type":"MOVE","params":{"locationId":"PORT-HANDOVER-01"}}`)
	if code != http.StatusAccepted {
		t.Fatalf("POST MOVE code = %d", code)
	}
	ack := waitAckByID(t, acks, cmdID)
	if ack.Accepted || !strings.Contains(ack.Reason, "UNKNOWN") {
		t.Fatalf("new MOVE while UNKNOWN ack = %+v, want rejected UNKNOWN", ack)
	}
	if moves, _, _, _, _, _ := robot.counts(); moves != 0 {
		t.Fatalf("robot moveCount = %d, want 0 while UNKNOWN unresolved", moves)
	}

	// 3. Once robot 1110 confirms LM17 is actively executing, adapter reconciles UNKNOWN -> ACCEPTED and Core alert clears!
	robot.SetRunningMission("LM17")
	testutil.Eventually(t, 2*time.Second, func() bool {
		d, ok := reg.Get(ref.ID)
		return ok && d.Telemetry != nil &&
			d.Telemetry.Status == canonical.StatusBusy &&
			d.Telemetry.ErrorCode == "" &&
			d.Telemetry.JobState == "RUNNING" &&
			!d.Telemetry.Stopped
	}, "1110 confirms LM17 running and clears UNKNOWN alert on Core")
}
