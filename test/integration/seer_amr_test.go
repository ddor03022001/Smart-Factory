//go:build integration

// Integration tests exercising the real SEER/RBK TCP client and seer.Adapter
// against a live simulators/seer-amr process and its Admin Fault Injection HTTP API.
//
// Run:
//
//	. .\scripts\env.ps1
//	go test -tags integration -v -run TestSEERAMR ./test/integration/...
package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"smartfactory/internal/adapters/seer"
	"smartfactory/internal/registry"
	"smartfactory/internal/safety"
	"smartfactory/pkg/adaptersdk"
	"smartfactory/pkg/bus/membus"
	"smartfactory/pkg/canonical"
	"smartfactory/test/testutil"
)

const (
	seerIntegSite = "SITE01"
	seerIntegZone = "ZONE_A"
)

var (
	simBuildOnce sync.Once
	simBinPath   string
	simBuildErr  error
)

func buildSEERSimBinary(t *testing.T) string {
	t.Helper()
	simBuildOnce.Do(func() {
		simDir, err := filepath.Abs(filepath.Join("..", "..", "simulators", "seer-amr"))
		if err != nil {
			simBuildErr = err
			return
		}
		ext := ""
		if runtime.GOOS == "windows" {
			ext = ".exe"
		}
		tmpDir, err := os.MkdirTemp("", "seer-sim-integ-*")
		if err != nil {
			simBuildErr = err
			return
		}
		out := filepath.Join(tmpDir, "virtual-amr"+ext)
		cmd := exec.Command("go", "build", "-o", out, "./cmd/virtual-amr")
		cmd.Dir = simDir
		if output, err := cmd.CombinedOutput(); err != nil {
			simBuildErr = fmt.Errorf("build simulators/seer-amr: %w\n%s", err, string(output))
			return
		}
		simBinPath = out
	})
	if simBuildErr != nil {
		t.Fatalf("failed to build SEER simulator: %v", simBuildErr)
	}
	return simBinPath
}

func reserveFreePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve free port: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port
}

type simAdminPort struct {
	Role        string `json:"role"`
	Port        int    `json:"port"`
	Connections int    `json:"connections"`
	Blocked     bool   `json:"blocked"`
}

type simAdminSnapshot struct {
	State struct {
		X              float64 `json:"x"`
		Y              float64 `json:"y"`
		BatteryLevel   float64 `json:"battery_level"`
		TaskStatus     int     `json:"task_status"`
		CurrentStation string  `json:"current_station"`
		Blocked        bool    `json:"blocked"`
		Emergency      bool    `json:"emergency"`
		DriverEmc      bool    `json:"driver_emc"`
		SoftEmc        bool    `json:"soft_emc"`
	} `json:"state"`
	Ports []simAdminPort `json:"ports"`
}

type liveSEERSim struct {
	cmd        *exec.Cmd
	adminURL   string
	statusPort int
	ctrlPort   int
	navPort    int
	cfgPort    int
	otherPort  int
	killOnce   sync.Once
	exited     chan struct{}
}

func startLiveSEERSim(t *testing.T, timeScale float64) *liveSEERSim {
	t.Helper()
	bin := buildSEERSimBinary(t)
	mapsDir, err := filepath.Abs(filepath.Join("..", "..", "simulators", "seer-amr", "maps"))
	if err != nil {
		t.Fatal(err)
	}

	sim := &liveSEERSim{
		statusPort: reserveFreePort(t),
		ctrlPort:   reserveFreePort(t),
		navPort:    reserveFreePort(t),
		cfgPort:    reserveFreePort(t),
		otherPort:  reserveFreePort(t),
		exited:     make(chan struct{}),
	}
	adminPort := reserveFreePort(t)
	sim.adminURL = fmt.Sprintf("http://127.0.0.1:%d", adminPort)

	cmd := exec.Command(bin)
	cmd.Env = append(os.Environ(),
		"BIND_ADDR=127.0.0.1",
		"ROBOT_ID=VAMR-INTEG-01",
		"MAPS_DIR="+mapsDir,
		"INITIAL_MAP=rd0202",
		"INITIAL_STATION=LM1",
		"INITIAL_BATTERY=0.85",
		"STATUS_PORT="+strconv.Itoa(sim.statusPort),
		"CONTROL_PORT="+strconv.Itoa(sim.ctrlPort),
		"NAVIGATION_PORT="+strconv.Itoa(sim.navPort),
		"CONFIG_PORT="+strconv.Itoa(sim.cfgPort),
		"OTHER_PORT="+strconv.Itoa(sim.otherPort),
		"ADMIN_PORT="+strconv.Itoa(adminPort),
		fmt.Sprintf("TIME_SCALE=%.2f", timeScale),
	)
	var outBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &outBuf
	if err := cmd.Start(); err != nil {
		t.Fatalf("start virtual-amr: %v", err)
	}
	sim.cmd = cmd
	go func() {
		_ = cmd.Wait()
		close(sim.exited)
	}()

	t.Cleanup(func() {
		sim.kill()
		if t.Failed() {
			t.Logf("virtual-amr output:\n%s", outBuf.String())
		}
	})

	httpClient := &http.Client{Timeout: 500 * time.Millisecond}
	testutil.Eventually(t, 5*time.Second, func() bool {
		resp, err := httpClient.Get(sim.adminURL + "/sim/api/state")
		if err != nil {
			return false
		}
		resp.Body.Close()
		return resp.StatusCode == http.StatusOK
	}, "virtual-amr admin API ready")

	return sim
}

func (s *liveSEERSim) kill() {
	s.killOnce.Do(func() {
		if s.cmd != nil && s.cmd.Process != nil {
			_ = s.cmd.Process.Kill()
		}
		select {
		case <-s.exited:
		case <-time.After(3 * time.Second):
		}
	})
}

func (s *liveSEERSim) clientConfig() seer.ClientConfig {
	return seer.ClientConfig{
		Host:           "127.0.0.1",
		StatusPort:     s.statusPort,
		ControlPort:    s.ctrlPort,
		NavigationPort: s.navPort,
		ConfigPort:     s.cfgPort,
		OtherPort:      s.otherPort,
		DialTimeout:    1 * time.Second,
		ReadTimeout:    1 * time.Second,
		WriteTimeout:   1 * time.Second,
		BackoffMin:     15 * time.Millisecond,
		BackoffMax:     50 * time.Millisecond,
	}
}

