package sim

import (
	"encoding/json"
	"math"
	"path/filepath"
	"testing"

	"virtual_amr/internal/config"
	"virtual_amr/internal/mapstore"
)

func newTestEngine(t *testing.T) *Engine {
	t.Helper()
	cfg := config.DefaultConfig()
	cfg.MapsDir = filepath.Join("..", "..", "maps")
	cfg.InitialMap = "rd0202"
	cfg.InitialStation = "LM1"
	cfg.StationHoldMs = 0 // deterministic stepping without wall-clock hold

	store := mapstore.NewStore(cfg.MapsDir)
	if _, err := store.LoadOrSwitch(cfg.InitialMap); err != nil {
		t.Fatalf("load map: %v", err)
	}
	return NewEngine(cfg, store)
}

func TestPureFixedPathPauseResumeAndComplete(t *testing.T) {
	eng := newTestEngine(t)

	if err := eng.StartPureFixedPath("SELF_POSITION", "LM3"); err != nil {
		t.Fatalf("StartPureFixedPath failed: %v", err)
	}

	// Step for 1s -> should be running
	for i := 0; i < 50; i++ {
		eng.Step(0.02)
	}
	s1 := eng.Snapshot()
	if s1.TaskStatus != TaskStatusRunning {
		t.Fatalf("expected RUNNING(2), got %d", s1.TaskStatus)
	}

	// Pause -> must suspend and stop velocity
	_ = eng.PauseNavigation()
	eng.Step(0.02)
	sp := eng.Snapshot()
	if sp.TaskStatus != TaskStatusSuspended || !sp.IsStop {
		t.Fatalf("expected SUSPENDED(3) & stopped, got status=%d isStop=%v", sp.TaskStatus, sp.IsStop)
	}

	// Resume and run until completion (max 60s simulated time)
	_ = eng.ResumeNavigation()
	for i := 0; i < 3000; i++ {
		eng.Step(0.02)
		if eng.Snapshot().TaskStatus == TaskStatusCompleted {
			break
		}
	}

	done := eng.Snapshot()
	if done.TaskStatus != TaskStatusCompleted {
		t.Fatalf("expected COMPLETED(4), got %d at (%.2f, %.2f)", done.TaskStatus, done.X, done.Y)
	}
	if done.CurrentStation != "LM3" {
		t.Fatalf("expected CurrentStation=LM3, got %q", done.CurrentStation)
	}
	if done.Odo <= 2.0 {
		t.Fatalf("expected positive odometry > 2m, got %.3f", done.Odo)
	}
	if done.BatteryLevel >= 0.85 {
		t.Fatalf("expected battery to drain slightly below 0.85, got %.5f", done.BatteryLevel)
	}
}

func TestSafetyInterlocksAndDynamicObstacleAutoBlock(t *testing.T) {
	eng := newTestEngine(t)

	// Start navigating LM1 -> LM3 (moves in -Y direction)
	if err := eng.StartPureFixedPath("LM1", "LM3"); err != nil {
		t.Fatalf("StartPureFixedPath failed: %v", err)
	}

	// Let robot align heading and start moving
	for i := 0; i < 120; i++ {
		eng.Step(0.02)
	}
	s := eng.Snapshot()
	if s.IsStop {
		t.Fatalf("expected robot to be moving before obstacle injection")
	}

	// Place virtual obstacle directly ahead along -Y
	obs := eng.AddObstacle(s.X, s.Y-0.8, 0.35, "box")
	eng.Step(0.02)
	blk := eng.Snapshot()
	if !blk.Blocked || !blk.AutoBlock || !blk.IsStop {
		t.Fatalf("expected AutoBlock to stop robot, got blocked=%v auto=%v isStop=%v", blk.Blocked, blk.AutoBlock, blk.IsStop)
	}

	// Remove obstacle -> robot resumes automatically
	eng.RemoveObstacle(obs.ID)
	eng.Step(0.02)
	eng.Step(0.02)
	resumed := eng.Snapshot()
	if resumed.Blocked || resumed.IsStop {
		t.Fatalf("expected robot to resume after clearing obstacle, got blocked=%v isStop=%v", resumed.Blocked, resumed.IsStop)
	}

	// Soft emergency stops immediately
	eng.SetSoftEmergency(true)
	eng.Step(0.02)
	if !eng.Snapshot().IsStop {
		t.Fatalf("expected SoftEmergency to stop robot")
	}
	eng.SetSoftEmergency(false)

	// Motor disable stops robot
	_ = eng.SetMotorEnable("left", false)
	eng.Step(0.02)
	if !eng.Snapshot().IsStop {
		t.Fatalf("expected disabled motor to stop robot")
	}
}

