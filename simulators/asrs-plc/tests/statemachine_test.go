package tests

import (
	"testing"
	"time"

	"plc-simulator/internal/db"
	"plc-simulator/internal/plc"
)

func newTestEngine(t *testing.T) (*plc.Engine, *db.Memory) {
	t.Helper()
	b := loadTestConfig(t)
	mem, err := db.NewMemory(b.Layout, b.Warehouse, b.Simulator.S7.DBSizeBytes)
	if err != nil {
		t.Fatalf("NewMemory: %v", err)
	}
	eng := plc.NewEngine(b.Simulator.PLC, b.Warehouse, mem)
	return eng, mem
}

func advanceEngine(eng *plc.Engine, total, step time.Duration) {
	for elapsed := time.Duration(0); elapsed < total; elapsed += step {
		eng.Step(step)
	}
}

func TestAckAndDoneHoldFor3Seconds(t *testing.T) {
	eng, mem := newTestEngine(t)

	_ = mem.SetInt("storage_in_row", 1)
	_ = mem.SetInt("storage_in_rack", 1)
	_ = mem.SetInt("storage_in_level", 1)
	_ = mem.SetBool("storage_in_request", true)
	eng.Step(50 * time.Millisecond)

	if !mem.GetBool("storage_in_request_ack") || !mem.GetBool("storage_in_active") {
		t.Fatalf("expected StorageIn_Request_Ack=1 and StorageIn_Active=1")
	}
	_ = mem.SetBool("storage_in_request", false)

	// Ack stays high at 2.8s, drops after 3.0s.
	advanceEngine(eng, 2800*time.Millisecond, 50*time.Millisecond)
	if !mem.GetBool("storage_in_request_ack") {
		t.Fatalf("expected StorageIn_Request_Ack to stay 1 before 3s")
	}
	advanceEngine(eng, 250*time.Millisecond, 50*time.Millisecond)
	if mem.GetBool("storage_in_request_ack") {
		t.Fatalf("expected StorageIn_Request_Ack to clear after 3s")
	}

	// Run until StorageIn_Done rises (at 500/400 speeds, [1,1,1] takes ~22s sim time -> ~440 steps).
	doneSeen := false
	for i := 0; i < 800; i++ {
		eng.Step(50 * time.Millisecond)
		if mem.GetBool("storage_in_done") {
			doneSeen = true
			break
		}
	}
	if !doneSeen {
		t.Fatalf("StorageIn_Done did not turn 1")
	}
	if mem.GetBool("storage_in_active") {
		t.Fatalf("StorageIn_Active must be 0 when StorageIn_Done=1")
	}

	// Done stays high for 3s then clears.
	advanceEngine(eng, 2800*time.Millisecond, 50*time.Millisecond)
	if !mem.GetBool("storage_in_done") {
		t.Fatalf("expected StorageIn_Done to stay 1 before 3s")
	}
	advanceEngine(eng, 250*time.Millisecond, 50*time.Millisecond)
	if mem.GetBool("storage_in_done") {
		t.Fatalf("expected StorageIn_Done to clear after 3s")
	}
}

func TestPortSensorEmptyWarningClearsAfter2Seconds(t *testing.T) {
	eng, mem := newTestEngine(t)

	_ = mem.SetBool("infeed_product_present", false)
	_ = mem.SetInt("storage_in_row", 1)
	_ = mem.SetInt("storage_in_rack", 1)
	_ = mem.SetInt("storage_in_level", 1)
	_ = mem.SetBool("storage_in_request", true)
	eng.Step(50 * time.Millisecond)

	if mem.GetBool("storage_in_request_ack") || mem.GetBool("storage_in_active") {
		t.Fatalf("command must be rejected when Infeed_ProductPresent=0")
	}
	if !mem.GetBool("warning") || mem.GetWord("warning_w3") != (1<<6) {
		t.Fatalf("expected Warning=1 and Warn_39 (warning_w3 bit 6) when Infeed_ProductPresent=0, got warning=%v w3=%d", mem.GetBool("warning"), mem.GetWord("warning_w3"))
	}

	advanceEngine(eng, 1800*time.Millisecond, 50*time.Millisecond)
	if !mem.GetBool("warning") {
		t.Fatalf("warning should stay active before 2s")
	}
	advanceEngine(eng, 250*time.Millisecond, 50*time.Millisecond)
	if mem.GetBool("warning") || mem.GetWord("warning_w3") != 0 {
		t.Fatalf("warning should auto-clear after 2s")
	}
}