func (s *liveSEERSim) postAdmin(t *testing.T, path, body string) {
	t.Helper()
	resp, err := http.Post(s.adminURL+path, "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatalf("POST %s: %v", path, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(resp.Body)
		t.Fatalf("POST %s status=%d body=%s", path, resp.StatusCode, string(raw))
	}
}

func (s *liveSEERSim) deleteAdmin(t *testing.T, path string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodDelete, s.adminURL+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("DELETE %s: %v", path, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(resp.Body)
		t.Fatalf("DELETE %s status=%d body=%s", path, resp.StatusCode, string(raw))
	}
}

func (s *liveSEERSim) getState(t *testing.T) simAdminSnapshot {
	t.Helper()
	resp, err := http.Get(s.adminURL + "/sim/api/state")
	if err != nil {
		t.Fatalf("GET /sim/api/state: %v", err)
	}
	defer resp.Body.Close()
	var snap simAdminSnapshot
	if err := json.NewDecoder(resp.Body).Decode(&snap); err != nil {
		t.Fatalf("decode /sim/api/state: %v", err)
	}
	return snap
}

func (s *liveSEERSim) totalConnections(t *testing.T) int {
	t.Helper()
	snap := s.getState(t)
	total := 0
	for _, p := range snap.Ports {
		total += p.Connections
	}
	return total
}

type integAdapterHandle struct {
	adapter  *seer.Adapter
	busConn  *membus.Client
	cancel   context.CancelFunc
	done     chan struct{}
	stopOnce sync.Once
}

func (h *integAdapterHandle) stop(t *testing.T) {
	t.Helper()
	h.stopOnce.Do(func() {
		h.cancel()
		select {
		case <-h.done:
		case <-time.After(3 * time.Second):
			t.Fatal("timeout waiting for adapter runner stop")
		}
		_ = h.busConn.Close()
		_ = h.adapter.Close()
	})
}

func startIntegAdapter(
	t *testing.T,
	hub *membus.Hub,
	ref canonical.DeviceRef,
	clientCfg seer.ClientConfig,
	statePath string,
	bindings *seer.BindingsStore,
	pollInterval, staleAfter, telemInterval time.Duration,
) *integAdapterHandle {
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
	h := &integAdapterHandle{adapter: ad, busConn: conn, cancel: cancel, done: done}
	t.Cleanup(func() { h.stop(t) })
	return h
}

func sendAndWaitAck(t *testing.T, hub *membus.Hub, ref canonical.DeviceRef, acks *testutil.Collector, cmd canonical.Command) canonical.Ack {
	t.Helper()
	cmd.DeviceID = ref.ID
	if cmd.CommandID == "" {
		cmd.CommandID = canonical.NewID()
	}
	cmd.IssuedAt = time.Now().UTC()
	prev := len(acks.All())
	b, _ := json.Marshal(cmd)
	pub := hub.Connect(nil)
	if err := pub.Publish(ref.Topic(canonical.KindCmd), b, false); err != nil {
		t.Fatalf("publish cmd %s: %v", cmd.Type, err)
	}
	var got canonical.Ack
	testutil.Eventually(t, 4*time.Second, func() bool {
		all := acks.All()
		for i := prev; i < len(all); i++ {
			var a canonical.Ack
			if json.Unmarshal(all[i].Payload, &a) == nil && a.CommandID == cmd.CommandID {
				got = a
				return true
			}
		}
		return false
	}, "ack for "+cmd.CommandID+" ("+string(cmd.Type)+")")
	return got
}