func TestAlarmDynamicJSONAndClearOnlyErrors(t *testing.T) {
	eng := newTestEngine(t)
	eng.InjectAlarm("error", "52900", "Path blocked error", "obstacle")
	eng.InjectAlarm("fatal", "50001", "Drive fatal fault", "hardware")

	snap := eng.Snapshot()
	raw, err := json.Marshal(snap.Errors[0])
	if err != nil {
		t.Fatalf("marshal alarm: %v", err)
	}
	var m map[string]interface{}
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("unmarshal alarm: %v", err)
	}
	if _, ok := m["52900"]; !ok {
		t.Fatalf("expected dynamic alarm code key '52900' in %s", string(raw))
	}

	// Cmd 4009 ClearRobotErrors should clear errors but keep fatals
	eng.ClearRobotErrors(nil)
	after := eng.Snapshot()
	if len(after.Errors) != 0 {
		t.Fatalf("expected errors cleared, got %d", len(after.Errors))
	}
	if len(after.Fatals) != 1 {
		t.Fatalf("expected fatal alarm preserved, got %d", len(after.Fatals))
	}
}

func TestCornerTurnSmoothNoChattering(t *testing.T) {
	eng := newTestEngine(t)
	// Place robot at LM24 facing West toward LM14, then turn 90 deg at LM14 -> LM19 -> LM18
	if err := eng.TeleportPose("LM24", 0, 0, 0); err != nil {
		t.Fatalf("teleport LM24: %v", err)
	}
	if err := eng.StartPureFixedPath("LM24", "LM18"); err != nil {
		t.Fatalf("StartPureFixedPath LM24->LM18: %v", err)
	}

	// Track angular velocity sign reversals while turning (chattering would cause dozens of sign flips)
	signFlips := 0
	prevSign := 0
	for i := 0; i < 6000; i++ {
		eng.Step(0.02)
		s := eng.Snapshot()
		curSign := 0
		if s.W > 0.05 {
			curSign = 1
		} else if s.W < -0.05 {
			curSign = -1
		}
		if curSign != 0 {
			if prevSign != 0 && curSign != prevSign {
				signFlips++
			}
			prevSign = curSign
		}
		if s.TaskStatus == TaskStatusCompleted {
			break
		}
	}

	done := eng.Snapshot()
	if done.TaskStatus != TaskStatusCompleted || done.CurrentStation != "LM18" {
		t.Fatalf("expected completed at LM18, got status=%d station=%q", done.TaskStatus, done.CurrentStation)
	}
	// Route LM24 -> LM14 (right turn) -> LM19 (right turn) -> LM18 has at most 2 real turns (<= 2 sign changes)
	if signFlips > 2 {
		t.Fatalf("detected angular velocity chattering at corners: %d sign flips", signFlips)
	}
}

func TestFinalStationSmoothAlignmentNoSnap(t *testing.T) {
	eng := newTestEngine(t)
	// LM23 -> LM11 heads South (-pi/2), while LM11 has ignoreDir=false, dir=0 (East)
	if err := eng.TeleportPose("LM23", 0, 0, 0); err != nil {
		t.Fatalf("teleport LM23: %v", err)
	}
	if err := eng.StartPureFixedPath("LM23", "LM11"); err != nil {
		t.Fatalf("StartPureFixedPath LM23->LM11: %v", err)
	}

	prevAngle := eng.Snapshot().Angle
	maxStep := eng.cfg.MaxAngularSpeed*0.02 + 0.015 // max realistic angle change per 20ms tick
	for i := 0; i < 4000; i++ {
		eng.Step(0.02)
		s := eng.Snapshot()
		delta := math.Abs(normalizeAngle(s.Angle - prevAngle))
		if delta > maxStep {
			t.Fatalf("tick %d: sudden angle snap detected: delta=%.4f rad > maxStep=%.4f rad", i, delta, maxStep)
		}
		prevAngle = s.Angle
		if s.TaskStatus == TaskStatusCompleted {
			break
		}
	}

	done := eng.Snapshot()
	if done.TaskStatus != TaskStatusCompleted || done.CurrentStation != "LM11" {
		t.Fatalf("expected completed at LM11, got status=%d station=%q", done.TaskStatus, done.CurrentStation)
	}
	if math.Abs(normalizeAngle(done.Angle-0.0)) > 0.03 {
		t.Fatalf("expected smooth final alignment to 0 rad at LM11, got %.4f rad", done.Angle)
	}
}

