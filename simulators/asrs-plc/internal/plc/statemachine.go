package plc

import (
	"fmt"
	"math"
	"strings"
	"sync"
	"time"

	"plc-simulator/internal/config"
	"plc-simulator/internal/db"
)

// Phase represents the internal operating phase of the AS/RS Crane state machine.
type Phase string

const (
	PhaseIdle                  Phase = "IDLE"
	PhaseInMoveToInfeed        Phase = "IN_MOVE_TO_INFEED"
	PhaseInLoading             Phase = "IN_LOADING"
	PhaseInMoveToRack          Phase = "IN_MOVE_TO_RACK"
	PhaseInUnloading           Phase = "IN_UNLOADING"
	PhaseOutMoveToRack         Phase = "OUT_MOVE_TO_RACK"
	PhaseOutLoading            Phase = "OUT_LOADING"
	PhaseOutMoveToPort         Phase = "OUT_MOVE_TO_PORT"
	PhaseOutUnloading          Phase = "OUT_UNLOADING"
	PhaseCancelReturnHome      Phase = "CANCEL_RETURN_HOME"
	PhaseReturnHome            Phase = "RETURN_HOME"
	PhaseReturnInfeedMove      Phase = "RETURN_INFEED_MOVE"
	PhaseReturnInfeedUnloading Phase = "RETURN_INFEED_UNLOADING"
	PhaseReturnStorageMove     Phase = "RETURN_STORAGE_MOVE"
	PhaseReturnStorageUnload   Phase = "RETURN_STORAGE_UNLOADING"
	PhaseFaulted               Phase = "FAULTED"
)

// Event records a significant PLC state transition, command, fault, or warning.
type Event struct {
	ID        int64  `json:"id"`
	Timestamp string `json:"timestamp"`
	SimTimeMS int64  `json:"sim_time_ms"`
	Level     string `json:"level"` // info | warn | error
	Category  string `json:"category"`
	Message   string `json:"message"`
}

// EngineStatus summarizes live PLC operational state outside raw DB1 bytes.
type EngineStatus struct {
	Phase             Phase   `json:"phase"`
	MotionAxis        string  `json:"motion_axis"`
	ClearanceZ        int32   `json:"clearance_z"`
	SimTimeMS         int64   `json:"sim_time_ms"`
	TimeScale         float64 `json:"time_scale"`
	CommLost          bool    `json:"comm_lost"`
	ClockFrozen       bool    `json:"clock_frozen"`
	ClockWatchdogMode string  `json:"clock_watchdog_mode"`
	FaultLatched      bool    `json:"fault_latched"`
	ActiveJob         string  `json:"active_job,omitempty"`
	JobRow            int     `json:"job_row,omitempty"`
	JobRack           int     `json:"job_rack,omitempty"`
	JobLevel          int     `json:"job_level,omitempty"`
	JobOutArea        int     `json:"job_out_area,omitempty"`
}

// Engine executes the PLC scan cycle over db.Memory.
type Engine struct {
	mu    sync.RWMutex
	cfg   config.PLCConfig
	wh    config.WarehouseLayout
	mem   *db.Memory
	clock *ClockWatchdog
	kin   *Kinematics
	inv   *Inventory

	phase         Phase
	motionAxis    string
	clearanceZ    int32
	simTime       time.Duration
	timeScale     float64
	stepTimer     time.Duration
	faultLatched  bool
	manualWarning bool

	jobRow     int
	jobRack    int
	jobLevel   int
	jobOutArea int

	prevInReq     bool
	prevOutReq    bool
	prevCancelReq bool

	pulses        map[string]time.Duration
	warnBitTimers map[warnBitKey]time.Duration

	events      []Event
	nextEventID int64
}

var pulseSignalIDs = []string{
	"storage_in_request_ack",
	"storage_out_request_ack",
	"cancel_request_ack",
	"storage_in_done",
	"storage_out_done",
	"return_infeed_done",
	"return_storage_done",
	"storage_in_crane_loading_done",
	"storage_out_crane_loading_done",
}

// NewEngine creates a ready PLC Engine initialized in Auto mode at Home.
func NewEngine(cfg config.PLCConfig, wh config.WarehouseLayout, mem *db.Memory) *Engine {
	homeY, homeZ := wh.EffectiveHome()
	e := &Engine{
		cfg:           cfg,
		wh:            wh,
		mem:           mem,
		clock:         NewClockWatchdog(cfg.ClockHalfPeriodMS, cfg.ClockTimeoutMS, cfg.ClockWatchdogMode),
		kin:           NewKinematics(cfg.GantrySpeedMMPerSec, cfg.LifterSpeedMMPerSec, homeY, homeZ),
		inv:           NewInventory(wh),
		phase:         PhaseIdle,
		motionAxis:    "IDLE",
		clearanceZ:    wh.EffectiveClearanceZ(),
		timeScale:     cfg.TimeScale,
		pulses:        make(map[string]time.Duration),
		warnBitTimers: make(map[warnBitKey]time.Duration),
		events:        make([]Event, 0, 128),
	}
	e.initDefaultOutputs()
	e.logEvent("info", "system", fmt.Sprintf("PLC Simulator khởi động ở chế độ Auto Ready tại vị trí Home (%d, %d)", homeY, homeZ))
	return e
}

func (e *Engine) initDefaultOutputs() {
	_ = e.mem.SetBool("auto_mode", true)
	_ = e.mem.SetBool("manual_mode", false)
	_ = e.mem.SetBool("auto_running", true)
	_ = e.mem.SetBool("gantry_ready", true)
	_ = e.mem.SetBool("warning", false)
	e.clearAllMotionFlags()
	e.syncKinematicsToDB()
	e.initPowerOutputs()
}

