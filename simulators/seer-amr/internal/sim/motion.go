package sim

import (
	"fmt"
	"math"
	"strings"
	"time"

	"virtual_amr/internal/mapstore"
)

// StartPureFixedPath handles Cmd 3051: navigates from sourceID (or SELF_POSITION) to targetID.
func (e *Engine) StartPureFixedPath(sourceID, targetID string) error {
	e.mu.Lock()
	defer e.mu.Unlock()

	if e.emergency || e.driverEmc || e.softEmc {
		return fmt.Errorf("cannot navigate while emergency stop is active")
	}
	if !e.motorLeft || !e.motorRight {
		return fmt.Errorf("cannot navigate while motors are disabled")
	}
	if len(e.fatals) > 0 {
		return fmt.Errorf("cannot navigate while fatal alarm is active")
	}

	md := e.maps.Active()
	route, err := md.PlanFromPose(e.x, e.y, sourceID, targetID)
	if err != nil {
		return err
	}

	leg := TaskLegState{
		TaskID:    fmt.Sprintf("nav_%d", time.Now().UnixMilli()),
		SourceID:  route.StationIDs[0],
		TargetID:  targetID,
		Status:    TaskStatusRunning,
		Type:      TaskTypePathSite,
		StartDist: 0,
		EndDist:   route.TotalLength,
	}

	e.activateRouteLocked(route, []TaskLegState{leg}, targetID, TaskTypePathSite)
	return nil
}

// StartDesignatedNavigation handles Cmd 3066: executes a sequence of move_task_list legs.
func (e *Engine) StartDesignatedNavigation(tasks []DesignatedTaskInput) error {
	e.mu.Lock()
	defer e.mu.Unlock()

	if len(tasks) == 0 {
		return fmt.Errorf("move_task_list is empty")
	}
	if e.emergency || e.driverEmc || e.softEmc {
		return fmt.Errorf("cannot navigate while emergency stop is active")
	}
	if !e.motorLeft || !e.motorRight {
		return fmt.Errorf("cannot navigate while motors are disabled")
	}
	if len(e.fatals) > 0 {
		return fmt.Errorf("cannot navigate while fatal alarm is active")
	}

	md := e.maps.Active()
	targets := make([]string, 0, len(tasks))
	for _, t := range tasks {
		targets = append(targets, t.ID)
	}
	route, err := md.PlanSequence(e.x, e.y, tasks[0].SourceID, targets)
	if err != nil {
		return err
	}

	// Map each task to its target milestone distance along the route
	legs := make([]TaskLegState, 0, len(tasks))
	milestoneIdx := 0
	prevDist := 0.0
	for i, t := range tasks {
		endDist := route.TotalLength
		for j := milestoneIdx; j < len(route.Milestones); j++ {
			if route.Milestones[j].StationID == t.ID {
				endDist = route.Milestones[j].Distance
				milestoneIdx = j
				break
			}
		}
		st := TaskStatusWaiting
		if i == 0 {
			st = TaskStatusRunning
		}
		tid := t.TaskID
		if tid == "" {
			tid = fmt.Sprintf("task_%d_%d", time.Now().UnixMilli(), i)
		}
		legs = append(legs, TaskLegState{
			TaskID:     tid,
			SourceID:   t.SourceID,
			TargetID:   t.ID,
			Status:     st,
			Type:       TaskTypePathSite,
			StartDist:  prevDist,
			EndDist:    endDist,
			Operation:  t.Operation,
			JackHeight: t.JackHeight,
		})
		prevDist = endDist
	}

	finalTarget := tasks[len(tasks)-1].ID
	e.activateRouteLocked(route, legs, finalTarget, TaskTypePathSite)
	return nil
}