func TestStopRobotSyncsTaskLegsAndTaskDesyncFault(t *testing.T) {
	eng := newTestEngine(t)

	// 1. Default consistent mode: StopRobot cancels both taskStatus and taskLegs (while running & while paused).
	if err := eng.StartPureFixedPath("SELF_POSITION", "LM17"); err != nil {
		t.Fatalf("StartPureFixedPath: %v", err)
	}
	eng.StopRobot()
	snap := eng.Snapshot()
	if snap.TaskStatus != TaskStatusCanceled || len(snap.TaskLegs) == 0 || snap.TaskLegs[0].Status != TaskStatusCanceled {
		t.Fatalf("consistent StopRobot from running -> taskStatus=%d legs=%+v, want all Canceled(6)", snap.TaskStatus, snap.TaskLegs)
	}

	if err := eng.StartPureFixedPath("SELF_POSITION", "LM17"); err != nil {
		t.Fatalf("second StartPureFixedPath: %v", err)
	}
	if err := eng.PauseNavigation(); err != nil {
		t.Fatalf("PauseNavigation: %v", err)
	}
	eng.StopRobot()
	snap = eng.Snapshot()
	if snap.TaskStatus != TaskStatusCanceled || snap.TaskLegs[0].Status != TaskStatusCanceled {
		t.Fatalf("consistent StopRobot from paused -> taskStatus=%d legs=%+v, want all Canceled(6)", snap.TaskStatus, snap.TaskLegs)
	}

	// 2. Desync fault mode 1 (desyncStopLegs=true, stickyActiveLegs=false):
	//    StopRobot leaves taskLegs in Running(2) while taskStatus=Canceled(6); CancelNavigation(3003) cleans it.
	eng.SetTaskDesyncFault(true, false)
	if err := eng.StartPureFixedPath("SELF_POSITION", "LM17"); err != nil {
		t.Fatalf("StartPureFixedPath fault mode 1: %v", err)
	}
	eng.StopRobot()
	snap = eng.Snapshot()
	if snap.TaskStatus != TaskStatusCanceled || snap.TaskLegs[0].Status != TaskStatusRunning {
		t.Fatalf("fault mode 1 StopRobot -> taskStatus=%d legs=%+v, want 6 and leg=2", snap.TaskStatus, snap.TaskLegs)
	}
	if err := eng.CancelNavigation(); err != nil {
		t.Fatalf("CancelNavigation: %v", err)
	}
	snap = eng.Snapshot()
	if snap.TaskLegs[0].Status != TaskStatusCanceled {
		t.Fatalf("fault mode 1 CancelNavigation -> legs=%+v, want leg=6", snap.TaskLegs)
	}

	// 3. Desync fault mode 2 (desyncStopLegs=true, stickyActiveLegs=true):
	//    Even CancelNavigation(3003) leaves taskLegs stuck in Running(2).
	eng.SetTaskDesyncFault(true, true)
	if err := eng.StartPureFixedPath("SELF_POSITION", "LM17"); err != nil {
		t.Fatalf("StartPureFixedPath fault mode 2: %v", err)
	}
	eng.StopRobot()
	_ = eng.CancelNavigation()
	snap = eng.Snapshot()
	if snap.TaskStatus != TaskStatusCanceled || snap.TaskLegs[0].Status != TaskStatusRunning {
		t.Fatalf("fault mode 2 CancelNavigation -> taskStatus=%d legs=%+v, want 6 and sticky leg=2", snap.TaskStatus, snap.TaskLegs)
	}
}

func TestHardwareEStopHarshDefaultAndCancelPolicySwitch(t *testing.T) {
	eng := newTestEngine(t)
	tr := true
	fa := false

	// 1. Default harsh mode (cancelOnHardwareEStop=false): hardware E-Stop inhibits velocity
	//    without canceling active task; releasing hardware E-Stop leaves TaskStatusRunning!
	if err := eng.StartPureFixedPath("SELF_POSITION", "LM17"); err != nil {
		t.Fatalf("StartPureFixedPath harsh: %v", err)
	}
	eng.SetHardwareEmergency(nil, &tr, nil)
	eng.Step(0.02)
	if s := eng.Snapshot(); !s.IsStop || s.TaskStatus != TaskStatusRunning {
		t.Fatalf("harsh mode during hw E-Stop -> isStop=%v taskStatus=%d, want true and Running(2)", s.IsStop, s.TaskStatus)
	}
	eng.SetHardwareEmergency(nil, &fa, nil)
	if s := eng.Snapshot(); s.TaskStatus != TaskStatusRunning {
		t.Fatalf("harsh mode after hw E-Stop release -> taskStatus=%d, want Running(2)", s.TaskStatus)
	}

	// 2. Optional auto-cancel switch (cancelOnHardwareEStop=true): hardware E-Stop cancels active task & legs.
	eng.SetHardwareEStopCancelTask(true)
	eng.SetHardwareEmergency(nil, &tr, nil)
	snap := eng.Snapshot()
	if snap.TaskStatus != TaskStatusCanceled || len(snap.TaskLegs) == 0 || snap.TaskLegs[0].Status != TaskStatusCanceled {
		t.Fatalf("auto-cancel mode hw E-Stop -> taskStatus=%d legs=%+v, want Canceled(6)", snap.TaskStatus, snap.TaskLegs)
	}
	eng.SetHardwareEmergency(nil, &fa, nil)
	for i := 0; i < 20; i++ {
		eng.Step(0.02)
	}
	if s := eng.Snapshot(); !s.IsStop || s.TaskStatus != TaskStatusCanceled {
		t.Fatalf("auto-cancel mode after release -> isStop=%v taskStatus=%d, want true and Canceled(6)", s.IsStop, s.TaskStatus)
	}
}
