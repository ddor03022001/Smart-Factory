package seer

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"smartfactory/test/testutil"
)

type fakeSEERPort struct {
	ln      net.Listener
	port    int
	handler func(conn net.Conn, req Frame)
	mu      sync.Mutex
	conns   []net.Conn
}

func startFakePort(t *testing.T, handler func(conn net.Conn, req Frame)) *fakeSEERPort {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	fp := &fakeSEERPort{
		ln:      ln,
		port:    ln.Addr().(*net.TCPAddr).Port,
		handler: handler,
	}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			fp.mu.Lock()
			fp.conns = append(fp.conns, c)
			fp.mu.Unlock()
			go func(conn net.Conn) {
				defer conn.Close()
				fr := NewFrameReader(conn, DefaultMaxBodyBytes)
				for {
					f, err := fr.ReadFrame()
					if err != nil {
						return
					}
					fp.handler(conn, f)
				}
			}(c)
		}
	}()
	t.Cleanup(func() { fp.closeAll() })
	return fp
}

func (fp *fakeSEERPort) closeConns() {
	fp.mu.Lock()
	defer fp.mu.Unlock()
	for _, c := range fp.conns {
		_ = c.Close()
	}
	fp.conns = nil
}

func (fp *fakeSEERPort) closeAll() {
	_ = fp.ln.Close()
	fp.closeConns()
}

func writeJSONResp(conn net.Conn, req Frame, body any) {
	b, _ := json.Marshal(body)
	_ = WriteFrame(conn, ResponseID(req.MsgType), req.Seq, b)
}

func TestClientConfigRequiresExplicitPorts(t *testing.T) {
	if _, err := NewClient(ClientConfig{Host: "127.0.0.1"}); err == nil {
		t.Fatal("expected error when ports are missing")
	}
	if _, err := NewClient(ClientConfig{StatusPort: 1, ControlPort: 2, NavigationPort: 3, ConfigPort: 4, OtherPort: 5}); err == nil {
		t.Fatal("expected error when host is missing")
	}
}

