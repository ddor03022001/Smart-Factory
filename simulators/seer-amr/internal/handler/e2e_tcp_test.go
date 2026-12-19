package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"path/filepath"
	"testing"
	"time"

	"virtual_amr/internal/config"
	"virtual_amr/internal/mapstore"
	"virtual_amr/internal/protocol"
	"virtual_amr/internal/sim"
)

func sendTCPReq(t *testing.T, conn net.Conn, reqID uint16, seq uint16, payload interface{}) (uint16, []byte) {
	t.Helper()
	var body []byte
	var err error
	if payload != nil {
		body, err = json.Marshal(payload)
		if err != nil {
			t.Fatalf("marshal req %d: %v", reqID, err)
		}
	}
	if err := protocol.WriteFrame(conn, reqID, seq, body); err != nil {
		t.Fatalf("write req %d: %v", reqID, err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	frame, err := protocol.ReadFrame(conn)
	if err != nil {
		t.Fatalf("read resp for req %d: %v", reqID, err)
	}
	if frame.Seq != seq {
		t.Fatalf("seq mismatch for req %d: want %d got %d", reqID, seq, frame.Seq)
	}
	if frame.MsgType != protocol.ResponseID(reqID) {
		t.Fatalf("resID mismatch for req %d: want %d got %d", reqID, protocol.ResponseID(reqID), frame.MsgType)
	}
	return frame.MsgType, frame.Body
}

func TestFullE2ETCPAndUDPSlam(t *testing.T) {
	// Bind an ephemeral UDP listener to verify real UDP SLAM protobuf delivery
	udpAddr, err := net.ResolveUDPAddr("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("resolve udp: %v", err)
	}
	udpConn, err := net.ListenUDP("udp", udpAddr)
	if err != nil {
		t.Fatalf("listen udp: %v", err)
	}
	defer udpConn.Close()
	udpPort := udpConn.LocalAddr().(*net.UDPAddr).Port

	cfg := config.DefaultConfig()
	cfg.MapsDir = filepath.Join("..", "..", "maps")
	cfg.InitialMap = "rd0202"
	cfg.InitialStation = "LM1"
	cfg.SlamUDPHost = "127.0.0.1"
	cfg.SlamUDPPort = udpPort
	cfg.SlamStreamHz = 20
	cfg.TimeScale = 5.0

	store := mapstore.NewStore(cfg.MapsDir)
	if _, err := store.LoadOrSwitch(cfg.InitialMap); err != nil {
		t.Fatalf("load map: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	eng := sim.NewEngine(cfg, store)
	eng.Start(ctx)

	disp := NewDispatcher(eng)
	mgr := protocol.NewServerManager("127.0.0.1", []protocol.PortSpec{
		{Role: protocol.PortStatus, Port: 0},
		{Role: protocol.PortControl, Port: 0},
		{Role: protocol.PortNavigation, Port: 0},
		{Role: protocol.PortConfig, Port: 0},
		{Role: protocol.PortOther, Port: 0},
	}, disp.Handle)

	if err := mgr.Start(ctx); err != nil {
		t.Fatalf("start tcp manager: %v", err)
	}
	defer mgr.Stop()

	dialRole := func(role protocol.PortRole) net.Conn {
		c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", mgr.BoundPort(role)), 2*time.Second)
		if err != nil {
			t.Fatalf("dial %s: %v", role, err)
		}
		return c
	}

	statusConn := dialRole(protocol.PortStatus)
	defer statusConn.Close()
	controlConn := dialRole(protocol.PortControl)
	defer controlConn.Close()
	navConn := dialRole(protocol.PortNavigation)
	defer navConn.Close()
	configConn := dialRole(protocol.PortConfig)
	defer configConn.Close()
	otherConn := dialRole(protocol.PortOther)
	defer otherConn.Close()
	// Second concurrent connection to Other port (mirrors control AMR's pushClient)
	pushConn := dialRole(protocol.PortOther)
	defer pushConn.Close()

	// 1. Status queries
	_, body := sendTCPReq(t, statusConn, protocol.ReqInfo, 1, nil)
	var info map[string]interface{}
	if err := json.Unmarshal(body, &info); err != nil || info["model"] == "" {
		t.Fatalf("invalid Info response: %s", string(body))
	}

	_, body = sendTCPReq(t, statusConn, protocol.ReqStationInfoCurrentMap, 2, nil)
	var stResp struct {
		Stations []map[string]interface{} `json:"stations"`
		RetCode  int                      `json:"ret_code"`
	}
	if err := json.Unmarshal(body, &stResp); err != nil || len(stResp.Stations) != 24 {
		t.Fatalf("expected 24 stations, got err=%v count=%d", err, len(stResp.Stations))
	}

	_, body = sendTCPReq(t, statusConn, protocol.ReqLaser, 3, map[string]bool{"return_beams3D": false})
	var laserResp struct {
		Lasers []struct {
			Beams []interface{} `json:"beams"`
		} `json:"lasers"`
	}
	if err := json.Unmarshal(body, &laserResp); err != nil || len(laserResp.Lasers) != 1 || len(laserResp.Lasers[0].Beams) < 100 {
		t.Fatalf("unexpected laser response: err=%v len=%d", err, len(laserResp.Lasers))
	}

	_, body = sendTCPReq(t, statusConn, protocol.ReqRobotStatusAll1, 4, map[string]bool{"return_laser": false})
	var all1 map[string]interface{}
	if err := json.Unmarshal(body, &all1); err != nil || all1["current_map"] != "rd0202" {
		t.Fatalf("unexpected All1 response: %v", all1["current_map"])
	}

	// 2. Navigation: GetNavigatePath + DesignatedNavigation
	_, body = sendTCPReq(t, navConn, protocol.ReqGetNavigatePath, 10, map[string]string{"id": "LM3"})
	var pathResp struct {
		Path    []string `json:"path"`
		RetCode int      `json:"ret_code"`
	}
	if err := json.Unmarshal(body, &pathResp); err != nil || pathResp.RetCode != 0 || len(pathResp.Path) < 2 {
		t.Fatalf("unexpected GetNavigatePath: %s", string(body))
	}

	_, body = sendTCPReq(t, navConn, protocol.ReqDesignatedNavigation, 11, map[string]interface{}{
		"move_task_list": []map[string]interface{}{
			{"source_id": "LM1", "id": "LM2", "task_id": "t1"},
			{"source_id": "LM2", "id": "LM3", "task_id": "t2"},
		},
	})
	var navAck baseResponse
	if err := json.Unmarshal(body, &navAck); err != nil || navAck.RetCode != 0 {
		t.Fatalf("DesignatedNavigation failed: %s", string(body))
	}

	// Wait up to 3s (running at 5x speed) for arrival at LM3
	deadline := time.Now().Add(3 * time.Second)
	reached := false
	var seq uint16 = 20
	for time.Now().Before(deadline) {
		seq++
		_, b := sendTCPReq(t, statusConn, protocol.ReqNavigationStatus, seq, nil)
		var ns struct {
			TaskStatus int    `json:"task_status"`
			TargetID   string `json:"target_id"`
		}
		_ = json.Unmarshal(b, &ns)
		if ns.TaskStatus == sim.TaskStatusCompleted {
			reached = true
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !reached {
		t.Fatalf("robot did not finish DesignatedNavigation to LM3 in time")
	}

	// Verify TaskStatus (1110) reports t1 & t2 completed
	_, body = sendTCPReq(t, statusConn, protocol.ReqTaskStatus, 200, map[string]interface{}{"task_ids": []string{"t1", "t2"}})
	var tsResp struct {
		Pkg struct {
			List []struct {
				TaskID string `json:"task_id"`
				Status int    `json:"status"`
			} `json:"task_status_list"`
		} `json:"task_status_package"`
	}
	if err := json.Unmarshal(body, &tsResp); err != nil || len(tsResp.Pkg.List) != 2 || tsResp.Pkg.List[1].Status != sim.TaskStatusCompleted {
		t.Fatalf("unexpected TaskStatus: %s", string(body))
	}

	// 3. Config port: Cmd 2022 GetMap + DownloadMap + Preempt/Release + ClearAllError
	_, body = sendTCPReq(t, configConn, protocol.ReqSwitchMap, 300, nil) // GetMap on Config port
	var getMapResp map[string]interface{}
	if err := json.Unmarshal(body, &getMapResp); err != nil || getMapResp["current_map"] != "rd0202" {
		t.Fatalf("expected GetMap on config port to return current_map=rd0202, got %s", string(body))
	}

	_, body = sendTCPReq(t, configConn, protocol.ReqDownloadMap, 301, map[string]string{"map_name": "rd0202"})
	if len(body) < 100000 {
		t.Fatalf("expected full rd0202 map JSON on DownloadMap, got %d bytes", len(body))
	}

	_, _ = sendTCPReq(t, configConn, protocol.ReqPreemptControl, 302, map[string]string{"nick_name": "tester"})
	_, _ = sendTCPReq(t, configConn, protocol.ReqReleaseControl, 303, nil)

	// 4. Control port: Relocation + OpenLoopMotion + StopRobot
	_, _ = sendTCPReq(t, controlConn, protocol.ReqOpenLoopMotion, 400, map[string]interface{}{"vx": 0.3, "duration": 0.5})
	_, _ = sendTCPReq(t, controlConn, protocol.ReqStopRobot, 401, map[string]interface{}{})

	// 5. Other port: SoftEmergency + MotorEnable + StartSlam -> verify real UDP packet arrives!
	_, _ = sendTCPReq(t, otherConn, protocol.ReqSoftEmergency, 500, map[string]bool{"status": true})
	_, _ = sendTCPReq(t, otherConn, protocol.ReqSoftEmergency, 501, map[string]bool{"status": false})
	_, _ = sendTCPReq(t, otherConn, protocol.ReqMotorEnable, 502, map[string]interface{}{"motor_name": "left", "enable": true})
	_, _ = sendTCPReq(t, otherConn, protocol.ReqStartSlam, 503, map[string]interface{}{"slam_type": 2, "real_time": true})

	udpBuf := make([]byte, 65536)
	_ = udpConn.SetReadDeadline(time.Now().Add(2 * time.Second))
	n, _, err := udpConn.ReadFromUDP(udpBuf)
	if err != nil || n < 32 {
		t.Fatalf("expected UDP SLAM protobuf datagram, got n=%d err=%v", n, err)
	}
	_, _ = sendTCPReq(t, otherConn, protocol.ReqStopSlam, 504, nil)

	// Verify second concurrent connection on Other port still works
	_, _ = sendTCPReq(t, pushConn, protocol.ReqSoftEmergency, 505, map[string]bool{"status": false})
}