func (e *Engine) activateRouteLocked(route *mapstore.PlannedRoute, legs []TaskLegState, targetID string, taskType int) {
	e.mode = ModePath
	e.activeRoute = route
	e.routeProgress = 0
	e.nextMilestoneIdx = 0
	e.nextCornerIdx = 0
	e.turningInPlace = false
	e.taskStatus = TaskStatusRunning
	e.taskType = taskType
	e.targetID = targetID
	e.taskLegs = legs
	e.moveStatusInfo = "running"

	if len(route.Milestones) > 0 {
		lastM := route.Milestones[len(route.Milestones)-1]
		e.targetPoint = []float64{lastM.X, lastM.Y, lastM.Dir}
	}

	e.finishedPath = []string{}
	e.unfinishedPath = append([]string(nil), route.StationIDs...)

	// If already right at the first milestone and there are more milestones, advance index past start
	if len(route.Milestones) > 1 && route.Milestones[0].Distance <= 0.05 {
		e.lastStation = route.Milestones[0].StationID
		e.currentStation = route.Milestones[0].StationID
		e.finishedPath = []string{route.Milestones[0].StationID}
		e.unfinishedPath = append([]string(nil), route.StationIDs[1:]...)
		e.nextMilestoneIdx = 1
	}

	// Special case: already at target (zero-length route)
	if route.TotalLength < 0.02 {
		if len(route.Milestones) > 0 {
			last := route.Milestones[len(route.Milestones)-1]
			if !last.IgnoreDir && math.Abs(normalizeAngle(last.Dir-e.angle)) > 0.025 {
				e.turningInPlace = true
				e.turnTargetAngle = normalizeAngle(last.Dir)
				return
			}
		}
		e.completeNavigationLocked()
	}
}

// PlanNavigatePath handles Cmd 3053 (GetNavigatePath) without moving the robot.
func (e *Engine) PlanNavigatePath(targetID string) ([]string, error) {
	e.mu.RLock()
	x, y := e.x, e.y
	md := e.maps.Active()
	e.mu.RUnlock()

	route, err := md.PlanFromPose(x, y, "SELF_POSITION", targetID)
	if err != nil {
		return nil, err
	}
	return route.StationIDs, nil
}

// PauseNavigation handles Cmd 3001.
func (e *Engine) PauseNavigation() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.taskStatus == TaskStatusRunning {
		e.taskStatus = TaskStatusSuspended
		e.moveStatusInfo = "paused"
		e.zeroVelocitiesLocked()
	}
	for i := range e.taskLegs {
		if e.taskLegs[i].Status == TaskStatusRunning {
			e.taskLegs[i].Status = TaskStatusSuspended
		}
	}
	return nil
}

// ResumeNavigation handles Cmd 3002.
func (e *Engine) ResumeNavigation() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.taskStatus == TaskStatusSuspended && e.activeRoute != nil {
		e.taskStatus = TaskStatusRunning
		e.moveStatusInfo = "running"
		for i := range e.taskLegs {
			if e.taskLegs[i].Status == TaskStatusSuspended {
				e.taskLegs[i].Status = TaskStatusRunning
			}
		}
	}
	return nil
}

// CancelNavigation handles Cmd 3003.
func (e *Engine) CancelNavigation() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.mode = ModeIdle
	e.activeRoute = nil
	e.turningInPlace = false
	e.nextCornerIdx = 0
	e.taskStatus = TaskStatusCanceled
	e.moveStatusInfo = "canceled"
	e.zeroVelocitiesLocked()
	if !e.stickyActiveLegs {
		e.cancelActiveTaskLegsLocked()
	}
	return nil
}

// StopRobot handles Cmd 2000: immediately stops all motion.
func (e *Engine) StopRobot() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.mode = ModeIdle
	e.activeRoute = nil
	e.turningInPlace = false
	e.nextCornerIdx = 0
	if e.taskStatus == TaskStatusWaiting || e.taskStatus == TaskStatusRunning || e.taskStatus == TaskStatusSuspended {
		e.taskStatus = TaskStatusCanceled
		e.moveStatusInfo = "stopped"
	}
	if !e.desyncStopLegs {
		e.cancelActiveTaskLegsLocked()
	}
	e.rVx, e.rVy, e.rW = 0, 0, 0
	e.zeroVelocitiesLocked()
}