func TestWarningPauseResumesAndErrorDropsEverything(t *testing.T) {
	eng, mem := newTestEngine(t)

	_ = mem.SetInt("storage_in_row", 4)
	_ = mem.SetInt("storage_in_rack", 2)
	_ = mem.SetInt("storage_in_level", 3)
	_ = mem.SetBool("storage_in_request", true)

	// Wait until crane picked up load at Infeed, exited aisle, lifted to Z=0, and moved past Y=1000.
	for i := 0; i < 1200; i++ {
		eng.Step(50 * time.Millisecond)
		if mem.GetBool("crane_product_present") && mem.GetDInt("position_gantry") > 1000 {
			break
		}
	}
	_ = mem.SetBool("storage_in_request", false)
	pausedY := mem.GetDInt("position_gantry")
	if pausedY <= 1000 {
		t.Fatalf("crane did not reach Y>1000, got %d", pausedY)
	}

	// Inject Warning -> position must freeze while StorageIn_Active stays 1.
	_ = eng.SetWarningBit("warning_w2", 0, true)
	advanceEngine(eng, 1000*time.Millisecond, 50*time.Millisecond)
	if !mem.GetBool("warning") || !mem.GetBool("storage_in_active") {
		t.Fatalf("expected Warning=1 and StorageIn_Active=1 while paused")
	}
	if gotY := mem.GetDInt("position_gantry"); gotY != pausedY {
		t.Fatalf("position moved during Warning pause: got %d, want %d", gotY, pausedY)
	}

	// Clear Warning -> crane resumes moving toward target.
	_ = eng.SetWarningBit("warning_w2", 0, false)
	advanceEngine(eng, 500*time.Millisecond, 50*time.Millisecond)
	if gotY := mem.GetDInt("position_gantry"); gotY <= pausedY {
		t.Fatalf("expected crane to resume after Warning cleared: got %d <= %d", gotY, pausedY)
	}

	// Inject Error -> Auto, Manual, Ready, and Active must all drop to 0.
	_ = eng.SetErrorBit("error_w1", 0, true)
	eng.Step(50 * time.Millisecond)
	if mem.GetBool("gantry_ready") || mem.GetBool("auto_running") || mem.GetBool("auto_mode") ||
		mem.GetBool("manual_mode") || mem.GetBool("storage_in_active") {
		t.Fatalf("expected all active/mode/ready flags to drop on Error")
	}
	if eng.Status().Phase != plc.PhaseFaulted {
		t.Fatalf("expected FAULTED phase, got %s", eng.Status().Phase)
	}

	// Manual ResetError restores Gantry Ready=1 but requires explicit Auto switch before running.
	eng.ResetError()
	eng.Step(50 * time.Millisecond)
	if !mem.GetBool("gantry_ready") || mem.GetBool("auto_running") {
		t.Fatalf("after ResetError expected Gantry Ready=1 and Auto Running=0 until Auto enabled")
	}
	if err := eng.SetMode("auto"); err != nil {
		t.Fatalf("SetMode(auto): %v", err)
	}
	eng.Step(50 * time.Millisecond)
	if !mem.GetBool("auto_running") {
		t.Fatalf("expected Auto Running=1 after SetMode(auto)")
	}
}

func TestClockTimeout1500ms(t *testing.T) {
	eng, mem := newTestEngine(t)
	eng.SetClockWatchdogMode("strict")

	advanceEngine(eng, 1450*time.Millisecond, 50*time.Millisecond)
	if eng.Status().CommLost {
		t.Fatalf("should not report CommLost before 1500ms")
	}
	advanceEngine(eng, 150*time.Millisecond, 50*time.Millisecond)
	if !eng.Status().CommLost || !mem.GetBool("warning") {
		t.Fatalf("expected CommLost=true and Warning=1 after >1500ms without echo")
	}

	_ = mem.SetBool("clock_send_plc", !mem.GetBool("clock_send_plc"))
	eng.Step(50 * time.Millisecond)
	if eng.Status().CommLost || mem.GetBool("warning") {
		t.Fatalf("expected CommLost and Warning to clear once Clock Send PLC toggles")
	}
}

