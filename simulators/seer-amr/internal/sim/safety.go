package sim

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// SetSoftEmergency toggles software emergency stop (Cmd 6004).
func (e *Engine) SetSoftEmergency(active bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.softEmc = active
	if active {
		e.zeroVelocitiesLocked()
	}
}

// SetTaskDesyncFault configures fault injection to simulate controller firmware where
// 1100 reports terminal task_status (e.g. Canceled) while 1110 retains active task legs.
func (e *Engine) SetTaskDesyncFault(desyncStopLegs, stickyActiveLegs bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.desyncStopLegs = desyncStopLegs
	e.stickyActiveLegs = stickyActiveLegs
}

// TaskDesyncFault returns the active 1100/1110 desync fault-injection settings.
func (e *Engine) TaskDesyncFault() (desyncStopLegs, stickyActiveLegs bool) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.desyncStopLegs, e.stickyActiveLegs
}

// SetHardwareEStopCancelTask controls whether hardware E-Stop (emergency / driver_emc)
// automatically cancels the active navigation mission.
// Default is false (harsh mode: robot only zeroes velocity while inhibited and would resume
// driving when hardware E-Stop is released unless canceled by the adapter).
func (e *Engine) SetHardwareEStopCancelTask(cancel bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.cancelOnHardwareEStop = cancel
}

// HardwareEStopCancelTask reports whether hardware E-Stop auto-cancels the active mission.
func (e *Engine) HardwareEStopCancelTask() bool {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.cancelOnHardwareEStop
}

// SetHardwareEmergency sets hardware emergency / driver_emc / electric flags (Admin Fault Injection).
func (e *Engine) SetHardwareEmergency(emergency, driverEmc, electric *bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if emergency != nil {
		e.emergency = *emergency
	}
	if driverEmc != nil {
		e.driverEmc = *driverEmc
	}
	if electric != nil {
		e.electric = *electric
	}
	if e.emergency || e.driverEmc {
		e.zeroVelocitiesLocked()
		if e.cancelOnHardwareEStop {
			e.mode = ModeIdle
			e.activeRoute = nil
			e.turningInPlace = false
			e.nextCornerIdx = 0
			if e.taskStatus == TaskStatusWaiting || e.taskStatus == TaskStatusRunning || e.taskStatus == TaskStatusSuspended {
				e.taskStatus = TaskStatusCanceled
				e.moveStatusInfo = "hw_estop_canceled"
			}
			if !e.desyncStopLegs {
				e.cancelActiveTaskLegsLocked()
			}
		}
	}
}

// SetManualBlock manually toggles blocked state (Admin Fault Injection).
func (e *Engine) SetManualBlock(blocked bool, reason int, bx, by float64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.manualBlock = blocked
	if blocked {
		if reason == 0 {
			reason = 1 // 1 = laser obstacle
		}
		e.blockReason = reason
		e.blockX = bx
		e.blockY = by
		e.zeroVelocitiesLocked()
	} else if !e.autoBlock {
		e.blockReason = 0
		e.blockX = 0
		e.blockY = 0
	}
}

// SetMotorEnable enables or disables left/right drive motors (Cmd 6201).
func (e *Engine) SetMotorEnable(motorName string, enable bool) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	switch strings.ToLower(strings.TrimSpace(motorName)) {
	case "left":
		e.motorLeft = enable
	case "right":
		e.motorRight = enable
	case "all", "":
		e.motorLeft = enable
		e.motorRight = enable
	default:
		return fmt.Errorf("unknown motor_name %q", motorName)
	}
	if !e.motorLeft || !e.motorRight {
		e.zeroVelocitiesLocked()
	}
	return nil
}