func (e *Engine) cancelActiveTaskLegsLocked() {
	for i := range e.taskLegs {
		if e.taskLegs[i].Status == TaskStatusRunning || e.taskLegs[i].Status == TaskStatusSuspended || e.taskLegs[i].Status == TaskStatusWaiting {
			e.taskLegs[i].Status = TaskStatusCanceled
		}
	}
}

// StartOpenLoopMotion handles Cmd 2010: manual velocity command with duration timeout.
func (e *Engine) StartOpenLoopMotion(vx, vy, w, steer, realSteer, duration float64) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if blocked, reason := e.isMotionInhibitedLocked(); blocked {
		return fmt.Errorf("open loop rejected: %s", reason)
	}
	if duration <= 0 {
		duration = 0.5
	}
	e.mode = ModeOpenLoop
	e.activeRoute = nil
	e.rVx = clamp(vx, -e.cfg.MaxLinearSpeed, e.cfg.MaxLinearSpeed)
	e.rVy = clamp(vy, -e.cfg.MaxLinearSpeed, e.cfg.MaxLinearSpeed)
	e.rW = clamp(w, -e.cfg.MaxAngularSpeed, e.cfg.MaxAngularSpeed)
	e.steer = steer
	e.openLoopRemain = duration
	return nil
}

// StartRotation handles Cmd 3056: in-place rotation by angle (rad) at angular speed vw (rad/s).
func (e *Engine) StartRotation(angleRad, vw float64) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if blocked, reason := e.isMotionInhibitedLocked(); blocked {
		return fmt.Errorf("rotation rejected: %s", reason)
	}
	if vw == 0 {
		vw = 0.5
		if angleRad < 0 {
			vw = -0.5
		}
	}
	e.mode = ModeRotation
	e.activeRoute = nil
	e.taskStatus = TaskStatusRunning
	e.taskType = TaskTypeRotation
	e.moveStatusInfo = "rotating"
	e.rotRemain = math.Abs(angleRad)
	e.rotSpeed = clamp(vw, -e.cfg.MaxAngularSpeed, e.cfg.MaxAngularSpeed)
	return nil
}

// StartFixedDistance handles Cmd 3055: move dist meters at (vx, vy).
func (e *Engine) StartFixedDistance(dist, vx, vy float64) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if blocked, reason := e.isMotionInhibitedLocked(); blocked {
		return fmt.Errorf("fixed distance rejected: %s", reason)
	}
	speed := math.Hypot(vx, vy)
	if speed < 1e-4 {
		vx = 0.4
		if dist < 0 {
			vx = -0.4
		}
	}
	e.mode = ModeFixedDistance
	e.activeRoute = nil
	e.taskStatus = TaskStatusRunning
	e.taskType = TaskTypeFreePoint
	e.moveStatusInfo = "fixed_distance"
	e.fixedDistRemain = math.Abs(dist)
	e.fixedVx = clamp(vx, -e.cfg.MaxLinearSpeed, e.cfg.MaxLinearSpeed)
	e.fixedVy = clamp(vy, -e.cfg.MaxLinearSpeed, e.cfg.MaxLinearSpeed)
	return nil
}

// StartCircularMotion handles Cmd 3058: arc movement.
func (e *Engine) StartCircularMotion(rotRadius, rotDegree int, rotSpeed float64) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if blocked, reason := e.isMotionInhibitedLocked(); blocked {
		return fmt.Errorf("circular motion rejected: %s", reason)
	}
	if rotSpeed == 0 {
		rotSpeed = 0.4
	}
	rad := math.Abs(float64(rotDegree)) * math.Pi / 180.0
	e.mode = ModeCircular
	e.activeRoute = nil
	e.taskStatus = TaskStatusRunning
	e.taskType = TaskTypeFreePoint
	e.moveStatusInfo = "circular_motion"
	e.circRadius = float64(rotRadius) / 1000.0 // SEER passes mm or m; guard small radius
	if math.Abs(float64(rotRadius)) <= 20 {
		e.circRadius = float64(rotRadius)
	}
	e.circAngleRemain = rad
	e.circSpeed = clamp(rotSpeed, -e.cfg.MaxLinearSpeed, e.cfg.MaxLinearSpeed)
	return nil
}