func (e *Engine) initPowerOutputs() {
	_ = e.mem.SetReal("voltage_l1_n", 220.0)
	_ = e.mem.SetReal("voltage_l2_n", 220.4)
	_ = e.mem.SetReal("voltage_l3_n", 219.7)
	_ = e.mem.SetReal("voltage_l1_l2", 381.2)
	_ = e.mem.SetReal("voltage_l2_l3", 381.6)
	_ = e.mem.SetReal("voltage_l3_l1", 380.8)
	_ = e.mem.SetReal("current_l1", 1.20)
	_ = e.mem.SetReal("current_l2", 1.15)
	_ = e.mem.SetReal("current_l3", 1.22)
	_ = e.mem.SetReal("active_power", 0.45)
	_ = e.mem.SetReal("energy_consumption", 0.0)
}

func (e *Engine) updatePowerTelemetry(dt time.Duration, warnActive bool) {
	t := e.simTime.Seconds()
	_ = e.mem.SetReal("voltage_l1_n", float32(220.0+0.6*math.Sin(t*0.7)))
	_ = e.mem.SetReal("voltage_l2_n", float32(220.3+0.6*math.Sin(t*0.7+2.1)))
	_ = e.mem.SetReal("voltage_l3_n", float32(219.8+0.6*math.Sin(t*0.7+4.2)))
	_ = e.mem.SetReal("voltage_l1_l2", float32(381.1+1.0*math.Sin(t*0.5)))
	_ = e.mem.SetReal("voltage_l2_l3", float32(381.5+1.0*math.Sin(t*0.5+2.1)))
	_ = e.mem.SetReal("voltage_l3_l1", float32(380.7+1.0*math.Sin(t*0.5+4.2)))

	var baseCurrent float64
	var basePower float64
	switch {
	case e.faultLatched:
		baseCurrent = 0.10
		basePower = 0.04
	case e.phase != PhaseIdle && !warnActive && e.mem.GetBool("auto_running"):
		baseCurrent = 6.8 + 0.5*math.Sin(t*1.3)
		basePower = 3.85 + 0.35*math.Cos(t*1.1)
	default:
		baseCurrent = 1.20 + 0.05*math.Sin(t*0.4)
		basePower = 0.45 + 0.02*math.Sin(t*0.4)
	}

	_ = e.mem.SetReal("current_l1", float32(baseCurrent))
	_ = e.mem.SetReal("current_l2", float32(baseCurrent*0.97))
	_ = e.mem.SetReal("current_l3", float32(baseCurrent*1.03))
	_ = e.mem.SetReal("active_power", float32(basePower))

	energy := e.mem.GetReal("energy_consumption") + float32(basePower*dt.Hours())
	_ = e.mem.SetReal("energy_consumption", energy)
}

// Step advances the PLC simulation by elapsed dt (before applying timeScale inside live loop,
// pass already-scaled dt to Step directly for deterministic testing).
func (e *Engine) Step(dt time.Duration) {
	e.mu.Lock()
	defer e.mu.Unlock()

	if dt <= 0 {
		return
	}
	e.simTime += dt

	// 1. Clock 1Hz generation & echo watchdog (> 1.5s timeout).
	echoVal := e.mem.GetBool("clock_send_plc")
	clkVal, commLost, newlyLost, newlyRestored := e.clock.Step(dt, echoVal)
	_ = e.mem.SetBool("clock_1hz", clkVal)
	if newlyLost {
		e.logEvent("warn", "clock", "Mất xung phản hồi Clock Send PLC quá giới hạn timeout (>1.5s)")
		if e.clock.StrictMode() {
			_ = e.mem.SetWordBit("warning_w1", 3, true)
		}
	}
	if newlyRestored {
		e.logEvent("info", "clock", "Đã khôi phục xung phản hồi Clock Send PLC")
		_ = e.mem.SetWordBit("warning_w1", 3, false)
	}
	_ = commLost

	// 2. Count down active pulse signals (3s Ack/Done) and temporary port warnings (2s).
	e.updatePulses(dt)
	e.updatePortWarningTimers(dt)

	// 3. Evaluate Error_W1..W4. Any error bit drops Auto/Manual/Ready/Active immediately.
	if e.hasAnyErrorWord() {
		if !e.faultLatched {
			e.faultLatched = true
			e.handleFaultShutdown("Phát sinh mã lỗi Error_W1..W4: tắt Gantry, tắt Auto/Manual, hủy duy trì lệnh")
		}
	}
	if e.faultLatched {
		_ = e.mem.SetBool("gantry_ready", false)
		_ = e.mem.SetBool("auto_running", false)
		_ = e.mem.SetBool("auto_mode", false)
		_ = e.mem.SetBool("manual_mode", false)
		e.phase = PhaseFaulted
	} else {
		_ = e.mem.SetBool("gantry_ready", true)
		autoMode := e.mem.GetBool("auto_mode")
		manualMode := e.mem.GetBool("manual_mode")
		_ = e.mem.SetBool("auto_running", autoMode && !manualMode)
	}

	// 4. Update aggregate Warning flag.
	warnActive := e.hasAnyWarningWord() || e.manualWarning
	_ = e.mem.SetBool("warning", warnActive)

	// 5. Read Group I request rising edges.
	curIn := e.mem.GetBool("storage_in_request")
	curOut := e.mem.GetBool("storage_out_request")
	curCancel := e.mem.GetBool("cancel_request")

	inRising := curIn && !e.prevInReq
	outRising := curOut && !e.prevOutReq
	cancelRising := curCancel && !e.prevCancelReq

	e.prevInReq = curIn
	e.prevOutReq = curOut
	e.prevCancelReq = curCancel

	if !e.faultLatched {
		if cancelRising {
			e.handleCancelRequest()
		}
		if inRising {
			e.handleStorageInRequest()
		}
		if outRising {
			e.handleStorageOutRequest()
		}
	}

	// 6. Execute crane kinematics & loading/unloading if Auto Running & Ready & not Paused by Warning.
	if !e.faultLatched && e.mem.GetBool("auto_mode") && e.mem.GetBool("auto_running") && e.mem.GetBool("gantry_ready") && !warnActive {
		e.advancePhase(dt)
	} else if warnActive || e.faultLatched {
		e.motionAxis = "PAUSED"
	}

	e.syncKinematicsToDB()
	e.updatePowerTelemetry(dt, warnActive)
}