func TestOverheadSequentialClearanceMotion(t *testing.T) {
	eng, mem := newTestEngine(t)

	if got := eng.Status().ClearanceZ; got != 0 {
		t.Fatalf("expected top-zero ClearanceZ = 0, got %d", got)
	}
	if y, z := mem.GetDInt("position_gantry"), mem.GetDInt("position_lifter"); y != 0 || z != 0 {
		t.Fatalf("expected startup Home (0, 0), got (%d, %d)", y, z)
	}

	_ = mem.SetInt("storage_in_row", 2)
	_ = mem.SetInt("storage_in_rack", 1)
	_ = mem.SetInt("storage_in_level", 3) // Aisle 1=2000, Slot=2500, Z=5000
	_ = mem.SetBool("storage_in_request", true)

	sawInfeedExit := false
	sawClearanceUp := false
	sawYTravelAtTopZero := false
	sawDescendInAisle := false
	sawEnterSlot := false
	done := false
	returnedHome := false

	for i := 0; i < 2500; i++ {
		eng.Step(50 * time.Millisecond)
		if mem.GetBool("storage_in_request_ack") {
			_ = mem.SetBool("storage_in_request", false)
		}

		st := eng.Status()
		y := mem.GetDInt("position_gantry")
		z := mem.GetDInt("position_lifter")

		if st.Phase == plc.PhaseInMoveToRack && st.MotionAxis == "Y_EXIT_SLOT" {
			sawInfeedExit = true
			if z != 6000 {
				t.Fatalf("Lifter Z=%d during Y_EXIT_SLOT from Infeed, want 6000mm", z)
			}
		}
		if st.Phase == plc.PhaseInMoveToRack && st.MotionAxis == "Z_CLEARANCE_UP" {
			sawClearanceUp = true
			if y != 500 {
				t.Fatalf("Gantry Y moved (%d) before Lifter reached top clearance Z=0", y)
			}
		}
		if st.Phase == plc.PhaseInMoveToRack && st.MotionAxis == "Y_TRAVEL" {
			sawYTravelAtTopZero = true
			if z != 0 {
				t.Fatalf("Lifter Z=%d during Y_TRAVEL, want 0mm", z)
			}
		}
		if st.Phase == plc.PhaseInMoveToRack && st.MotionAxis == "Z_DESCEND" {
			sawDescendInAisle = true
			if y != 2000 {
				t.Fatalf("Gantry Y=%d during Z_DESCEND into Aisle 1, want 2000mm", y)
			}
		}
		if st.Phase == plc.PhaseInMoveToRack && st.MotionAxis == "Y_ENTER_SLOT" {
			sawEnterSlot = true
			if z != 5000 {
				t.Fatalf("Lifter Z=%d during Y_ENTER_SLOT, want 5000mm", z)
			}
		}

		if mem.GetBool("storage_in_done") && !done {
			done = true
			if st.Phase != plc.PhaseReturnHome {
				t.Fatalf("expected immediate transition to PhaseReturnHome when StorageIn_Done rises, got %s", st.Phase)
			}
		}
		if done && st.Phase == plc.PhaseIdle {
			returnedHome = true
			break
		}
	}

	if !sawInfeedExit || !sawClearanceUp || !sawYTravelAtTopZero || !sawDescendInAisle || !sawEnterSlot || !done || !returnedHome {
		t.Fatalf("missing motion stages: exit=%v up=%v yTravel=%v descend=%v enter=%v done=%v home=%v",
			sawInfeedExit, sawClearanceUp, sawYTravelAtTopZero, sawDescendInAisle, sawEnterSlot, done, returnedHome)
	}
	if y, z := mem.GetDInt("position_gantry"), mem.GetDInt("position_lifter"); y != 0 || z != 0 {
		t.Fatalf("expected final Home coords (0, 0), got (%d, %d)", y, z)
	}
}