// StartRelocation handles Cmd 2002.
func (e *Engine) StartRelocation(isAuto bool, x, y, angle float64, home bool) error {
	e.mu.Lock()
	defer e.mu.Unlock()

	e.relocStatus = RelocStatusRelocing
	e.relocPending = true
	e.relocDoneAt = time.Now().Add(400 * time.Millisecond)

	if home {
		if md := e.maps.Active(); md != nil && len(md.Stations) > 0 {
			st := md.Stations[0]
			e.relocTargetX, e.relocTargetY, e.relocTargetAngle = st.X, st.Y, st.Dir
		}
	} else if isAuto {
		// Keep current pose (or snap cleanly if at origin)
		e.relocTargetX, e.relocTargetY, e.relocTargetAngle = e.x, e.y, e.angle
	} else {
		e.relocTargetX, e.relocTargetY, e.relocTargetAngle = x, y, angle
	}
	return nil
}

// CancelRelocation handles Cmd 2004.
func (e *Engine) CancelRelocation() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.relocPending = false
	e.relocStatus = RelocStatusCompleted
}

// TeleportPose immediately places the robot at a station or coordinate (Admin API).
func (e *Engine) TeleportPose(stationID string, x, y, angle float64) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if strings.TrimSpace(stationID) != "" {
		md := e.maps.Active()
		if md == nil {
			return fmt.Errorf("no active map")
		}
		st, ok := md.StationMap[stationID]
		if !ok {
			return fmt.Errorf("station %q not found", stationID)
		}
		e.x, e.y, e.angle = st.X, st.Y, st.Dir
		e.currentStation = st.ID
		e.lastStation = st.ID
	} else {
		e.x, e.y, e.angle = x, y, angle
		e.refreshNearestStationLocked()
	}
	e.mode = ModeIdle
	e.activeRoute = nil
	e.turningInPlace = false
	e.nextCornerIdx = 0
	e.taskStatus = TaskStatusNone
	e.zeroVelocitiesLocked()
	e.confidence = 0.98
	e.relocStatus = RelocStatusCompleted
	return nil
}

func (e *Engine) completeNavigationLocked() {
	e.mode = ModeIdle
	e.turningInPlace = false
	e.nextCornerIdx = 0
	e.taskStatus = TaskStatusCompleted
	e.moveStatusInfo = "completed"
	e.zeroVelocitiesLocked()

	if e.activeRoute != nil && len(e.activeRoute.Milestones) > 0 {
		last := e.activeRoute.Milestones[len(e.activeRoute.Milestones)-1]
		e.x = last.X
		e.y = last.Y
		e.currentStation = last.StationID
		e.lastStation = last.StationID
		e.finishedPath = append([]string(nil), e.activeRoute.StationIDs...)
		e.unfinishedPath = []string{}
	}
	for i := range e.taskLegs {
		if e.taskLegs[i].Status != TaskStatusCanceled {
			e.taskLegs[i].Status = TaskStatusCompleted
		}
		if strings.EqualFold(e.taskLegs[i].Operation, "JackLoad") {
			e.jackIsFull = true
			if e.taskLegs[i].JackHeight > 0 {
				e.jackHeight = e.taskLegs[i].JackHeight
			} else {
				e.jackHeight = 0.06
			}
		} else if strings.EqualFold(e.taskLegs[i].Operation, "JackUnload") {
			e.jackIsFull = false
			e.jackHeight = 0.0
		}
	}
	e.activeRoute = nil
}

func clamp(v, minV, maxV float64) float64 {
	if v < minV {
		return minV
	}
	if v > maxV {
		return maxV
	}
	return v
}

func normalizeAngle(a float64) float64 {
	for a > math.Pi {
		a -= 2 * math.Pi
	}
	for a < -math.Pi {
		a += 2 * math.Pi
	}
	return a
}