func (e *Engine) updatePulses(dt time.Duration) {
	for _, sigID := range pulseSignalIDs {
		rem, ok := e.pulses[sigID]
		if !ok {
			continue
		}
		rem -= dt
		if rem <= 0 {
			delete(e.pulses, sigID)
			_ = e.mem.SetBool(sigID, false)
		} else {
			e.pulses[sigID] = rem
		}
	}
}

func (e *Engine) triggerPulse(sigID string, durationMS int) {
	dur := time.Duration(durationMS) * time.Millisecond
	if dur <= 0 {
		dur = 3 * time.Second
	}
	e.pulses[sigID] = dur
	_ = e.mem.SetBool(sigID, true)
}

type warnBitKey struct {
	word string
	bit  int
}

func (e *Engine) updatePortWarningTimers(dt time.Duration) {
	for key, rem := range e.warnBitTimers {
		rem -= dt
		if rem <= 0 {
			delete(e.warnBitTimers, key)
			_ = e.mem.SetWordBit(key.word, key.bit, false)
		} else {
			e.warnBitTimers[key] = rem
		}
	}
}

func (e *Engine) triggerTempWarning(word string, bit int, reason string) {
	word = strings.ToLower(strings.TrimSpace(word))
	if word == "" {
		word = "warning_w1"
	}
	dur := time.Duration(e.cfg.PortWarningPulseMS) * time.Millisecond
	if dur <= 0 {
		dur = 2 * time.Second
	}
	e.warnBitTimers[warnBitKey{word: word, bit: bit}] = dur
	_ = e.mem.SetWordBit(word, bit, true)
	_ = e.mem.SetBool("warning", true)
	e.logEvent("warn", "port_check", reason)
}

func (e *Engine) hasAnyErrorWord() bool {
	return e.mem.GetWord("error_w1") != 0 ||
		e.mem.GetWord("error_w2") != 0 ||
		e.mem.GetWord("error_w3") != 0 ||
		e.mem.GetWord("error_w4") != 0
}

func (e *Engine) hasAnyWarningWord() bool {
	return e.mem.GetWord("warning_w1") != 0 ||
		e.mem.GetWord("warning_w2") != 0 ||
		e.mem.GetWord("warning_w3") != 0
}

func (e *Engine) clearAllMotionFlags() {
	flags := []string{
		"storage_in_active", "storage_out_active",
		"return_infeed_active", "return_storage_active",
		"storage_in_crane_loading", "storage_out_crane_loading",
		"storage_in_crane_unloading", "storage_out_crane_unloading",
		"return_infeed_crane_unloading", "return_storage_crane_unloading",
	}
	for _, f := range flags {
		_ = e.mem.SetBool(f, false)
	}
}

func (e *Engine) handleFaultShutdown(msg string) {
	e.clearAllMotionFlags()
	for _, sigID := range pulseSignalIDs {
		delete(e.pulses, sigID)
		_ = e.mem.SetBool(sigID, false)
	}
	e.stepTimer = 0
	e.phase = PhaseFaulted
	e.motionAxis = "FAULTED"
	_ = e.mem.SetBool("gantry_ready", false)
	_ = e.mem.SetBool("auto_running", false)
	_ = e.mem.SetBool("auto_mode", false)
	_ = e.mem.SetBool("manual_mode", false)
	e.logEvent("error", "fault", msg)
}

func (e *Engine) canAcceptNewJob() bool {
	if e.faultLatched || !e.mem.GetBool("auto_mode") || !e.mem.GetBool("auto_running") || !e.mem.GetBool("gantry_ready") {
		return false
	}
	if e.clock.StrictMode() && e.clock.CommLost() {
		return false
	}
	if e.phase != PhaseIdle && e.phase != PhaseReturnHome {
		return false
	}
	if e.mem.GetBool("storage_in_active") || e.mem.GetBool("storage_out_active") ||
		e.mem.GetBool("return_infeed_active") || e.mem.GetBool("return_storage_active") {
		return false
	}
	// Note from Q&A: PM does NOT need Warning==0 to send command; if Warning==1, job is accepted and stays paused until Warning clears.
	return true
}