func TestAisleSharedBetweenRightRow1AndLeftRow2AndAcceptDuringReturnHome(t *testing.T) {
	eng, mem := newTestEngine(t)

	// Step 1: Outbound from [1, 2, 1] (Row 1 Right, slotY=1500, aisleY=2000, Z=6000) -> Outfeed.
	_ = mem.SetInt("storage_out_row", 1)
	_ = mem.SetInt("storage_out_rack", 2)
	_ = mem.SetInt("storage_out_level", 1)
	_ = mem.SetInt("storage_out_area", 0)
	_ = mem.SetBool("storage_out_request", true)

	sawDescendAisle2000 := false
	sawSlideLeftTo1500 := false
	for i := 0; i < 2500; i++ {
		eng.Step(50 * time.Millisecond)
		if mem.GetBool("storage_out_request_ack") {
			_ = mem.SetBool("storage_out_request", false)
		}
		st := eng.Status()
		y := mem.GetDInt("position_gantry")
		z := mem.GetDInt("position_lifter")
		if st.Phase == plc.PhaseOutMoveToRack && st.MotionAxis == "Z_DESCEND" && y == 2000 {
			sawDescendAisle2000 = true
		}
		if st.Phase == plc.PhaseOutMoveToRack && st.MotionAxis == "Y_ENTER_SLOT" && z == 6000 && y < 2000 && y >= 1500 {
			sawSlideLeftTo1500 = true
		}
		if mem.GetBool("storage_out_done") {
			break
		}
	}
	if !sawDescendAisle2000 || !sawSlideLeftTo1500 {
		t.Fatalf("Row 1 Right did not use Aisle 2000 -> slide left 1500: descend=%v slide=%v", sawDescendAisle2000, sawSlideLeftTo1500)
	}

	// While crane is returning Home (PhaseReturnHome), wait for Done pulse to clear then issue new Inbound [2, 1, 1] (Row 2 Left, aisleY=2000, slotY=2500).
	advanceEngine(eng, 3200*time.Millisecond, 50*time.Millisecond)
	if eng.Status().Phase != plc.PhaseReturnHome && eng.Status().Phase != plc.PhaseIdle {
		t.Fatalf("unexpected phase before second command: %s", eng.Status().Phase)
	}
	_ = mem.SetInt("storage_in_row", 2)
	_ = mem.SetInt("storage_in_rack", 1)
	_ = mem.SetInt("storage_in_level", 1)
	_ = mem.SetBool("storage_in_request", true)
	eng.Step(50 * time.Millisecond)
	if !mem.GetBool("storage_in_request_ack") {
		t.Fatalf("expected new command to be accepted safely during ReturnHome")
	}
	_ = mem.SetBool("storage_in_request", false)

	sawDescendAisle2000ForRow2Left := false
	sawSlideRightTo2500 := false
	doneSecond := false
	for i := 0; i < 2500; i++ {
		eng.Step(50 * time.Millisecond)
		st := eng.Status()
		y := mem.GetDInt("position_gantry")
		z := mem.GetDInt("position_lifter")
		if st.Phase == plc.PhaseInMoveToRack && st.MotionAxis == "Z_DESCEND" && y == 2000 {
			sawDescendAisle2000ForRow2Left = true
		}
		if st.Phase == plc.PhaseInMoveToRack && st.MotionAxis == "Y_ENTER_SLOT" && z == 6000 && y > 2000 && y <= 2500 {
			sawSlideRightTo2500 = true
		}
		if mem.GetBool("storage_in_done") {
			doneSecond = true
			break
		}
	}
	if !sawDescendAisle2000ForRow2Left || !sawSlideRightTo2500 || !doneSecond {
		t.Fatalf("Row 2 Left did not use Aisle 2000 -> slide right 2500: descend=%v slide=%v done=%v",
			sawDescendAisle2000ForRow2Left, sawSlideRightTo2500, doneSecond)
	}
}

func TestReturnHomeFromInfeedExitsSlotBeforeLiftingZ(t *testing.T) {
	eng, mem := newTestEngine(t)
	_ = mem.SetBool("infeed_product_present", false)
	_ = mem.SetInt("storage_out_row", 1)
	_ = mem.SetInt("storage_out_rack", 1)
	_ = mem.SetInt("storage_out_level", 1)
	_ = mem.SetInt("storage_out_area", 1) // Outbound to Infeed (0, 6000)
	_ = mem.SetBool("storage_out_request", true)

	done := false
	sawExitInfeedTo500 := false
	sawLiftAt500 := false
	returned := false
	for i := 0; i < 2500; i++ {
		eng.Step(50 * time.Millisecond)
		if mem.GetBool("storage_out_request_ack") {
			_ = mem.SetBool("storage_out_request", false)
		}
		st := eng.Status()
		y := mem.GetDInt("position_gantry")
		z := mem.GetDInt("position_lifter")
		if mem.GetBool("storage_out_done") {
			done = true
		}
		if done && st.Phase == plc.PhaseReturnHome {
			if st.MotionAxis == "Y_EXIT_SLOT" && z == 6000 {
				sawExitInfeedTo500 = true
			}
			if st.MotionAxis == "Z_CLEARANCE_UP" {
				if y != 500 {
					t.Fatalf("lifted Z at Y=%d instead of exiting Infeed to aisle 500 first", y)
				}
				sawLiftAt500 = true
			}
		}
		if done && st.Phase == plc.PhaseIdle {
			returned = true
			break
		}
	}
	if !done || !sawExitInfeedTo500 || !sawLiftAt500 || !returned {
		t.Fatalf("Infeed->Home sequence incomplete: done=%v exit=%v lift500=%v returned=%v",
			done, sawExitInfeedTo500, sawLiftAt500, returned)
	}
	if y, z := mem.GetDInt("position_gantry"), mem.GetDInt("position_lifter"); y != 0 || z != 0 {
		t.Fatalf("expected final Home (0, 0), got (%d, %d)", y, z)
	}
}