func TestSEERAMRLifecycleAndFaultInjection(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	sim := startLiveSEERSim(t, 1.0)
	hub := membus.NewHub()
	reg := registry.New()
	if err := reg.Watch(hub.Connect(nil)); err != nil {
		t.Fatal(err)
	}
	sup, err := safety.New(safety.Config{Site: seerIntegSite, Zone: seerIntegZone, Timeout: 2 * time.Second, StaleAfter: time.Minute}, hub.Connect(nil), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := sup.Start(ctx); err != nil {
		t.Fatal(err)
	}

	ref := canonical.DeviceRef{Site: seerIntegSite, Zone: seerIntegZone, Class: "amr", ID: "VAMR-INTEG-01"}
	bindings, err := seer.NewStaticBindings(map[string]string{
		"PORT-HANDOVER-01": "LM1",
		"AMR-STN-04":       "LM17",
		"BAD-STATION":      "LM_NONEXISTENT",
	})
	if err != nil {
		t.Fatal(err)
	}
	statePath := filepath.Join(t.TempDir(), "seer-state.json") // missing -> starts fail-safe latched!
	acks := testutil.Collect(t, hub.Connect(nil), ref.Topic(canonical.KindAck))

	startIntegAdapter(t, hub, ref, sim.clientConfig(), statePath, bindings, 40*time.Millisecond, 1500*time.Millisecond, 30*time.Millisecond)

	testutil.Eventually(t, 3*time.Second, func() bool {
		d, ok := reg.Get(ref.ID)
		return ok && d.Online && d.Telemetry != nil && d.Telemetry.Status == canonical.StatusEStop && d.Telemetry.CurrentLocation == "PORT-HANDOVER-01"
	}, "adapter connects to live simulator in fail-safe latched state")

	// 1. Missing state file -> starts latched -> MOVE rejected until RESUME.
	if ack := sendAndWaitAck(t, hub, ref, acks, canonical.Command{Type: canonical.CmdMove, Params: map[string]any{"locationId": "AMR-STN-04"}}); ack.Accepted {
		t.Fatalf("MOVE accepted while latched: %+v", ack)
	}

	// 2. Explicit RESUME clears soft E-Stop latch.
	if ack := sendAndWaitAck(t, hub, ref, acks, canonical.Command{Type: canonical.CmdResume}); !ack.Accepted {
		t.Fatalf("RESUME rejected: %+v", ack)
	}
	testutil.Eventually(t, 3*time.Second, func() bool {
		d, _ := reg.Get(ref.ID)
		return d.Telemetry != nil && d.Telemetry.Status == canonical.StatusIdle && d.Telemetry.Stopped && d.Telemetry.Battery == 85
	}, "IDLE & Stopped=true after RESUME")

	// 3. Unknown locationId rejected locally without dispatching.
	if ack := sendAndWaitAck(t, hub, ref, acks, canonical.Command{Type: canonical.CmdMove, Params: map[string]any{"locationId": "NO_SUCH_LOC"}}); ack.Accepted || !strings.Contains(ack.Reason, seer.ErrUnknownLocation.Error()) {
		t.Fatalf("unknown location ack = %+v", ack)
	}

	// 4. Failed navigation task via unmapped station -> real simulator ret_code=40011 in Ack.
	if ack := sendAndWaitAck(t, hub, ref, acks, canonical.Command{Type: canonical.CmdMove, Params: map[string]any{"locationId": "BAD-STATION"}}); ack.Accepted || !strings.Contains(ack.Reason, "40011") {
		t.Fatalf("failed task (LM_NONEXISTENT) ack = %+v, want ret_code 40011", ack)
	}

	// 5. Real navigation lifecycle: MOVE (LM1 -> LM17) -> PAUSE -> RESUME -> CANCEL.
	if ack := sendAndWaitAck(t, hub, ref, acks, canonical.Command{Type: canonical.CmdMove, Params: map[string]any{"locationId": "AMR-STN-04"}}); !ack.Accepted {
		t.Fatalf("MOVE LM17 rejected: %+v", ack)
	}
	testutil.Eventually(t, 3*time.Second, func() bool {
		d, _ := reg.Get(ref.ID)
		return d.Telemetry != nil && d.Telemetry.Status == canonical.StatusBusy && !d.Telemetry.Stopped && d.Telemetry.JobState == "RUNNING"
	}, "simulator executing navigation mission to LM17")

	if ack := sendAndWaitAck(t, hub, ref, acks, canonical.Command{Type: canonical.CmdPause}); !ack.Accepted {
		t.Fatalf("PAUSE rejected: %+v", ack)
	}
	testutil.Eventually(t, 3*time.Second, func() bool {
		d, _ := reg.Get(ref.ID)
		return d.Telemetry != nil && d.Telemetry.JobState == "PAUSED" && d.Telemetry.Stopped
	}, "simulator paused")

	if ack := sendAndWaitAck(t, hub, ref, acks, canonical.Command{Type: canonical.CmdResume}); !ack.Accepted {
		t.Fatalf("RESUME paused mission rejected: %+v", ack)
	}
	testutil.Eventually(t, 3*time.Second, func() bool {
		d, _ := reg.Get(ref.ID)
		return d.Telemetry != nil && d.Telemetry.JobState == "RUNNING" && !d.Telemetry.Stopped
	}, "simulator resumed navigation")

	if ack := sendAndWaitAck(t, hub, ref, acks, canonical.Command{Type: canonical.CmdCancel}); !ack.Accepted {
		t.Fatalf("CANCEL rejected: %+v", ack)
	}
	testutil.Eventually(t, 3*time.Second, func() bool {
		d, _ := reg.Get(ref.ID)
		return d.Telemetry != nil && d.Telemetry.JobState == "CANCELED" && d.Telemetry.Stopped
	}, "simulator canceled navigation")

	// 6. Fault injection via Admin HTTP API: Low battery.
	sim.postAdmin(t, "/sim/api/battery", `{"level": 0.12, "charging": false}`)
	testutil.Eventually(t, 3*time.Second, func() bool {
		d, _ := reg.Get(ref.ID)
		return d.Telemetry != nil && d.Telemetry.Battery == 12
	}, "low battery telemetry (12%) reflected")

	// 7. Fault injection: Error alarm 52900 -> Status=ERROR, ErrorCode="52900".
	sim.postAdmin(t, "/sim/api/faults/alarm", `{"level":"error","code":"52900","desc":"lidar fault"}`)
	testutil.Eventually(t, 3*time.Second, func() bool {
		d, _ := reg.Get(ref.ID)
		return d.Telemetry != nil && d.Telemetry.Status == canonical.StatusError && d.Telemetry.ErrorCode == "52900"
	}, "injected alarm 52900 reflected")
	sim.deleteAdmin(t, "/sim/api/faults/alarm?level=all")
	testutil.Eventually(t, 3*time.Second, func() bool {
		d, _ := reg.Get(ref.ID)
		return d.Telemetry != nil && d.Telemetry.Status == canonical.StatusIdle
	}, "cleared alarm returns to IDLE")

	// 8. Fault injection: Obstacle blocked -> Status=ERROR, ErrorCode="ROBOT_BLOCKED".
	sim.postAdmin(t, "/sim/api/faults/block", `{"blocked": true, "reason": 1}`)
	testutil.Eventually(t, 3*time.Second, func() bool {
		d, _ := reg.Get(ref.ID)
		return d.Telemetry != nil && d.Telemetry.Status == canonical.StatusError && d.Telemetry.ErrorCode == "ROBOT_BLOCKED"
	}, "blocked fault reflected")
	sim.postAdmin(t, "/sim/api/faults/block", `{"blocked": false}`)
	testutil.Eventually(t, 3*time.Second, func() bool {
		d, _ := reg.Get(ref.ID)
		return d.Telemetry != nil && d.Telemetry.Status == canonical.StatusIdle
	}, "unblocked returns to IDLE")

	// 9. Zone E-Stop (6004+2000): real simulator 1100 combines emergency=s.Emergency||s.SoftEmc,
	//    so adapter MUST consult 1012 and report SOFT_ESTOP (not HARDWARE_ESTOP)!
	res, err := sup.Trigger(ctx, "integration-estop")
	if err != nil {
		t.Fatalf("sup.Trigger: %v", err)
	}
	if !res.Complete || res.Stopped != 1 {
		t.Fatalf("safety result = %+v", res)
	}
	testutil.Eventually(t, 3*time.Second, func() bool {
		d, _ := reg.Get(ref.ID)
		return d.Telemetry != nil && d.Telemetry.Status == canonical.StatusEStop && d.Telemetry.ErrorCode == "SOFT_ESTOP"
	}, "SOFT_ESTOP reflected after Zone E-Stop despite combined 1100 emergency flag")

	// Hardware E-Stop (driver_emc=true) while soft E-Stop is active -> HARDWARE_ESTOP wins & RESUME rejected!
	sim.postAdmin(t, "/sim/api/faults/emergency", `{"driver_emc": true}`)
	testutil.Eventually(t, 3*time.Second, func() bool {
		d, _ := reg.Get(ref.ID)
		return d.Telemetry != nil && d.Telemetry.Status == canonical.StatusEStop && d.Telemetry.ErrorCode == "HARDWARE_ESTOP"
	}, "HARDWARE_ESTOP reflected when driver_emc=true")

	if ack := sendAndWaitAck(t, hub, ref, acks, canonical.Command{Type: canonical.CmdResume}); ack.Accepted || !strings.Contains(ack.Reason, "hardware emergency stop") {
		t.Fatalf("RESUME with active driver_emc ack = %+v, want hardware emergency stop rejection", ack)
	}
	if ack := sendAndWaitAck(t, hub, ref, acks, canonical.Command{Type: canonical.CmdMove, Params: map[string]any{"locationId": "AMR-STN-04"}}); ack.Accepted {
		t.Fatalf("MOVE accepted while latch preserved after hardware E-Stop RESUME rejection: %+v", ack)
	}

	sim.postAdmin(t, "/sim/api/faults/emergency", `{"driver_emc": false}`)
	if ack := sendAndWaitAck(t, hub, ref, acks, canonical.Command{Type: canonical.CmdResume}); !ack.Accepted {
		t.Fatalf("RESUME after driver_emc cleared rejected: %+v", ack)
	}

	// Physical emergency button while NOT latched in soft E-Stop -> HARDWARE_ESTOP, auto-latches internally,
	// RESUME rejected while pressed, stays SOFT_ESTOP after release until explicit RESUME!
	sim.postAdmin(t, "/sim/api/faults/emergency", `{"emergency": true}`)
	testutil.Eventually(t, 3*time.Second, func() bool {
		d, _ := reg.Get(ref.ID)
		return d.Telemetry != nil && d.Telemetry.Status == canonical.StatusEStop && d.Telemetry.ErrorCode == "HARDWARE_ESTOP"
	}, "HARDWARE_ESTOP reflected on physical emergency button while unlatched")
	if ack := sendAndWaitAck(t, hub, ref, acks, canonical.Command{Type: canonical.CmdResume}); ack.Accepted || !strings.Contains(ack.Reason, "hardware emergency stop") {
		t.Fatalf("RESUME on unlatched physical emergency ack = %+v, want hardware emergency stop rejection", ack)
	}
	sim.postAdmin(t, "/sim/api/faults/emergency", `{"emergency": false}`)
	testutil.Eventually(t, 3*time.Second, func() bool {
		d, _ := reg.Get(ref.ID)
		return d.Telemetry != nil && d.Telemetry.Status == canonical.StatusEStop && d.Telemetry.ErrorCode == "SOFT_ESTOP"
	}, "stays latched in SOFT_ESTOP after physical emergency cleared (never auto-IDLE)")
	if ack := sendAndWaitAck(t, hub, ref, acks, canonical.Command{Type: canonical.CmdResume}); !ack.Accepted {
		t.Fatalf("explicit RESUME after physical emergency cleared: %+v", ack)
	}
	testutil.Eventually(t, 3*time.Second, func() bool {
		d, _ := reg.Get(ref.ID)
		return d.Telemetry != nil && d.Telemetry.Status == canonical.StatusIdle
	}, "returns to IDLE only after explicit RESUME")
}

func TestSEERAMRRestartMidMissionCorruptStateAndDuplicateAcrossRestart(t *testing.T) {
	sim := startLiveSEERSim(t, 1.0)
	hub := membus.NewHub()
	reg := registry.New()
	if err := reg.Watch(hub.Connect(nil)); err != nil {
		t.Fatal(err)
	}

	ref := canonical.DeviceRef{Site: seerIntegSite, Zone: seerIntegZone, Class: "amr", ID: "VAMR-INTEG-02"}
	bindings, _ := seer.NewStaticBindings(map[string]string{
		"PORT-HANDOVER-01": "LM1",
		"AMR-STN-04":       "LM17",
	})
	dir := t.TempDir()
	statePath := filepath.Join(dir, "state.json")
	acks := testutil.Collect(t, hub.Connect(nil), ref.Topic(canonical.KindAck))

	// 1. Start adapter 1, RESUME, launch mission with fixed commandId.
	h1 := startIntegAdapter(t, hub, ref, sim.clientConfig(), statePath, bindings, 30*time.Millisecond, 1500*time.Millisecond, 25*time.Millisecond)
	testutil.Eventually(t, 3*time.Second, func() bool {
		d, ok := reg.Get(ref.ID)
		return ok && d.Online && d.Telemetry != nil
	}, "adapter 1 online")

	if ack := sendAndWaitAck(t, hub, ref, acks, canonical.Command{CommandID: "init-res", Type: canonical.CmdResume}); !ack.Accepted {
		t.Fatalf("init RESUME: %+v", ack)
	}
	if ack := sendAndWaitAck(t, hub, ref, acks, canonical.Command{
		CommandID: "mission-cmd-42",
		Type:      canonical.CmdMove,
		Params:    map[string]any{"locationId": "AMR-STN-04"},
	}); !ack.Accepted {
		t.Fatalf("MOVE mission-cmd-42: %+v", ack)
	}
	testutil.Eventually(t, 3*time.Second, func() bool {
		d, _ := reg.Get(ref.ID)
		return d.Telemetry != nil && d.Telemetry.Status == canonical.StatusBusy && !d.Telemetry.Stopped
	}, "robot actively driving before adapter restart")

	// 2. Stop adapter 1 mid-mission while real simulator keeps driving!
	h1.stop(t)

	// 3. Restart adapter 2 on the same statePath: MUST report honest Stopped=false & NOT stop/cancel robot!
	h2 := startIntegAdapter(t, hub, ref, sim.clientConfig(), statePath, bindings, 30*time.Millisecond, 1500*time.Millisecond, 25*time.Millisecond)
	testutil.Eventually(t, 3*time.Second, func() bool {
		d, ok := reg.Get(ref.ID)
		return ok && d.Online && d.Telemetry != nil && d.Telemetry.Status == canonical.StatusBusy && !d.Telemetry.Stopped && d.Telemetry.JobState == "RUNNING"
	}, "restarted adapter reports honest Stopped=false while simulator still drives")

	if st := sim.getState(t); st.State.TaskStatus != seer.TaskStatusRunning {
		t.Fatalf("simulator task_status = %d after adapter restart, want %d (RUNNING — no auto command)", st.State.TaskStatus, seer.TaskStatusRunning)
	}

	// 4. Cancel mission, then re-send EXACT same commandId across restart -> MUST reject duplicate!
	if ack := sendAndWaitAck(t, hub, ref, acks, canonical.Command{CommandID: "cancel-after-restart", Type: canonical.CmdCancel}); !ack.Accepted {
		t.Fatalf("CANCEL: %+v", ack)
	}
	testutil.Eventually(t, 3*time.Second, func() bool {
		d, _ := reg.Get(ref.ID)
		return d.Telemetry != nil && d.Telemetry.Stopped
	}, "robot stopped after cancel")

	if ack := sendAndWaitAck(t, hub, ref, acks, canonical.Command{
		CommandID: "mission-cmd-42",
		Type:      canonical.CmdMove,
		Params:    map[string]any{"locationId": "AMR-STN-04"},
	}); ack.Accepted || !strings.Contains(ack.Reason, "duplicate") {
		t.Fatalf("duplicate commandId across restart ack = %+v, want rejected duplicate", ack)
	}
	if st := sim.getState(t); st.State.TaskStatus == seer.TaskStatusRunning {
		t.Fatal("duplicate commandId unexpectedly started a second navigation task")
	}
	h2.stop(t)

	// 5. Corrupt state file -> starts fail-safe latched, rejects MOVE until explicit RESUME.
	corruptPath := filepath.Join(dir, "corrupt.json")
	if err := os.WriteFile(corruptPath, []byte("{corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	h3 := startIntegAdapter(t, hub, ref, sim.clientConfig(), corruptPath, bindings, 30*time.Millisecond, 1500*time.Millisecond, 25*time.Millisecond)
	testutil.Eventually(t, 3*time.Second, func() bool {
		d, ok := reg.Get(ref.ID)
		return ok && d.Online && d.Telemetry != nil && d.Telemetry.Status == canonical.StatusEStop
	}, "corrupt state file starts fail-safe latched")
	if ack := sendAndWaitAck(t, hub, ref, acks, canonical.Command{Type: canonical.CmdMove, Params: map[string]any{"locationId": "AMR-STN-04"}}); ack.Accepted {
		t.Fatalf("MOVE accepted on corrupt state startup: %+v", ack)
	}
	h3.stop(t)
}

func TestSEERAMRHungTCPReconnectLeakAndKillMidRun(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	sim := startLiveSEERSim(t, 1.0)
	hub := membus.NewHub()
	reg := registry.New()
	if err := reg.Watch(hub.Connect(nil)); err != nil {
		t.Fatal(err)
	}
	sup, err := safety.New(safety.Config{Site: seerIntegSite, Zone: seerIntegZone, Timeout: 250 * time.Millisecond, StaleAfter: time.Minute}, hub.Connect(nil), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := sup.Start(ctx); err != nil {
		t.Fatal(err)
	}

	ref := canonical.DeviceRef{Site: seerIntegSite, Zone: seerIntegZone, Class: "amr", ID: "VAMR-INTEG-03"}
	bindings, _ := seer.NewStaticBindings(map[string]string{
		"PORT-HANDOVER-01": "LM1",
		"AMR-STN-04":       "LM17",
	})
	statePath := filepath.Join(t.TempDir(), "state.json")
	stInit, _ := seer.OpenStateStore(statePath)
	if err := stInit.SetSoftEStopLatched(false); err != nil {
		t.Fatal(err)
	}
	acks := testutil.Collect(t, hub.Connect(nil), ref.Topic(canonical.KindAck))

	// ReadTimeout (1.2s) > StaleAfter (200ms) so TCP genuinely stays open while drop_rate=1.0!
	cfg := sim.clientConfig()
	cfg.ReadTimeout = 1200 * time.Millisecond
	cfg.BackoffMin = 15 * time.Millisecond
	cfg.BackoffMax = 40 * time.Millisecond

	baseGoroutines := runtime.NumGoroutine()
	h := startIntegAdapter(t, hub, ref, cfg, statePath, bindings, 30*time.Millisecond, 200*time.Millisecond, 25*time.Millisecond)

	testutil.Eventually(t, 3*time.Second, func() bool {
		d, ok := reg.Get(ref.ID)
		return ok && d.Online && d.Telemetry != nil && d.Telemetry.Stopped && !d.Telemetry.Stale
	}, "adapter fresh & stationary on live simulator")

	// 1. Hung simulator (TCP stays open, drops 100% of responses) -> Stale=true & Stopped=false!
	sim.postAdmin(t, "/sim/api/network", `{"latency_ms": 0, "drop_rate": 1.0}`)
	testutil.Eventually(t, 3*time.Second, func() bool {
		d, ok := reg.Get(ref.ID)
		return ok && d.Telemetry != nil && d.Telemetry.Stale && !d.Telemetry.Stopped
	}, "hung simulator produces Stale=true and Stopped=false")

	res, err := sup.Trigger(ctx, "hung-sim-check")
	if err != nil {
		t.Fatalf("sup.Trigger: %v", err)
	}
	if res.Complete || len(res.Pending) != 1 || res.Pending[0] != ref.ID {
		t.Fatalf("safety result while simulator hung = %+v, want Complete=false Pending=[%s]", res, ref.ID)
	}

	// Restore simulator network replies and release soft E-Stop latch set by sup.Trigger.
	sim.postAdmin(t, "/sim/api/network", `{"latency_ms": 0, "drop_rate": 0.0}`)
	testutil.Eventually(t, 4*time.Second, func() bool {
		d, ok := reg.Get(ref.ID)
		return ok && d.Online && d.Telemetry != nil && !d.Telemetry.Stale
	}, "adapter recovers after network unhang")
	if ack := sendAndWaitAck(t, hub, ref, acks, canonical.Command{Type: canonical.CmdResume}); !ack.Accepted {
		t.Fatalf("RESUME after unhang: %+v", ack)
	}

	// 2. Repeated forced disconnects via Admin API: no socket leak in simulator and no goroutine leak!
	for i := 0; i < 10; i++ {
		sim.postAdmin(t, "/sim/api/network/disconnect", `{"role": ""}`)
		testutil.Eventually(t, 3*time.Second, func() bool {
			d, ok := reg.Get(ref.ID)
			if !ok || !d.Online || d.Telemetry == nil || d.Telemetry.Stale {
				return false
			}
			// Confirm simulator sees active status connection again and total sockets stay bounded.
			st := sim.getState(t)
			statusOpen := false
			total := 0
			for _, p := range st.Ports {
				total += p.Connections
				if p.Role == "status" && p.Connections > 0 {
					statusOpen = true
				}
			}
			return statusOpen && total <= 6
		}, fmt.Sprintf("clean reconnect cycle %d", i+1))
	}
	if conns := sim.totalConnections(t); conns == 0 || conns > 6 {
		t.Fatalf("simulator open TCP connections after 10 disconnect cycles = %d, want 1..6 (no leak)", conns)
	}

	// 3. Start moving, then kill simulator mid-run -> immediate OFFLINE and Stopped=false!
	if ack := sendAndWaitAck(t, hub, ref, acks, canonical.Command{
		Type:   canonical.CmdMove,
		Params: map[string]any{"locationId": "AMR-STN-04"},
	}); !ack.Accepted {
		t.Fatalf("MOVE before kill: %+v", ack)
	}
	testutil.Eventually(t, 3*time.Second, func() bool {
		d, _ := reg.Get(ref.ID)
		return d.Telemetry != nil && !d.Telemetry.Stopped
	}, "robot moving before simulator kill")

	sim.kill()
	testutil.Eventually(t, 3*time.Second, func() bool {
		d, ok := reg.Get(ref.ID)
		return ok && !d.Online && d.Telemetry != nil && !d.Telemetry.Stopped
	}, "adapter reports OFFLINE and Stopped=false when simulator is killed mid-run")

	h.stop(t)
	testutil.Eventually(t, 3*time.Second, func() bool {
		return runtime.NumGoroutine() <= baseGoroutines+6
	}, "goroutine count returns to baseline without leak")
}

func TestSEERAMRTaskStatusTransitionsAndDesyncFaultModes(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Use faster timeScale=5.0 so we can also verify COMPLETED(4) -> new MOVE quickly.
	sim := startLiveSEERSim(t, 5.0)
	hub := membus.NewHub()
	reg := registry.New()
	if err := reg.Watch(hub.Connect(nil)); err != nil {
		t.Fatal(err)
	}
	sup, err := safety.New(safety.Config{Site: seerIntegSite, Zone: seerIntegZone, Timeout: 2 * time.Second, StaleAfter: time.Minute}, hub.Connect(nil), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := sup.Start(ctx); err != nil {
		t.Fatal(err)
	}

	ref := canonical.DeviceRef{Site: seerIntegSite, Zone: seerIntegZone, Class: "amr", ID: "VAMR-INTEG-04"}
	bindings, _ := seer.NewStaticBindings(map[string]string{
		"LOC-HOME":  "LM1",
		"LOC-NEAR":  "LM2",
		"LOC-FAR":   "LM17",
		"LOC-MID":   "LM5",
	})
	statePath := filepath.Join(t.TempDir(), "state.json")
	acks := testutil.Collect(t, hub.Connect(nil), ref.Topic(canonical.KindAck))

	startIntegAdapter(t, hub, ref, sim.clientConfig(), statePath, bindings, 30*time.Millisecond, 1500*time.Millisecond, 25*time.Millisecond)
	testutil.Eventually(t, 3*time.Second, func() bool {
		d, ok := reg.Get(ref.ID)
		return ok && d.Online && d.Telemetry != nil
	}, "adapter online")

	if ack := sendAndWaitAck(t, hub, ref, acks, canonical.Command{Type: canonical.CmdResume}); !ack.Accepted {
		t.Fatalf("initial RESUME: %+v", ack)
	}

	// --- Mode 1: Consistent simulator (default desync_stop_legs=false) ---
	// (a) CANCEL -> new MOVE accepted.
	if ack := sendAndWaitAck(t, hub, ref, acks, canonical.Command{Type: canonical.CmdMove, Params: map[string]any{"locationId": "LOC-FAR"}}); !ack.Accepted {
		t.Fatalf("MOVE before CANCEL: %+v", ack)
	}
	testutil.Eventually(t, 3*time.Second, func() bool {
		d, _ := reg.Get(ref.ID)
		return d.Telemetry != nil && d.Telemetry.JobState == "RUNNING"
	}, "running before cancel")

	// (c1) MOVE while RUNNING rejected.
	if ack := sendAndWaitAck(t, hub, ref, acks, canonical.Command{Type: canonical.CmdMove, Params: map[string]any{"locationId": "LOC-MID"}}); ack.Accepted {
		t.Fatalf("MOVE accepted while RUNNING: %+v", ack)
	}

	// (c2) PAUSE -> MOVE while SUSPENDED rejected.
	if ack := sendAndWaitAck(t, hub, ref, acks, canonical.Command{Type: canonical.CmdPause}); !ack.Accepted {
		t.Fatalf("PAUSE: %+v", ack)
	}
	testutil.Eventually(t, 3*time.Second, func() bool {
		d, _ := reg.Get(ref.ID)
		return d.Telemetry != nil && d.Telemetry.JobState == "PAUSED"
	}, "paused")
	if ack := sendAndWaitAck(t, hub, ref, acks, canonical.Command{Type: canonical.CmdMove, Params: map[string]any{"locationId": "LOC-MID"}}); ack.Accepted {
		t.Fatalf("MOVE accepted while PAUSED: %+v", ack)
	}

	if ack := sendAndWaitAck(t, hub, ref, acks, canonical.Command{Type: canonical.CmdCancel}); !ack.Accepted {
		t.Fatalf("CANCEL: %+v", ack)
	}
	if ack := sendAndWaitAck(t, hub, ref, acks, canonical.Command{Type: canonical.CmdMove, Params: map[string]any{"locationId": "LOC-FAR"}}); !ack.Accepted {
		t.Fatalf("(a) MOVE after CANCEL rejected: %+v", ack)
	}

	// (b) Zone E-Stop (6004 + 2000 + priority 3003) -> RESUME -> new MOVE accepted!
	testutil.Eventually(t, 3*time.Second, func() bool {
		d, _ := reg.Get(ref.ID)
		return d.Telemetry != nil && d.Telemetry.JobState == "RUNNING"
	}, "running before E-Stop")
	res, err := sup.Trigger(ctx, "test-estop-then-move")
	if err != nil || !res.Complete || res.Stopped != 1 {
		t.Fatalf("E-Stop result = %+v err=%v", res, err)
	}
	if ack := sendAndWaitAck(t, hub, ref, acks, canonical.Command{Type: canonical.CmdResume}); !ack.Accepted {
		t.Fatalf("RESUME after E-Stop: %+v", ack)
	}
	if ack := sendAndWaitAck(t, hub, ref, acks, canonical.Command{Type: canonical.CmdMove, Params: map[string]any{"locationId": "LOC-NEAR"}}); !ack.Accepted {
		t.Fatalf("(b) MOVE after E-Stop + RESUME rejected: %+v", ack)
	}

	// (d) Wait for short move to COMPLETED(4) -> new MOVE accepted!
	testutil.Eventually(t, 6*time.Second, func() bool {
		d, _ := reg.Get(ref.ID)
		return d.Telemetry != nil && d.Telemetry.JobState == "COMPLETED" && d.Telemetry.Stopped
	}, "short MOVE reaches COMPLETED(4)")
	if ack := sendAndWaitAck(t, hub, ref, acks, canonical.Command{Type: canonical.CmdMove, Params: map[string]any{"locationId": "LOC-FAR"}}); !ack.Accepted {
		t.Fatalf("(d) MOVE after COMPLETED rejected: %+v", ack)
	}

	// --- Mode 2A: Fault-injected 1100/1110 desync where 3003 CAN clean stale legs ---
	sim.postAdmin(t, "/sim/api/faults/task-desync", `{"desync_stop_legs": true, "sticky_active_legs": false}`)
	// Stop via Admin API (calls StopRobot 2000 without 3003 -> 1100=Canceled(6), 1110 leg=Running(2)!).
	sim.postAdmin(t, "/sim/api/navigate", `{"action": "stop"}`)
	testutil.Eventually(t, 3*time.Second, func() bool {
		return sim.getState(t).State.TaskStatus == seer.TaskStatusCanceled
	}, "simulator 1100 reports Canceled(6) while 1110 retains stale leg(2)")

	// Adapter MUST detect 1100/1110 mismatch, send 3003, re-read until clean + is_stop=true, and accept MOVE!
	if ack := sendAndWaitAck(t, hub, ref, acks, canonical.Command{Type: canonical.CmdMove, Params: map[string]any{"locationId": "LOC-MID"}}); !ack.Accepted {
		t.Fatalf("desync mode 2A (cleanable by 3003) rejected MOVE: %+v", ack)
	}

	// --- Mode 2B: Fault-injected sticky 1100/1110 desync where 3003 CANNOT clean stale legs ---
	sim.postAdmin(t, "/sim/api/faults/task-desync", `{"desync_stop_legs": true, "sticky_active_legs": true}`)
	sim.postAdmin(t, "/sim/api/navigate", `{"action": "stop"}`)
	testutil.Eventually(t, 3*time.Second, func() bool {
		return sim.getState(t).State.TaskStatus == seer.TaskStatusCanceled
	}, "simulator in sticky desync state")

	ack := sendAndWaitAck(t, hub, ref, acks, canonical.Command{Type: canonical.CmdMove, Params: map[string]any{"locationId": "LOC-FAR"}})
	if ack.Accepted || !strings.Contains(ack.Reason, "1100:") || !strings.Contains(ack.Reason, "1110:") {
		t.Fatalf("desync mode 2B (sticky) ack = %+v, want rejection containing both 1100 and 1110 states", ack)
	}
}

func TestSEERAMRHardwareEStopLatchAndCancelBothSimulatorModes(t *testing.T) {
	sim := startLiveSEERSim(t, 1.0)
	hub := membus.NewHub()
	reg := registry.New()
	if err := reg.Watch(hub.Connect(nil)); err != nil {
		t.Fatal(err)
	}

	ref := canonical.DeviceRef{Site: seerIntegSite, Zone: seerIntegZone, Class: "amr", ID: "VAMR-INTEG-05"}
	bindings, _ := seer.NewStaticBindings(map[string]string{
		"LOC-HOME": "LM1",
		"LOC-FAR":  "LM17",
		"LOC-MID":  "LM5",
	})
	statePath := filepath.Join(t.TempDir(), "state.json")
	acks := testutil.Collect(t, hub.Connect(nil), ref.Topic(canonical.KindAck))

	h1 := startIntegAdapter(t, hub, ref, sim.clientConfig(), statePath, bindings, 30*time.Millisecond, 1500*time.Millisecond, 25*time.Millisecond)
	testutil.Eventually(t, 3*time.Second, func() bool {
		d, ok := reg.Get(ref.ID)
		return ok && d.Online && d.Telemetry != nil
	}, "adapter 1 online")
	if ack := sendAndWaitAck(t, hub, ref, acks, canonical.Command{Type: canonical.CmdResume}); !ack.Accepted {
		t.Fatalf("init RESUME: %+v", ack)
	}
	testutil.Eventually(t, 3*time.Second, func() bool {
		d, _ := reg.Get(ref.ID)
		return d.Telemetry != nil && d.Telemetry.Status == canonical.StatusIdle
	}, "robot idle")

	// === Mode 1: Harsh default simulator (cancel_task_on_hw_estop = false) ===
	// (a) Idle unlatched -> driver_emc ON then OFF -> stays latched SOFT_ESTOP (NO 6004 sent!) -> RESUME accepted.
	sim.postAdmin(t, "/sim/api/faults/emergency", `{"driver_emc": true}`)
	testutil.Eventually(t, 3*time.Second, func() bool {
		d, _ := reg.Get(ref.ID)
		return d.Telemetry != nil && d.Telemetry.Status == canonical.StatusEStop && d.Telemetry.ErrorCode == "HARDWARE_ESTOP"
	}, "(a) HARDWARE_ESTOP on driver_emc=true")
	if st := sim.getState(t); st.State.SoftEmc {
		t.Fatal("(a) adapter must NOT send 6004(true) when latching hardware E-Stop internally")
	}

	sim.postAdmin(t, "/sim/api/faults/emergency", `{"driver_emc": false}`)
	testutil.Eventually(t, 3*time.Second, func() bool {
		d, _ := reg.Get(ref.ID)
		return d.Telemetry != nil && d.Telemetry.Status == canonical.StatusEStop && d.Telemetry.ErrorCode == "SOFT_ESTOP"
	}, "(a) remains SOFT_ESTOP after driver_emc=false (never auto-IDLE)")
	if ack := sendAndWaitAck(t, hub, ref, acks, canonical.Command{Type: canonical.CmdMove, Params: map[string]any{"locationId": "LOC-FAR"}}); ack.Accepted {
		t.Fatalf("(a) MOVE accepted while latched after hardware E-Stop: %+v", ack)
	}
	if ack := sendAndWaitAck(t, hub, ref, acks, canonical.Command{Type: canonical.CmdResume}); !ack.Accepted {
		t.Fatalf("(a) RESUME after driver_emc cleared: %+v", ack)
	}
	testutil.Eventually(t, 3*time.Second, func() bool {
		d, _ := reg.Get(ref.ID)
		return d.Telemetry != nil && d.Telemetry.Status == canonical.StatusIdle
	}, "(a) IDLE after explicit RESUME")

	// (c) Harsh mode: driver_emc ON then OFF mid-mission -> adapter cancels mission via 3003 -> mission NEVER resumes!
	if ack := sendAndWaitAck(t, hub, ref, acks, canonical.Command{Type: canonical.CmdMove, Params: map[string]any{"locationId": "LOC-FAR"}}); !ack.Accepted {
		t.Fatalf("(c) MOVE LM17: %+v", ack)
	}
	testutil.Eventually(t, 3*time.Second, func() bool {
		d, _ := reg.Get(ref.ID)
		return d.Telemetry != nil && d.Telemetry.JobState == "RUNNING" && !d.Telemetry.Stopped
	}, "(c) robot driving before driver_emc")

	sim.postAdmin(t, "/sim/api/faults/emergency", `{"driver_emc": true}`)
	testutil.Eventually(t, 3*time.Second, func() bool {
		st := sim.getState(t)
		return st.State.TaskStatus == seer.TaskStatusCanceled
	}, "(c) adapter cancels active mission via 3003 even in harsh simulator mode")

	sim.postAdmin(t, "/sim/api/faults/emergency", `{"driver_emc": false}`)
	testutil.Eventually(t, 3*time.Second, func() bool {
		d, _ := reg.Get(ref.ID)
		return d.Telemetry != nil && d.Telemetry.Status == canonical.StatusEStop && d.Telemetry.ErrorCode == "SOFT_ESTOP" && d.Telemetry.Stopped
	}, "(c) stays stopped & SOFT_ESTOP after driver_emc=false; mission does not auto-resume")
	if st := sim.getState(t); st.State.TaskStatus == seer.TaskStatusRunning {
		t.Fatal("(c) mission unexpectedly resumed after hardware E-Stop cleared")
	}

	// (b) Restart adapter right after hardware E-Stop cleared -> stays latched SOFT_ESTOP & retains durable trace!
	h1.stop(t)
	h2 := startIntegAdapter(t, hub, ref, sim.clientConfig(), statePath, bindings, 30*time.Millisecond, 1500*time.Millisecond, 25*time.Millisecond)
	testutil.Eventually(t, 3*time.Second, func() bool {
		d, ok := reg.Get(ref.ID)
		return ok && d.Online && d.Telemetry != nil && d.Telemetry.Status == canonical.StatusEStop && d.Telemetry.ErrorCode == "SOFT_ESTOP"
	}, "(b) restarted adapter remains latched SOFT_ESTOP")
	persisted, err := seer.OpenStateStore(statePath)
	if err != nil {
		t.Fatalf("reopen state file: %v", err)
	}
	if !persisted.HardwareEStopPending() || persisted.LastHardwareEStopAt() == nil || len(persisted.HardwareEStopEvents()) == 0 {
		t.Fatalf("(b) durable hardware E-Stop trace missing after restart: pending=%v at=%v events=%+v",
			persisted.HardwareEStopPending(), persisted.LastHardwareEStopAt(), persisted.HardwareEStopEvents())
	}
	if ack := sendAndWaitAck(t, hub, ref, acks, canonical.Command{Type: canonical.CmdResume}); !ack.Accepted {
		t.Fatalf("(b) RESUME after restart: %+v", ack)
	}
	testutil.Eventually(t, 3*time.Second, func() bool {
		d, _ := reg.Get(ref.ID)
		return d.Telemetry != nil && d.Telemetry.Status == canonical.StatusIdle
	}, "(b) IDLE after RESUME")

	// (d) Flickering hardware E-Stop (briefly ON until adapter sees it, then immediately OFF) -> still latched!
	sim.postAdmin(t, "/sim/api/faults/emergency", `{"driver_emc": true}`)
	testutil.Eventually(t, 3*time.Second, func() bool {
		d, _ := reg.Get(ref.ID)
		return d.Telemetry != nil && d.Telemetry.ErrorCode == "HARDWARE_ESTOP"
	}, "(d) adapter observes brief driver_emc pulse")
	sim.postAdmin(t, "/sim/api/faults/emergency", `{"driver_emc": false}`)
	testutil.Eventually(t, 3*time.Second, func() bool {
		d, _ := reg.Get(ref.ID)
		return d.Telemetry != nil && d.Telemetry.Status == canonical.StatusEStop && d.Telemetry.ErrorCode == "SOFT_ESTOP"
	}, "(d) brief driver_emc pulse stays latched SOFT_ESTOP")
	if ack := sendAndWaitAck(t, hub, ref, acks, canonical.Command{Type: canonical.CmdResume}); !ack.Accepted {
		t.Fatalf("(d) RESUME after flicker: %+v", ack)
	}
	testutil.Eventually(t, 3*time.Second, func() bool {
		d, _ := reg.Get(ref.ID)
		return d.Telemetry != nil && d.Telemetry.Status == canonical.StatusIdle
	}, "(d) IDLE after RESUME")

	// === Mode 2: Optional auto-cancel simulator switch (cancel_task_on_hw_estop = true) ===
	sim.postAdmin(t, "/sim/api/faults/hw-estop-policy", `{"cancel_task_on_hw_estop": true}`)
	if ack := sendAndWaitAck(t, hub, ref, acks, canonical.Command{Type: canonical.CmdMove, Params: map[string]any{"locationId": "LOC-MID"}}); !ack.Accepted {
		t.Fatalf("mode 2 MOVE: %+v", ack)
	}
	testutil.Eventually(t, 3*time.Second, func() bool {
		d, _ := reg.Get(ref.ID)
		return d.Telemetry != nil && d.Telemetry.JobState == "RUNNING"
	}, "mode 2 robot running")

	sim.postAdmin(t, "/sim/api/faults/emergency", `{"driver_emc": true}`)
	testutil.Eventually(t, 3*time.Second, func() bool {
		d, _ := reg.Get(ref.ID)
		return d.Telemetry != nil && d.Telemetry.ErrorCode == "HARDWARE_ESTOP"
	}, "mode 2 HARDWARE_ESTOP")

	sim.postAdmin(t, "/sim/api/faults/emergency", `{"driver_emc": false}`)
	testutil.Eventually(t, 3*time.Second, func() bool {
		d, _ := reg.Get(ref.ID)
		return d.Telemetry != nil && d.Telemetry.Status == canonical.StatusEStop && d.Telemetry.ErrorCode == "SOFT_ESTOP" && d.Telemetry.Stopped
	}, "mode 2 stays latched SOFT_ESTOP & stopped after release")
	if ack := sendAndWaitAck(t, hub, ref, acks, canonical.Command{Type: canonical.CmdResume}); !ack.Accepted {
		t.Fatalf("mode 2 RESUME: %+v", ack)
	}
	if ack := sendAndWaitAck(t, hub, ref, acks, canonical.Command{Type: canonical.CmdMove, Params: map[string]any{"locationId": "LOC-FAR"}}); !ack.Accepted {
		t.Fatalf("mode 2 new MOVE after RESUME: %+v", ack)
	}
	h2.stop(t)
}