func (e *Engine) handleStorageInRequest() {
	if !e.canAcceptNewJob() {
		e.logEvent("warn", "command", "Từ chối StorageIn_Request (PLC không sẵn sàng hoặc đang bận lệnh khác)")
		return
	}

	row := int(e.mem.GetInt("storage_in_row"))
	rack := int(e.mem.GetInt("storage_in_rack"))
	level := int(e.mem.GetInt("storage_in_level"))

	if row < 1 || row > e.wh.NumberRow || (rack != 1 && rack != 2) || level < 1 || level > e.wh.NumberLevel {
		e.triggerTempWarning("warning_w3", 0, fmt.Sprintf("Từ chối StorageIn_Request: tọa độ không hợp lệ [%d, %d, %d] (tự tắt 2s)", row, rack, level))
		return
	}
	if !e.mem.GetBool("infeed_rack_present") {
		e.triggerTempWarning("warning_w3", 5, "Từ chối StorageIn_Request: cổng nhập không có kệ (cảnh báo tự tắt sau 2s)")
		return
	}
	if !e.mem.GetBool("infeed_product_present") {
		e.triggerTempWarning("warning_w3", 6, "Từ chối StorageIn_Request: cổng nhập không có sản phẩm (cảnh báo tự tắt sau 2s)")
		return
	}
	if e.cfg.StrictInventoryCheck && e.inv.IsOccupied(row, rack, level) {
		e.triggerTempWarning("warning_w3", 2, fmt.Sprintf("Từ chối StorageIn_Request: ô kệ [%d,%d,%d] đã có hàng", row, rack, level))
		return
	}

	e.jobRow = row
	e.jobRack = rack
	e.jobLevel = level
	e.jobOutArea = 0
	e.stepTimer = 0
	e.phase = PhaseInMoveToInfeed

	_ = e.mem.SetBool("storage_in_active", true)
	e.triggerPulse("storage_in_request_ack", e.cfg.AckPulseMS)
	e.logEvent("info", "inbound", fmt.Sprintf("Nhận lệnh Nhập kho -> [%d, %d, %d] (Ack 3s)", row, rack, level))
}

func (e *Engine) handleStorageOutRequest() {
	if !e.canAcceptNewJob() {
		e.logEvent("warn", "command", "Từ chối StorageOut_Request (PLC không sẵn sàng hoặc đang bận lệnh khác)")
		return
	}

	row := int(e.mem.GetInt("storage_out_row"))
	rack := int(e.mem.GetInt("storage_out_rack"))
	level := int(e.mem.GetInt("storage_out_level"))
	area := int(e.mem.GetInt("storage_out_area"))

	if row < 1 || row > e.wh.NumberRow || (rack != 1 && rack != 2) || level < 1 || level > e.wh.NumberLevel || (area != 0 && area != 1) {
		e.triggerTempWarning("warning_w3", 1, fmt.Sprintf("Từ chối StorageOut_Request: tham số không hợp lệ [%d,%d,%d] area=%d", row, rack, level, area))
		return
	}

	// Validate destination port sensors based on StorageOut_Area (0=Outfeed, 1=Infeed).
	if area == 0 {
		if !e.mem.GetBool("outfeed_rack_present") {
			e.triggerTempWarning("warning_w3", 8, "Từ chối StorageOut_Request: cổng xuất không có kệ (cảnh báo tự tắt sau 2s)")
			return
		}
		if e.mem.GetBool("outfeed_product_present") {
			e.triggerTempWarning("warning_w3", 10, "Từ chối StorageOut_Request: cổng xuất đang có hàng trên kệ (cảnh báo tự tắt sau 2s)")
			return
		}
	} else {
		if !e.mem.GetBool("infeed_rack_present") {
			e.triggerTempWarning("warning_w3", 5, "Từ chối StorageOut_Request (Area=1): cổng nhập không có kệ (cảnh báo tự tắt sau 2s)")
			return
		}
		if e.mem.GetBool("infeed_product_present") {
			e.triggerTempWarning("warning_w3", 7, "Từ chối StorageOut_Request (Area=1): cổng nhập đang có hàng trên kệ (cảnh báo tự tắt sau 2s)")
			return
		}
	}

	if e.cfg.StrictInventoryCheck && !e.inv.IsOccupied(row, rack, level) {
		e.triggerTempWarning("warning_w3", 3, fmt.Sprintf("Từ chối StorageOut_Request: ô kệ [%d,%d,%d] đang trống", row, rack, level))
		return
	}

	e.jobRow = row
	e.jobRack = rack
	e.jobLevel = level
	e.jobOutArea = area
	e.stepTimer = 0
	e.phase = PhaseOutMoveToRack

	_ = e.mem.SetBool("storage_out_active", true)
	e.triggerPulse("storage_out_request_ack", e.cfg.AckPulseMS)
	e.logEvent("info", "outbound", fmt.Sprintf("Nhận lệnh Xuất kho [%d, %d, %d] -> Area=%d (Ack 3s)", row, rack, level, area))
}