func TestClientSeqMatchingFragmentationAndPriorityNotBlockedByStatus(t *testing.T) {
	statusEntered := make(chan struct{}, 1)
	releaseStatus := make(chan struct{})
	var preemptCalled atomic.Bool

	// Status port blocks on first request so we can prove Control/Other priority channels stay unblocked.
	var statusCalls atomic.Int32
	statusPort := startFakePort(t, func(conn net.Conn, req Frame) {
		n := statusCalls.Add(1)
		if n == 1 {
			statusEntered <- struct{}{}
			<-releaseStatus
		}
		// Send a stale seq frame coalesced with the real matching seq frame, delivered byte-by-byte.
		stale := EncodeFrame(ResponseID(req.MsgType), req.Seq+99, []byte(`{"ret_code":0,"x":999}`))
		real, _ := json.Marshal(StatusAll1{BaseResp: BaseResp{RetCode: 0}, X: 2.5, Y: -1.0, BatteryLevel: 0.75, IsStop: true})
		match := EncodeFrame(ResponseID(req.MsgType), req.Seq, real)
		combined := append(stale, match...)
		for i := 0; i < len(combined); i += 5 {
			end := min(i+5, len(combined))
			_, _ = conn.Write(combined[i:end])
		}
	})
	controlPort := startFakePort(t, func(conn net.Conn, req Frame) {
		writeJSONResp(conn, req, BaseResp{RetCode: 0})
	})
	navPort := startFakePort(t, func(conn net.Conn, req Frame) {
		writeJSONResp(conn, req, BaseResp{RetCode: 0})
	})
	cfgPort := startFakePort(t, func(conn net.Conn, req Frame) {
		if req.MsgType == ReqPreemptControl {
			preemptCalled.Store(true)
		}
		writeJSONResp(conn, req, BaseResp{RetCode: 0})
	})
	otherPort := startFakePort(t, func(conn net.Conn, req Frame) {
		writeJSONResp(conn, req, BaseResp{RetCode: 0})
	})

	cli, err := NewClient(ClientConfig{
		Host:           "127.0.0.1",
		StatusPort:     statusPort.port,
		ControlPort:    controlPort.port,
		NavigationPort: navPort.port,
		ConfigPort:     cfgPort.port,
		OtherPort:      otherPort.port,
		ReadTimeout:    2 * time.Second,
		WriteTimeout:   time.Second,
		// PreemptControl intentionally left false (default).
	})
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()

	ctx := context.Background()
	if err := cli.Connect(ctx); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	if preemptCalled.Load() {
		t.Fatal("4005 PreemptControl must NOT be called when PreemptControl=false")
	}

	// Start slow StatusAll1 poll in background.
	stResCh := make(chan StatusAll1, 1)
	stErrCh := make(chan error, 1)
	go func() {
		st, err := cli.StatusAll1(ctx)
		if err != nil {
			stErrCh <- err
			return
		}
		stResCh <- st
	}()

	<-statusEntered

	// While StatusAll1 is STILL blocked, priority commands on Control, Other, and Navigation MUST succeed immediately!
	if err := cli.StopRobot(ctx); err != nil {
		t.Fatalf("StopRobot blocked or failed: %v", err)
	}
	if err := cli.SoftEmergency(ctx, true); err != nil {
		t.Fatalf("SoftEmergency blocked or failed: %v", err)
	}
	if err := cli.CancelNavigation(ctx); err != nil {
		t.Fatalf("CancelNavigation blocked or failed: %v", err)
	}

	// Now unblock StatusAll1 and verify stale seq was skipped and fragmented+coalesced frame decoded cleanly.
	close(releaseStatus)
	select {
	case err := <-stErrCh:
		t.Fatalf("StatusAll1 err: %v", err)
	case st := <-stResCh:
		if st.X != 2.5 || st.Y != -1.0 || st.BatteryLevel != 0.75 || !st.IsStop {
			t.Fatalf("StatusAll1 = %+v", st)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("StatusAll1 did not return after unblock")
	}
}

func TestClientPreemptOptInAndReadTimeoutAndBackoffReconnect(t *testing.T) {
	var preemptCount atomic.Int32
	var failReadOnce atomic.Bool
	failReadOnce.Store(true)

	statusPort := startFakePort(t, func(conn net.Conn, req Frame) {
		if failReadOnce.Swap(false) {
			// Hold silently to trigger per-channel read timeout.
			return
		}
		writeJSONResp(conn, req, StatusAll1{BaseResp: BaseResp{RetCode: 0}, X: 1.0, IsStop: true})
	})
	okPort := func() *fakeSEERPort {
		return startFakePort(t, func(conn net.Conn, req Frame) {
			if req.MsgType == ReqPreemptControl {
				preemptCount.Add(1)
			}
			writeJSONResp(conn, req, BaseResp{RetCode: 0})
		})
	}
	controlPort, navPort, cfgPort, otherPort := okPort(), okPort(), okPort(), okPort()

	cli, err := NewClient(ClientConfig{
		Host:           "127.0.0.1",
		StatusPort:     statusPort.port,
		ControlPort:    controlPort.port,
		NavigationPort: navPort.port,
		ConfigPort:     cfgPort.port,
		OtherPort:      otherPort.port,
		ReadTimeout:    60 * time.Millisecond,
		WriteTimeout:   200 * time.Millisecond,
		BackoffMin:     40 * time.Millisecond,
		BackoffMax:     160 * time.Millisecond,
		PreemptControl: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()

	var mu sync.Mutex
	var transitions []bool
	cli.OnOnlineChange(func(online bool) {
		mu.Lock()
		transitions = append(transitions, online)
		mu.Unlock()
	})

	ctx := context.Background()
	if err := cli.Connect(ctx); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	if preemptCount.Load() != 1 {
		t.Fatalf("PreemptControl calls = %d, want 1", preemptCount.Load())
	}

	// First StatusAll1 hits ReadTimeout -> drops Status channel & triggers backoff + offline callback.
	if _, err := cli.StatusAll1(ctx); err == nil {
		t.Fatal("expected read timeout error")
	}
	if cli.IsConnected() {
		t.Fatal("expected IsConnected=false after read timeout drop")
	}

	// Immediate retry during backoff window returns ErrBackoffWait.
	if _, err := cli.StatusAll1(ctx); !errors.Is(err, ErrBackoffWait) {
		t.Fatalf("immediate retry err = %v, want ErrBackoffWait", err)
	}

	// After backoff elapses, StatusAll1 reconnects cleanly and succeeds (no time.Sleep, use Eventually).
	testutil.Eventually(t, time.Second, func() bool {
		st, err := cli.StatusAll1(ctx)
		return err == nil && st.X == 1.0
	}, "client reconnects after backoff")

	mu.Lock()
	got := append([]bool(nil), transitions...)
	mu.Unlock()
	if len(got) < 3 || !got[0] || got[1] || !got[2] {
		t.Fatalf("online transitions = %v, want [true false true]", got)
	}
}

func TestClientPriorityNav3001And3003NotBlockedBySlow3051(t *testing.T) {
	moveEntered := make(chan struct{}, 1)
	releaseMove := make(chan struct{})

	statusPort := startFakePort(t, func(conn net.Conn, req Frame) {
		switch req.MsgType {
		case ReqEmergency:
			writeJSONResp(conn, req, EmergencyResp{BaseResp: BaseResp{RetCode: 0}, Emergency: true, SoftEmc: false})
		case ReqTaskStatus:
			writeJSONResp(conn, req, TaskStatusResp{
				BaseResp: BaseResp{RetCode: 0},
				Package: TaskStatusPackage{
					TargetName:     "LM17",
					TaskStatusList: []TaskStatusItem{{TaskID: "t1", Status: TaskStatusRunning, Type: 3}},
				},
			})
		default:
			writeJSONResp(conn, req, StatusAll1{BaseResp: BaseResp{RetCode: 0}, IsStop: true})
		}
	})
	navPort := startFakePort(t, func(conn net.Conn, req Frame) {
		if req.MsgType == ReqPureFixedPath {
			moveEntered <- struct{}{}
			<-releaseMove
		}
		writeJSONResp(conn, req, BaseResp{RetCode: 0})
	})
	okPort := func() *fakeSEERPort {
		return startFakePort(t, func(conn net.Conn, req Frame) {
			writeJSONResp(conn, req, BaseResp{RetCode: 0})
		})
	}
	controlPort, cfgPort, otherPort := okPort(), okPort(), okPort()

	cli, err := NewClient(ClientConfig{
		Host:           "127.0.0.1",
		StatusPort:     statusPort.port,
		ControlPort:    controlPort.port,
		NavigationPort: navPort.port,
		ConfigPort:     cfgPort.port,
		OtherPort:      otherPort.port,
		ReadTimeout:    2 * time.Second,
		WriteTimeout:   time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()

	ctx := context.Background()
	if err := cli.Connect(ctx); err != nil {
		t.Fatalf("Connect: %v", err)
	}

	// Start a slow 3051 (PureFixedPath) that blocks on the fake Navigation server.
	moveErrCh := make(chan error, 1)
	go func() { moveErrCh <- cli.PureFixedPath(ctx, "SELF_POSITION", "LM17") }()

	select {
	case <-moveEntered:
	case <-time.After(time.Second):
		t.Fatal("3051 never reached fake server")
	}

	// While 3051 is STILL pending on ChanNavigation, 3001 (Pause) and 3003 (Cancel) MUST complete immediately!
	if err := cli.PauseNavigation(ctx); err != nil {
		t.Fatalf("3001 PauseNavigation blocked/failed while 3051 pending: %v", err)
	}
	if err := cli.CancelNavigation(ctx); err != nil {
		t.Fatalf("3003 CancelNavigation blocked/failed while 3051 pending: %v", err)
	}

	// Also verify 1012 (EmergencyStatus) and 1110 (TaskStatus) round-trips.
	em, err := cli.EmergencyStatus(ctx)
	if err != nil || !em.HardwareEStopActive() {
		t.Fatalf("EmergencyStatus = %+v err=%v", em, err)
	}
	ts, err := cli.TaskStatus(ctx)
	if err != nil || !ts.HasActiveTask() || ts.Package.TargetName != "LM17" {
		t.Fatalf("TaskStatus = %+v err=%v", ts, err)
	}

	// Release 3051 and confirm it finishes cleanly.
	close(releaseMove)
	select {
	case err := <-moveErrCh:
		if err != nil {
			t.Fatalf("3051 returned error after release: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("3051 did not complete after release")
	}
}

func TestClientRedialsIdleAuxiliaryChannelAfterStatusDrop(t *testing.T) {
	statusPort := startFakePort(t, func(conn net.Conn, req Frame) {
		writeJSONResp(conn, req, StatusAll1{BaseResp: BaseResp{RetCode: 0}, IsStop: true})
	})
	var navCalls atomic.Int32
	navPort := startFakePort(t, func(conn net.Conn, req Frame) {
		navCalls.Add(1)
		writeJSONResp(conn, req, BaseResp{RetCode: 0})
	})
	okPort := func() *fakeSEERPort {
		return startFakePort(t, func(conn net.Conn, req Frame) {
			writeJSONResp(conn, req, BaseResp{RetCode: 0})
		})
	}
	controlPort, cfgPort, otherPort := okPort(), okPort(), okPort()

	cli, err := NewClient(ClientConfig{
		Host:           "127.0.0.1",
		StatusPort:     statusPort.port,
		ControlPort:    controlPort.port,
		NavigationPort: navPort.port,
		ConfigPort:     cfgPort.port,
		OtherPort:      otherPort.port,
		ReadTimeout:    300 * time.Millisecond,
		WriteTimeout:   300 * time.Millisecond,
		BackoffMin:     10 * time.Millisecond,
		BackoffMax:     30 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()

	ctx := context.Background()
	if err := cli.Connect(ctx); err != nil {
		t.Fatalf("Connect: %v", err)
	}

	// Simulate robot reboot / full TCP drop across all ports.
	statusPort.closeConns()
	navPort.closeConns()

	// Wait for Status channel to detect drop (bumps statusDropGen) and reconnect.
	testutil.Eventually(t, time.Second, func() bool {
		_, err := cli.StatusAll1(ctx)
		return err != nil
	}, "status channel detects drop")
	testutil.Eventually(t, time.Second, func() bool {
		_, err := cli.StatusAll1(ctx)
		return err == nil
	}, "status channel reconnects")

	// Next command on previously-idle ChanNavigation MUST proactively re-dial fresh instead
	// of writing to the zombie socket from before the disconnect!
	if err := cli.PureFixedPath(ctx, "SELF_POSITION", "LM17"); err != nil {
		t.Fatalf("PureFixedPath after status reconnect failed on stale socket: %v", err)
	}
	if navCalls.Load() != 1 {
		t.Fatalf("navCalls = %d, want 1", navCalls.Load())
	}
}

func TestClientSingleNavConnectionWhenPriorityConnDisabled(t *testing.T) {
	// Verify env parsing of SEER_PRIORITY_CONN (default true, false disables separate socket).
	t.Setenv("SEER_PRIORITY_CONN", "")
	envDef, err := LoadEnvConfig()
	if err != nil || envDef.Client.DisablePriorityConn {
		t.Fatalf("default SEER_PRIORITY_CONN -> DisablePriorityConn=%v err=%v, want false", envDef.Client.DisablePriorityConn, err)
	}
	t.Setenv("SEER_PRIORITY_CONN", "false")
	envSingle, err := LoadEnvConfig()
	if err != nil || !envSingle.Client.DisablePriorityConn {
		t.Fatalf("SEER_PRIORITY_CONN=false -> DisablePriorityConn=%v err=%v, want true", envSingle.Client.DisablePriorityConn, err)
	}

	var navReqCount atomic.Int32
	navPort := startFakePort(t, func(conn net.Conn, req Frame) {
		navReqCount.Add(1)
		writeJSONResp(conn, req, BaseResp{RetCode: 0})
	})
	okPort := func() *fakeSEERPort {
		return startFakePort(t, func(conn net.Conn, req Frame) {
			writeJSONResp(conn, req, BaseResp{RetCode: 0})
		})
	}
	statusPort, controlPort, cfgPort, otherPort := okPort(), okPort(), okPort(), okPort()

	cli, err := NewClient(ClientConfig{
		Host:                "127.0.0.1",
		StatusPort:          statusPort.port,
		ControlPort:         controlPort.port,
		NavigationPort:      navPort.port,
		ConfigPort:          cfgPort.port,
		OtherPort:           otherPort.port,
		ReadTimeout:         500 * time.Millisecond,
		WriteTimeout:        500 * time.Millisecond,
		DisablePriorityConn: envSingle.Client.DisablePriorityConn,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()

	ctx := context.Background()
	if err := cli.Connect(ctx); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	// Run normal (3051, 3002) AND priority (3001, 3003) navigation commands.
	if err := cli.PureFixedPath(ctx, "SELF_POSITION", "LM17"); err != nil {
		t.Fatalf("3051: %v", err)
	}
	if err := cli.PauseNavigation(ctx); err != nil {
		t.Fatalf("3001: %v", err)
	}
	if err := cli.ResumeNavigation(ctx); err != nil {
		t.Fatalf("3002: %v", err)
	}
	if err := cli.CancelNavigation(ctx); err != nil {
		t.Fatalf("3003: %v", err)
	}

	navPort.mu.Lock()
	acceptedConns := len(navPort.conns)
	navPort.mu.Unlock()
	if acceptedConns != 1 {
		t.Fatalf("NavigationPort accepted %d TCP connections with SEER_PRIORITY_CONN=false, want exactly 1", acceptedConns)
	}
	if navReqCount.Load() != 4 {
		t.Fatalf("navReqCount = %d, want 4", navReqCount.Load())
	}
}