// InjectAlarm adds an alarm of level ("fatal", "error", "warning", "notice").
func (e *Engine) InjectAlarm(level, code, desc, reason string) AlarmRecord {
	e.mu.Lock()
	defer e.mu.Unlock()
	if code == "" {
		code = "52900"
	}
	if desc == "" {
		desc = "Simulated " + level + " alarm"
	}
	rec := AlarmRecord{
		Code:      code,
		Timestamp: time.Now().Unix(),
		Desc:      desc,
		Reason:    reason,
		Times:     1,
	}
	listPtr := e.alarmListPtrLocked(level)
	if listPtr == nil {
		listPtr = &e.errors
	}
	for i := range *listPtr {
		if (*listPtr)[i].Code == code {
			(*listPtr)[i].Times++
			(*listPtr)[i].Timestamp = rec.Timestamp
			(*listPtr)[i].Desc = desc
			return (*listPtr)[i]
		}
	}
	*listPtr = append(*listPtr, rec)
	if strings.EqualFold(level, "fatal") {
		e.zeroVelocitiesLocked()
	}
	return rec
}

// ClearAlarmsAdmin clears alarms for the given level ("all", "fatal", "error", "warning", "notice")
// and optional specific alarm code.
func (e *Engine) ClearAlarmsAdmin(level, code string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	clearList := func(list *[]AlarmRecord) {
		if code == "" {
			*list = nil
			return
		}
		kept := (*list)[:0]
		for _, a := range *list {
			if a.Code != code {
				kept = append(kept, a)
			}
		}
		*list = kept
	}

	switch strings.ToLower(strings.TrimSpace(level)) {
	case "", "all":
		clearList(&e.fatals)
		clearList(&e.errors)
		clearList(&e.warnings)
		clearList(&e.notices)
	case "fatal", "fatals":
		clearList(&e.fatals)
	case "error", "errors":
		clearList(&e.errors)
	case "warning", "warnings":
		clearList(&e.warnings)
	case "notice", "notices":
		clearList(&e.notices)
	}
}

// ClearRobotErrors handles Cmd 4009 (ClearAllError): clears only error-level alarms
// (all errors if errorCodes is empty, or matching codes if provided).
func (e *Engine) ClearRobotErrors(errorCodes []int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(errorCodes) == 0 {
		e.errors = nil
		return
	}
	codeSet := make(map[string]bool, len(errorCodes))
	for _, c := range errorCodes {
		codeSet[strconv.Itoa(c)] = true
	}
	kept := e.errors[:0]
	for _, a := range e.errors {
		if !codeSet[a.Code] {
			kept = append(kept, a)
		}
	}
	e.errors = kept
}

// PreemptControl grants control lock (Cmd 4005).
func (e *Engine) PreemptControl(nickName, remoteIP string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.lock = LockState{
		Locked:   true,
		NickName: nickName,
		IP:       remoteIP,
		Time:     time.Now().Unix(),
	}
}

// ReleaseControl releases control lock (Cmd 4006).
func (e *Engine) ReleaseControl() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.lock = LockState{}
}

func (e *Engine) alarmListPtrLocked(level string) *[]AlarmRecord {
	switch strings.ToLower(strings.TrimSpace(level)) {
	case "fatal", "fatals":
		return &e.fatals
	case "error", "errors":
		return &e.errors
	case "warning", "warnings":
		return &e.warnings
	case "notice", "notices":
		return &e.notices
	default:
		return nil
	}
}

// isMotionInhibitedLocked returns (inhibited, reason). Caller holds e.mu.
func (e *Engine) isMotionInhibitedLocked() (bool, string) {
	if e.emergency || e.driverEmc || e.softEmc {
		return true, "emergency stop active"
	}
	if !e.motorLeft || !e.motorRight {
		return true, "drive motor disabled"
	}
	if len(e.fatals) > 0 {
		return true, "fatal alarm active"
	}
	if e.manualBlock || e.autoBlock {
		return true, "blocked by obstacle"
	}
	return false, ""
}

func (e *Engine) zeroVelocitiesLocked() {
	e.vx = 0
	e.vy = 0
	e.w = 0
	e.isStop = true
}