func (e *Engine) handleCancelRequest() {
	if !e.mem.GetBool("auto_mode") || !e.mem.GetBool("auto_running") || !e.mem.GetBool("gantry_ready") {
		e.logEvent("warn", "cancel", "Từ chối Cancel_Request (PLC không ở trạng thái Auto Ready)")
		return
	}

	switch e.phase {
	case PhaseInMoveToInfeed, PhaseInLoading:
		// Cancelled before load picked up at Infeed -> return Home.
		_ = e.mem.SetBool("storage_in_crane_loading", false)
		_ = e.mem.SetBool("storage_in_active", false)
		e.stepTimer = 0
		e.phase = PhaseCancelReturnHome
		e.triggerPulse("cancel_request_ack", e.cfg.AckPulseMS)
		e.logEvent("info", "cancel", "Hủy lệnh Nhập kho trước khi lấy hàng -> Gantry di chuyển về Home")

	case PhaseInMoveToRack:
		// Cancelled after load picked up on Crane -> return load to Infeed.
		_ = e.mem.SetBool("storage_in_active", false)
		_ = e.mem.SetBool("return_infeed_active", true)
		e.stepTimer = 0
		e.phase = PhaseReturnInfeedMove
		e.triggerPulse("cancel_request_ack", e.cfg.AckPulseMS)
		e.logEvent("info", "cancel", "Hủy lệnh Nhập kho sau khi đã lấy hàng -> chuyển quy trình Return_Infeed")

	case PhaseOutMoveToRack, PhaseOutLoading:
		// Cancelled before load picked up from Storage rack -> return Home.
		_ = e.mem.SetBool("storage_out_crane_loading", false)
		_ = e.mem.SetBool("storage_out_active", false)
		e.stepTimer = 0
		e.phase = PhaseCancelReturnHome
		e.triggerPulse("cancel_request_ack", e.cfg.AckPulseMS)
		e.logEvent("info", "cancel", "Hủy lệnh Xuất kho trước khi lấy hàng -> Gantry di chuyển về Home")

	case PhaseOutMoveToPort:
		// Cancelled after load picked up from rack -> return load to original Storage cell.
		_ = e.mem.SetBool("storage_out_active", false)
		_ = e.mem.SetBool("return_storage_active", true)
		e.stepTimer = 0
		e.phase = PhaseReturnStorageMove
		e.triggerPulse("cancel_request_ack", e.cfg.AckPulseMS)
		e.logEvent("info", "cancel", fmt.Sprintf("Hủy lệnh Xuất kho sau khi đã lấy hàng -> trả về ô cũ [%d,%d,%d]", e.jobRow, e.jobRack, e.jobLevel))

	default:
		// IDLE, Unloading (already placing at destination), or Return_*_Active -> cannot cancel.
		e.logEvent("warn", "cancel", fmt.Sprintf("Không thể hủy lệnh ở trạng thái %s (Cancel_Request_Ack = 0)", e.phase))
	}
}

func (e *Engine) advancePhase(dt time.Duration) {
	tolY := e.mem.GetDInt("tolerance_y")
	tolZ := e.mem.GetDInt("tolerance_z")
	infeedY := e.mem.GetDInt("positon_rack_infeed")
	outfeedY := e.mem.GetDInt("positon_rack_outfeed")
	loadDur := time.Duration(e.cfg.CraneLoadTimeMS) * time.Millisecond
	unloadDur := time.Duration(e.cfg.CraneUnloadTimeMS) * time.Millisecond

	switch e.phase {
	case PhaseIdle, PhaseFaulted:
		e.motionAxis = "IDLE"
		return

	case PhaseInMoveToInfeed:
		aisleY := e.wh.InfeedAisleY()
		arrived, axis := e.kin.MoveToSlot(aisleY, infeedY, e.wh.InfeedLevelZ, e.clearanceZ, tolY, tolZ, dt, e.wh.SlotExitAisleY)
		e.motionAxis = axis
		if arrived {
			e.phase = PhaseInLoading
			e.stepTimer = 0
			_ = e.mem.SetBool("storage_in_crane_loading", true)
			e.logEvent("info", "inbound", "Đã tới cổng nhập -> bắt đầu lấy hàng (StorageIn_CraneLoading=1)")
		}

	case PhaseInLoading:
		e.motionAxis = "IDLE"
		e.stepTimer += dt
		if e.stepTimer >= loadDur {
			_ = e.mem.SetBool("storage_in_crane_loading", false)
			_ = e.mem.SetBool("infeed_product_present", false)
			_ = e.mem.SetBool("crane_product_present", true)
			e.triggerPulse("storage_in_crane_loading_done", e.cfg.LoadingDonePulseMS)
			e.phase = PhaseInMoveToRack
			e.stepTimer = 0
			e.logEvent("info", "inbound", fmt.Sprintf("Hoàn tất lấy hàng cổng nhập -> rút ra lối đi, vượt ngưỡng Z=%d mm tới dãy [%d,%d,%d]", e.clearanceZ, e.jobRow, e.jobRack, e.jobLevel))
		}

	case PhaseInMoveToRack:
		ay, ty, tz, ok := e.targetRackMoveCoords()
		if !ok {
			e.logEvent("error", "inbound", "Lỗi tra cứu tọa độ ô kệ nhập")
			e.phase = PhaseIdle
			return
		}
		arrived, axis := e.kin.MoveToSlot(ay, ty, tz, e.clearanceZ, tolY, tolZ, dt, e.wh.SlotExitAisleY)
		e.motionAxis = axis
		if arrived {
			e.phase = PhaseInUnloading
			e.stepTimer = 0
			_ = e.mem.SetBool("storage_in_crane_unloading", true)
			e.logEvent("info", "inbound", fmt.Sprintf("Đã tới kệ [%d,%d,%d] -> bắt đầu đặt hàng", e.jobRow, e.jobRack, e.jobLevel))
		}

	case PhaseInUnloading:
		e.motionAxis = "IDLE"
		e.stepTimer += dt
		if e.stepTimer >= unloadDur {
			_ = e.mem.SetBool("storage_in_crane_unloading", false)
			_ = e.mem.SetBool("crane_product_present", false)
			_ = e.inv.SetOccupied(e.jobRow, e.jobRack, e.jobLevel, true)
			_ = e.mem.SetBool("storage_in_active", false)
			e.triggerPulse("storage_in_done", e.cfg.DonePulseMS)
			e.phase = PhaseReturnHome
			e.stepTimer = 0
			e.logEvent("info", "inbound", fmt.Sprintf("Hoàn thành nhập kho [%d,%d,%d] (StorageIn_Done 3s) -> rút Crane về Home", e.jobRow, e.jobRack, e.jobLevel))
		}

	case PhaseOutMoveToRack:
		ay, ty, tz, ok := e.targetRackMoveCoords()
		if !ok {
			e.phase = PhaseIdle
			return
		}
		arrived, axis := e.kin.MoveToSlot(ay, ty, tz, e.clearanceZ, tolY, tolZ, dt, e.wh.SlotExitAisleY)
		e.motionAxis = axis
		if arrived {
			e.phase = PhaseOutLoading
			e.stepTimer = 0
			_ = e.mem.SetBool("storage_out_crane_loading", true)
			e.logEvent("info", "outbound", fmt.Sprintf("Đã tới kệ [%d,%d,%d] -> bắt đầu lấy hàng xuất", e.jobRow, e.jobRack, e.jobLevel))
		}

	case PhaseOutLoading:
		e.motionAxis = "IDLE"
		e.stepTimer += dt
		if e.stepTimer >= loadDur {
			_ = e.mem.SetBool("storage_out_crane_loading", false)
			_ = e.inv.SetOccupied(e.jobRow, e.jobRack, e.jobLevel, false)
			_ = e.mem.SetBool("crane_product_present", true)
			e.triggerPulse("storage_out_crane_loading_done", e.cfg.LoadingDonePulseMS)
			e.phase = PhaseOutMoveToPort
			e.stepTimer = 0
			e.logEvent("info", "outbound", fmt.Sprintf("Đã lấy hàng từ kệ -> rút ra lối đi, vượt ngưỡng Z=%d mm tới cổng đích (Area=%d)", e.clearanceZ, e.jobOutArea))
		}

	case PhaseOutMoveToPort:
		destAisleY, destSlotY, destZ := e.wh.OutfeedAisleY(), outfeedY, e.wh.OutfeedLevelZ
		if e.jobOutArea == 1 {
			destAisleY, destSlotY, destZ = e.wh.InfeedAisleY(), infeedY, e.wh.InfeedLevelZ
		}
		arrived, axis := e.kin.MoveToSlot(destAisleY, destSlotY, destZ, e.clearanceZ, tolY, tolZ, dt, e.wh.SlotExitAisleY)
		e.motionAxis = axis
		if arrived {
			e.phase = PhaseOutUnloading
			e.stepTimer = 0
			_ = e.mem.SetBool("storage_out_crane_unloading", true)
			e.logEvent("info", "outbound", fmt.Sprintf("Đã tới cổng đích (Area=%d) -> đặt hàng xuống", e.jobOutArea))
		}

	case PhaseOutUnloading:
		e.motionAxis = "IDLE"
		e.stepTimer += dt
		if e.stepTimer >= unloadDur {
			_ = e.mem.SetBool("storage_out_crane_unloading", false)
			_ = e.mem.SetBool("crane_product_present", false)
			if e.jobOutArea == 1 {
				_ = e.mem.SetBool("infeed_product_present", true)
			} else {
				_ = e.mem.SetBool("outfeed_product_present", true)
			}
			_ = e.mem.SetBool("storage_out_active", false)
			e.triggerPulse("storage_out_done", e.cfg.DonePulseMS)
			e.phase = PhaseReturnHome
			e.stepTimer = 0
			e.logEvent("info", "outbound", fmt.Sprintf("Hoàn thành xuất kho ra Area=%d (StorageOut_Done 3s) -> rút Crane về Home", e.jobOutArea))
		}

	case PhaseCancelReturnHome:
		homeY, homeZ := e.wh.EffectiveHome()
		arrived, axis := e.kin.MoveToHome(homeY, homeZ, e.clearanceZ, tolY, tolZ, dt, e.wh.SlotExitAisleY)
		e.motionAxis = axis
		if arrived {
			e.phase = PhaseIdle
			e.stepTimer = 0
			e.logEvent("info", "cancel", fmt.Sprintf("Gantry đã về tới vị trí Home (%d, %d) sau khi hủy lệnh", homeY, homeZ))
		}

	case PhaseReturnHome:
		homeY, homeZ := e.wh.EffectiveHome()
		arrived, axis := e.kin.MoveToHome(homeY, homeZ, e.clearanceZ, tolY, tolZ, dt, e.wh.SlotExitAisleY)
		e.motionAxis = axis
		if arrived {
			e.phase = PhaseIdle
			e.stepTimer = 0
			e.logEvent("info", "home", fmt.Sprintf("Crane đã rút về Home (%d, %d)", homeY, homeZ))
		}

	case PhaseReturnInfeedMove:
		aisleY := e.wh.InfeedAisleY()
		arrived, axis := e.kin.MoveToSlot(aisleY, infeedY, e.wh.InfeedLevelZ, e.clearanceZ, tolY, tolZ, dt, e.wh.SlotExitAisleY)
		e.motionAxis = axis
		if arrived {
			e.phase = PhaseReturnInfeedUnloading
			e.stepTimer = 0
			_ = e.mem.SetBool("return_infeed_crane_unloading", true)
			e.logEvent("info", "return", "Đã về tới cổng nhập -> bắt đầu đặt trả hàng")
		}

	case PhaseReturnInfeedUnloading:
		e.motionAxis = "IDLE"
		e.stepTimer += dt
		if e.stepTimer >= unloadDur {
			_ = e.mem.SetBool("return_infeed_crane_unloading", false)
			_ = e.mem.SetBool("crane_product_present", false)
			_ = e.mem.SetBool("infeed_product_present", true)
			_ = e.mem.SetBool("return_infeed_active", false)
			e.triggerPulse("return_infeed_done", e.cfg.DonePulseMS)
			e.phase = PhaseReturnHome
			e.stepTimer = 0
			e.logEvent("info", "return", "Hoàn thành trả hàng về cổng nhập (Return_Infeed_Done 3s) -> rút Crane về Home")
		}

	case PhaseReturnStorageMove:
		ay, ty, tz, ok := e.targetRackMoveCoords()
		if !ok {
			e.phase = PhaseIdle
			return
		}
		arrived, axis := e.kin.MoveToSlot(ay, ty, tz, e.clearanceZ, tolY, tolZ, dt, e.wh.SlotExitAisleY)
		e.motionAxis = axis
		if arrived {
			e.phase = PhaseReturnStorageUnload
			e.stepTimer = 0
			_ = e.mem.SetBool("return_storage_crane_unloading", true)
			e.logEvent("info", "return", fmt.Sprintf("Đã quay lại ô [%d,%d,%d] -> đặt trả hàng vào kho", e.jobRow, e.jobRack, e.jobLevel))
		}

	case PhaseReturnStorageUnload:
		e.motionAxis = "IDLE"
		e.stepTimer += dt
		if e.stepTimer >= unloadDur {
			_ = e.mem.SetBool("return_storage_crane_unloading", false)
			_ = e.mem.SetBool("crane_product_present", false)
			_ = e.inv.SetOccupied(e.jobRow, e.jobRack, e.jobLevel, true)
			_ = e.mem.SetBool("return_storage_active", false)
			e.triggerPulse("return_storage_done", e.cfg.DonePulseMS)
			e.phase = PhaseReturnHome
			e.stepTimer = 0
			e.logEvent("info", "return", fmt.Sprintf("Hoàn thành trả hàng lại trong kho [%d,%d,%d] (Return_Storage_Done 3s) -> rút Crane về Home", e.jobRow, e.jobRack, e.jobLevel))
		}
	}
}

func (e *Engine) targetRackMoveCoords() (int32, int32, int32, bool) {
	y, err := e.mem.GetRackStorageCoord(e.jobRow, e.jobRack)
	if err != nil {
		return 0, 0, 0, false
	}
	aisleY, ok := e.wh.RackAisleY(e.jobRow, e.jobRack)
	if !ok {
		return 0, 0, 0, false
	}
	z, err := e.mem.GetLevelStorageCoord(e.jobLevel)
	if err != nil {
		return 0, 0, 0, false
	}
	return aisleY, y, z, true
}

func (e *Engine) syncKinematicsToDB() {
	y, z := e.kin.Rounded()
	_ = e.mem.SetDInt("position_gantry", y)
	_ = e.mem.SetDInt("position_lifter", z)
}

// SetMode changes the PLC panel switch between "auto", "manual", and "off".
func (e *Engine) SetMode(mode string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.faultLatched {
		return fmt.Errorf("không thể đổi chế độ khi PLC đang lỗi — hãy Reset Lỗi thủ công trước")
	}
	switch mode {
	case "auto":
		_ = e.mem.SetBool("auto_mode", true)
		_ = e.mem.SetBool("manual_mode", false)
		_ = e.mem.SetBool("auto_running", true)
		e.logEvent("info", "mode", "Chuyển sang chế độ Tự động (Auto mode = 1, Auto Running = 1)")
	case "manual":
		_ = e.mem.SetBool("auto_mode", false)
		_ = e.mem.SetBool("manual_mode", true)
		_ = e.mem.SetBool("auto_running", false)
		e.logEvent("info", "mode", "Chuyển sang chế độ Thủ công (Manual mode = 1, Auto Running = 0)")
	case "off":
		_ = e.mem.SetBool("auto_mode", false)
		_ = e.mem.SetBool("manual_mode", false)
		_ = e.mem.SetBool("auto_running", false)
		e.logEvent("info", "mode", "Tắt switch Auto/Manual")
	default:
		return fmt.Errorf("unknown mode %q", mode)
	}
	return nil
}

// ResetError manually clears all Error_W1..W4 bits and unlatches fault state (operator remains responsible for enabling Auto).
func (e *Engine) ResetError() {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, w := range []string{"error_w1", "error_w2", "error_w3", "error_w4"} {
		_ = e.mem.SetWord(w, 0)
	}
	e.faultLatched = false
	e.phase = PhaseIdle
	e.stepTimer = 0
	_ = e.mem.SetBool("gantry_ready", true)
	e.logEvent("info", "fault", "Nhân viên đã Reset lỗi thủ công (Gantry Ready = 1; cần bật lại Auto mode để chạy tiếp)")
}

// SetErrorBit injects or clears a specific bit in Error_W1..W4.
func (e *Engine) SetErrorBit(word string, bit int, on bool) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.mem.SetWordBit(word, bit, on); err != nil {
		return err
	}
	state := "tắt"
	if on {
		state = "bật"
	}
	e.logEvent("error", "fault", fmt.Sprintf("Tác động %s bit %d -> %s", word, bit, state))
	return nil
}

// SetWarningBit injects or clears a specific bit in Warning_W1..W3.
func (e *Engine) SetWarningBit(word string, bit int, on bool) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.mem.SetWordBit(word, bit, on); err != nil {
		return err
	}
	if !on {
		delete(e.warnBitTimers, warnBitKey{word: strings.ToLower(strings.TrimSpace(word)), bit: bit})
	}
	state := "tắt"
	if on {
		state = "bật"
	}
	e.logEvent("warn", "warning", fmt.Sprintf("Tác động %s bit %d -> %s", word, bit, state))
	return nil
}

// SetManualWarning toggles the direct manual Warning override (when testing pause/resume without Warning_W* bits).
func (e *Engine) SetManualWarning(on bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.manualWarning = on
	_ = e.mem.SetBool("warning", on || e.hasAnyWarningWord())
}

// SetClockFrozen freezes or resumes toggling Clock 1Hz.
func (e *Engine) SetClockFrozen(freeze bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.clock.SetFrozen(freeze)
	if freeze {
		e.logEvent("warn", "clock", "Đóng băng xung Clock 1Hz (mô phỏng đứt kết nối PLC)")
	} else {
		e.logEvent("info", "clock", "Khôi phục phát xung Clock 1Hz")
	}
}

// SetClockWatchdogMode sets "monitor" or "strict".
func (e *Engine) SetClockWatchdogMode(mode string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.clock.SetStrictMode(mode == "strict")
}

// SetTimeScale updates simulation speed multiplier.
func (e *Engine) SetTimeScale(scale float64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if scale > 0 {
		e.timeScale = scale
	}
}

// TimeScale returns the current simulation speed multiplier.
func (e *Engine) TimeScale() float64 {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.timeScale
}

// SetPosition teleports Gantry (Y) and Lifter (Z) directly.
func (e *Engine) SetPosition(y, z int32) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.kin.SetPosition(y, z)
	e.syncKinematicsToDB()
}

// Inventory returns the virtual rack inventory manager.
func (e *Engine) Inventory() *Inventory {
	return e.inv
}

// ResetAll restores the PLC Simulator to clean initial state at Home (0, 0).
func (e *Engine) ResetAll() {
	e.mu.Lock()
	defer e.mu.Unlock()

	for _, sig := range e.mem.Layout().Signals {
		if sig.Group == "I" || sig.Group == "II" || sig.Group == "IV" || sig.Group == "V" {
			switch sig.DataType {
			case "Bool":
				_ = e.mem.SetBool(sig.ID, false)
			case "Int":
				_ = e.mem.SetInt(sig.ID, 0)
			case "DInt":
				_ = e.mem.SetDInt(sig.ID, 0)
			case "Word":
				_ = e.mem.SetWord(sig.ID, 0)
			case "Real":
				_ = e.mem.SetReal(sig.ID, 0)
			}
		}
	}
	e.mem.InitWarehouse(e.wh)
	e.inv.Reset(e.wh)
	homeY, homeZ := e.wh.EffectiveHome()
	e.kin.SetPosition(homeY, homeZ)
	e.clock.SetFrozen(false)
	e.clock.Reset()
	e.pulses = make(map[string]time.Duration)
	e.warnBitTimers = make(map[warnBitKey]time.Duration)
	e.faultLatched = false
	e.manualWarning = false
	e.prevInReq = false
	e.prevOutReq = false
	e.prevCancelReq = false
	e.stepTimer = 0
	e.phase = PhaseIdle
	e.motionAxis = "IDLE"
	e.jobRow, e.jobRack, e.jobLevel, e.jobOutArea = 0, 0, 0, 0
	e.initDefaultOutputs()
	e.logEvent("info", "system", "Reset toàn bộ trạng thái PLC Simulator về mặc định")
}

// Status returns a snapshot of the engine state.
func (e *Engine) Status() EngineStatus {
	e.mu.RLock()
	defer e.mu.RUnlock()
	mode := "monitor"
	if e.clock.StrictMode() {
		mode = "strict"
	}
	activeJob := ""
	switch {
	case e.mem.GetBool("storage_in_active"):
		activeJob = "StorageIn"
	case e.mem.GetBool("storage_out_active"):
		activeJob = "StorageOut"
	case e.mem.GetBool("return_infeed_active"):
		activeJob = "ReturnInfeed"
	case e.mem.GetBool("return_storage_active"):
		activeJob = "ReturnStorage"
	}
	return EngineStatus{
		Phase:             e.phase,
		MotionAxis:        e.motionAxis,
		ClearanceZ:        e.clearanceZ,
		SimTimeMS:         e.simTime.Milliseconds(),
		TimeScale:         e.timeScale,
		CommLost:          e.clock.CommLost(),
		ClockFrozen:       e.clock.IsFrozen(),
		ClockWatchdogMode: mode,
		FaultLatched:      e.faultLatched,
		ActiveJob:         activeJob,
		JobRow:            e.jobRow,
		JobRack:           e.jobRack,
		JobLevel:          e.jobLevel,
		JobOutArea:        e.jobOutArea,
	}
}

// Events returns a copy of logged PLC events (newest last).
func (e *Engine) Events() []Event {
	e.mu.RLock()
	defer e.mu.RUnlock()
	out := make([]Event, len(e.events))
	copy(out, e.events)
	return out
}

func (e *Engine) logEvent(level, category, msg string) {
	e.nextEventID++
	ev := Event{
		ID:        e.nextEventID,
		Timestamp: time.Now().Format("15:04:05.000"),
		SimTimeMS: e.simTime.Milliseconds(),
		Level:     level,
		Category:  category,
		Message:   msg,
	}
	if len(e.events) >= 400 {
		copy(e.events, e.events[1:])
		e.events[len(e.events)-1] = ev
	} else {
		e.events = append(e.events, ev)
	}
}
