package sim

import (
	"context"
	"fmt"
	"log"
	"math"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"virtual_amr/internal/config"
	"virtual_amr/internal/lidar"
	"virtual_amr/internal/mapstore"
)

// Engine runs the real-time 50Hz simulation loop and owns the authoritative robot state.
type Engine struct {
	cfg       *config.Config
	maps      *mapstore.Store
	raycaster *lidar.Raycaster

	mu sync.RWMutex

	// Pose & Localization
	x              float64
	y              float64
	angle          float64
	confidence     float64
	currentStation string
	lastStation    string
	locMethod      int
	relocStatus    int
	loadmapStatus  int

	// Station presence hold (ensures 100ms polling never misses intermediate stations even at high timeScale)
	stationHoldID    string
	stationHoldUntil time.Time

	// Pending relocation timer
	relocPending     bool
	relocDoneAt      time.Time
	relocTargetX     float64
	relocTargetY     float64
	relocTargetAngle float64

	// Velocities & Motion
	mode       MotionMode
	isStop     bool
	vx, vy, w  float64
	rVx, rVy, rW float64
	steer      float64
	spin       float64
	timeScale  float64
	motorLeft  bool
	motorRight bool

	// Active Route / Motion Primitives
	activeRoute      *mapstore.PlannedRoute
	routeProgress    float64
	nextMilestoneIdx int
	nextCornerIdx    int
	turningInPlace   bool
	turnTargetAngle  float64
	taskStatus       int
	taskType         int
	targetID         string
	targetPoint      []float64
	finishedPath     []string
	unfinishedPath   []string
	moveStatusInfo        string
	taskLegs              []TaskLegState
	desyncStopLegs        bool // fault injection: StopRobot (2000) leaves taskLegs unchanged
	stickyActiveLegs      bool // fault injection: CancelNavigation (3003) leaves taskLegs active
	cancelOnHardwareEStop bool // optional switch (default false = harsh): auto-cancel task on hardware E-Stop

	openLoopRemain  float64
	rotRemain       float64
	rotSpeed        float64
	fixedDistRemain float64
	fixedVx         float64
	fixedVy         float64
	circRadius      float64
	circAngleRemain float64
	circSpeed       float64

	// Safety & Blocking
	emergency   bool
	driverEmc   bool
	electric    bool
	softEmc     bool
	manualBlock bool
	autoBlock   bool
	blockReason int
	blockX      float64
	blockY      float64
	slowed      bool
	slowReason  int
	slowX       float64
	slowY       float64

	// Alarms
	fatals   []AlarmRecord
	errors   []AlarmRecord
	warnings []AlarmRecord
	notices  []AlarmRecord

	// Battery & Power
	batteryLevel float64
	batteryTemp  float64
	charging     bool
	autoCharge   bool
	manualCharge bool
	voltage      float64
	current      float64
	batteryCycle int
	drainFactor  float64

	// Odometry & Runtime
	startedAt         time.Time
	odo               float64
	todayOdo          float64
	controllerTemp    float64
	controllerHumi    float64
	controllerVoltage float64
	leftEncoder       int64
	rightEncoder      int64

	// Jack / Load & Lock
	jackHeight float64
	jackIsFull bool
	lock       LockState

	// SLAM UDP streaming
	slamStatus     int
	slamTargetHost string
	slamTargetPort int

	// Virtual Obstacles
	obstacles []lidar.VirtualObstacle
}

// NewEngine constructs a ready-to-run Virtual AMR engine.
func NewEngine(cfg *config.Config, maps *mapstore.Store) *Engine {
	e := &Engine{
		cfg:               cfg,
		maps:              maps,
		raycaster:         lidar.NewRaycaster(cfg.LidarBeams, cfg.LidarMaxRange, cfg.LidarNoise),
		confidence:        0.98,
		locMethod:         1,
		relocStatus:       RelocStatusCompleted,
		loadmapStatus:     LoadmapSuccess,
		mode:              ModeIdle,
		isStop:            true,
		timeScale:         cfg.TimeScale,
		motorLeft:         cfg.AutoMotorEnable,
		motorRight:        cfg.AutoMotorEnable,
		batteryLevel:      cfg.InitialBattery,
		batteryTemp:       32.4,
		voltage:           51.8,
		current:           -2.1,
		batteryCycle:      42,
		drainFactor:       1.0,
		startedAt:         time.Now(),
		controllerTemp:    38.5,
		controllerHumi:    45.0,
		controllerVoltage: 24.1,
		slamTargetHost:    cfg.SlamUDPHost,
		slamTargetPort:    cfg.SlamUDPPort,
	}

	// Place robot at configured initial station if map is loaded
	if md := maps.Active(); md != nil {
		if st, ok := md.StationMap[cfg.InitialStation]; ok {
			e.x, e.y, e.angle = st.X, st.Y, st.Dir
			e.currentStation = st.ID
			e.lastStation = st.ID
		} else if len(md.Stations) > 0 {
			st := md.Stations[0]
			e.x, e.y, e.angle = st.X, st.Y, st.Dir
			e.currentStation = st.ID
			e.lastStation = st.ID
		}
	}
	return e
}

// Start launches the 50Hz simulation ticker and background UDP SLAM streamer.
func (e *Engine) Start(ctx context.Context) {
	tickDur := time.Second / time.Duration(e.cfg.TickHz)
	go func() {
		ticker := time.NewTicker(tickDur)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				e.Step(tickDur.Seconds())
			}
		}
	}()

	go e.slamUDPLoop(ctx)
}

// Step advances the simulation by realDt seconds (scaled by timeScale). Exposed for deterministic tests.
func (e *Engine) Step(realDt float64) {
	e.mu.Lock()
	defer e.mu.Unlock()

	dt := realDt * e.timeScale
	if dt <= 0 {
		return
	}

	// 1. Handle pending relocation completion
	if e.relocPending && time.Now().After(e.relocDoneAt) {
		e.relocPending = false
		e.x = e.relocTargetX
		e.y = e.relocTargetY
		e.angle = normalizeAngle(e.relocTargetAngle)
		e.confidence = 0.98
		e.relocStatus = RelocStatusCompleted
		e.refreshNearestStationLocked()
	}

	// 2. Check dynamic virtual obstacles ahead
	autoBlk, slowed, hitX, hitY := e.detectObstaclesAheadLocked()
	e.autoBlock = autoBlk
	e.slowed = slowed
	if autoBlk {
		e.blockReason = 1
		e.blockX = hitX
		e.blockY = hitY
	} else if !e.manualBlock {
		e.blockReason = 0
		e.blockX = 0
		e.blockY = 0
	}
	if slowed {
		e.slowReason = 1
		e.slowX = hitX
		e.slowY = hitY
	} else {
		e.slowReason = 0
		e.slowX = 0
		e.slowY = 0
	}

	// 3. Safety interlock check
	inhibited, _ := e.isMotionInhibitedLocked()
	prevX, prevY := e.x, e.y

	if inhibited {
		e.zeroVelocitiesLocked()
	} else {
		switch e.mode {
		case ModePath:
			e.stepPathLocked(dt)
		case ModeOpenLoop:
			e.stepOpenLoopLocked(dt)
		case ModeRotation:
			e.stepRotationLocked(dt)
		case ModeFixedDistance:
			e.stepFixedDistanceLocked(dt)
		case ModeCircular:
			e.stepCircularLocked(dt)
		default:
			e.zeroVelocitiesLocked()
		}
	}

	// 4. Integrate odometry & wheel encoders
	moved := math.Hypot(e.x-prevX, e.y-prevY)
	if moved > 1e-7 {
		e.odo += moved
		e.todayOdo += moved
		const ticksPerMeter = 4096.0
		e.leftEncoder += int64(moved * ticksPerMeter)
		e.rightEncoder += int64(moved * ticksPerMeter)
	}

	// 5. Update battery physics
	e.stepBatteryLocked(dt)
}

func (e *Engine) stepPathLocked(dt float64) {
	if e.activeRoute == nil || e.taskStatus != TaskStatusRunning {
		e.zeroVelocitiesLocked()
		return
	}

	remain := e.activeRoute.TotalLength - e.routeProgress

	// 1. If currently spinning in place (at departure, corner, or final station alignment), finish turning cleanly
	if e.turningInPlace {
		e.stepTurnInPlaceLocked(dt)
		if !e.turningInPlace && remain <= 0.015 {
			e.completeNavigationLocked()
		}
		return
	}

	// 2. Arrived at destination position: smoothly spin to final station dir if !IgnoreDir
	if remain <= 0.015 {
		if len(e.activeRoute.Milestones) > 0 {
			last := e.activeRoute.Milestones[len(e.activeRoute.Milestones)-1]
			e.routeProgress = e.activeRoute.TotalLength
			e.x = last.X
			e.y = last.Y
			e.updateMilestonesLocked()
			if !last.IgnoreDir && math.Abs(normalizeAngle(last.Dir-e.angle)) > 0.025 {
				e.turningInPlace = true
				e.turnTargetAngle = normalizeAngle(last.Dir)
				e.vx, e.vy, e.rVx, e.rVy = 0, 0, 0, 0
				e.stepTurnInPlaceLocked(dt)
				if !e.turningInPlace {
					e.completeNavigationLocked()
				}
				return
			}
		}
		e.completeNavigationLocked()
		return
	}

	// 2. Check if we have reached an upcoming sharp corner along the route
	distToStop := remain
	if e.nextCornerIdx < len(e.activeRoute.Corners) {
		corner := e.activeRoute.Corners[e.nextCornerIdx]
		distToCorner := corner.Distance - e.routeProgress
		if distToCorner <= 0.015 {
			// Snap cleanly to corner vertex, update station milestone, and spin to exit heading
			e.routeProgress = corner.Distance
			e.x = corner.X
			e.y = corner.Y
			e.updateMilestonesLocked()
			e.nextCornerIdx++
			if math.Abs(normalizeAngle(corner.ExitAngle-e.angle)) > 0.05 {
				e.turningInPlace = true
				e.turnTargetAngle = normalizeAngle(corner.ExitAngle)
				e.vx, e.vy, e.rVx, e.rVy = 0, 0, 0, 0
				e.stepTurnInPlaceLocked(dt)
				return
			}
		} else if distToCorner < distToStop {
			distToStop = distToCorner
		}
	}

	// 3. Initial alignment check on current segment (prevents sliding sideways when departing)
	_, _, curSegHeading := e.activeRoute.SampleAtDistance(e.routeProgress)
	if math.Abs(normalizeAngle(curSegHeading-e.angle)) > 0.35 {
		e.turningInPlace = true
		e.turnTargetAngle = normalizeAngle(curSegHeading)
		e.vx, e.vy, e.rVx, e.rVy = 0, 0, 0, 0
		e.stepTurnInPlaceLocked(dt)
		return
	}

	// 4. Compute smooth trapezoidal linear speed braking smoothly into corners and final destination
	targetSpeed := e.cfg.MaxLinearSpeed
	if e.slowed {
		targetSpeed *= 0.35
	}
	brakeSpeed := math.Sqrt(2.0 * e.cfg.LinearAccel * math.Max(distToStop, 0))
	if brakeSpeed < targetSpeed {
		targetSpeed = brakeSpeed
	}
	if targetSpeed < 0.08 && distToStop > 0.015 {
		targetSpeed = 0.08
	}

	curSpeed := math.Hypot(e.vx, e.vy)
	maxDeltaV := e.cfg.LinearAccel * dt
	if targetSpeed > curSpeed {
		curSpeed = math.Min(targetSpeed, curSpeed+maxDeltaV)
	} else {
		curSpeed = math.Max(targetSpeed, curSpeed-maxDeltaV*1.5)
	}

	ds := curSpeed * dt
	if ds > distToStop {
		ds = distToStop
	}
	e.routeProgress += ds

	nx, ny, nh := e.activeRoute.SampleAtDistance(e.routeProgress)
	e.x = nx
	e.y = ny

	// Only follow segment tangent if we have not just landed on the next corner vertex
	atNextCorner := e.nextCornerIdx < len(e.activeRoute.Corners) &&
		(e.activeRoute.Corners[e.nextCornerIdx].Distance-e.routeProgress) <= 0.015
	wCmd := 0.0
	if !atNextCorner {
		hdErr := normalizeAngle(nh - e.angle)
		wCmd = clamp(hdErr/math.Max(dt, 0.02), -e.cfg.MaxAngularSpeed, e.cfg.MaxAngularSpeed)
		if math.Abs(wCmd*dt) >= math.Abs(hdErr) {
			e.angle = normalizeAngle(nh)
		} else {
			e.angle = normalizeAngle(e.angle + wCmd*dt)
		}
	}

	e.vx = curSpeed
	e.vy = 0
	e.w = wCmd
	e.rVx = targetSpeed
	e.rVy = 0
	e.rW = wCmd
	e.isStop = false

	// 5. Check milestone crossings along the route
	e.updateMilestonesLocked()
}

func (e *Engine) stepTurnInPlaceLocked(dt float64) {
	err := normalizeAngle(e.turnTargetAngle - e.angle)
	const doneTol = 0.025 // ~1.4 degrees hysteresis exit
	if math.Abs(err) <= doneTol {
		e.angle = normalizeAngle(e.turnTargetAngle)
		e.turningInPlace = false
		e.vx, e.vy, e.w = 0, 0, 0
		e.rVx, e.rVy, e.rW = 0, 0, 0
		e.isStop = false
		return
	}

	// Smooth angular braking profile into turnTargetAngle
	maxW := e.cfg.MaxAngularSpeed
	brakeW := math.Sqrt(2.0 * e.cfg.AngularAccel * math.Abs(err))
	magW := math.Min(maxW, brakeW)
	if magW < 0.15 {
		magW = 0.15
	}
	desiredW := magW
	if err < 0 {
		desiredW = -magW
	}

	// Smooth angular acceleration
	maxDeltaW := e.cfg.AngularAccel * dt
	if desiredW > e.w {
		e.w = math.Min(desiredW, e.w+maxDeltaW)
	} else {
		e.w = math.Max(desiredW, e.w-maxDeltaW)
	}

	stepA := e.w * dt
	if math.Abs(stepA) >= math.Abs(err) && (stepA*err > 0) {
		e.angle = normalizeAngle(e.turnTargetAngle)
		e.turningInPlace = false
		e.w = 0
	} else {
		e.angle = normalizeAngle(e.angle + stepA)
	}

	e.vx = 0
	e.vy = 0
	e.rVx = 0
	e.rVy = 0
	e.rW = desiredW
	e.isStop = false
}

func (e *Engine) updateMilestonesLocked() {
	if e.activeRoute == nil {
		return
	}

	// Advance milestones we've passed
	for e.nextMilestoneIdx < len(e.activeRoute.Milestones) {
		ms := e.activeRoute.Milestones[e.nextMilestoneIdx]
		if e.routeProgress+e.cfg.StationTolerance >= ms.Distance {
			e.lastStation = ms.StationID
			e.currentStation = ms.StationID
			if e.cfg.StationHoldMs > 0 {
				e.stationHoldID = ms.StationID
				e.stationHoldUntil = time.Now().Add(time.Duration(e.cfg.StationHoldMs) * time.Millisecond)
			}
			e.finishedPath = append(e.finishedPath, ms.StationID)
			if len(e.unfinishedPath) > 0 && e.unfinishedPath[0] == ms.StationID {
				e.unfinishedPath = e.unfinishedPath[1:]
			}
			e.nextMilestoneIdx++
		} else {
			break
		}
	}

	// Update per-leg status for TaskStatus (1110)
	for i := range e.taskLegs {
		if e.routeProgress+e.cfg.StationTolerance >= e.taskLegs[i].EndDist {
			e.taskLegs[i].Status = TaskStatusCompleted
			if i+1 < len(e.taskLegs) && e.taskLegs[i+1].Status == TaskStatusWaiting {
				e.taskLegs[i+1].Status = TaskStatusRunning
			}
		}
	}

	// Keep current_station populated while physically within stationTolerance OR inside hold window
	if time.Now().Before(e.stationHoldUntil) && e.stationHoldID != "" {
		e.currentStation = e.stationHoldID
	} else {
		e.refreshNearestStationLocked()
	}
}

func (e *Engine) refreshNearestStationLocked() {
	md := e.maps.Active()
	if md == nil {
		e.currentStation = ""
		return
	}
	st, dist, ok := md.NearestStation(e.x, e.y)
	if ok && dist <= e.cfg.StationTolerance {
		e.currentStation = st.ID
		e.lastStation = st.ID
	} else {
		e.currentStation = ""
	}
}

func (e *Engine) stepOpenLoopLocked(dt float64) {
	if e.openLoopRemain <= 0 {
		e.mode = ModeIdle
		e.rVx, e.rVy, e.rW = 0, 0, 0
		e.zeroVelocitiesLocked()
		return
	}
	stepDt := math.Min(dt, e.openLoopRemain)
	e.openLoopRemain -= stepDt

	e.vx = e.rVx
	e.vy = e.rVy
	e.w = e.rW
	if e.slowed {
		e.vx *= 0.35
		e.vy *= 0.35
	}

	cosA := math.Cos(e.angle)
	sinA := math.Sin(e.angle)
	e.x += (e.vx*cosA - e.vy*sinA) * stepDt
	e.y += (e.vx*sinA + e.vy*cosA) * stepDt
	e.angle = normalizeAngle(e.angle + e.w*stepDt)
	e.isStop = math.Abs(e.vx) < 1e-4 && math.Abs(e.vy) < 1e-4 && math.Abs(e.w) < 1e-4
	e.refreshNearestStationLocked()
}

func (e *Engine) stepRotationLocked(dt float64) {
	if e.rotRemain <= 0.005 {
		e.mode = ModeIdle
		e.taskStatus = TaskStatusCompleted
		e.moveStatusInfo = "completed"
		e.zeroVelocitiesLocked()
		return
	}
	dA := math.Min(math.Abs(e.rotSpeed)*dt, e.rotRemain)
	sign := 1.0
	if e.rotSpeed < 0 {
		sign = -1.0
	}
	e.angle = normalizeAngle(e.angle + sign*dA)
	e.rotRemain -= dA
	e.vx, e.vy = 0, 0
	e.w = sign * math.Abs(e.rotSpeed)
	e.rW = e.w
	e.isStop = false
}

func (e *Engine) stepFixedDistanceLocked(dt float64) {
	if e.fixedDistRemain <= 0.005 {
		e.mode = ModeIdle
		e.taskStatus = TaskStatusCompleted
		e.moveStatusInfo = "completed"
		e.zeroVelocitiesLocked()
		return
	}
	spd := math.Hypot(e.fixedVx, e.fixedVy)
	step := math.Min(spd*dt, e.fixedDistRemain)
	scale := step / math.Max(spd*dt, 1e-9)

	cosA := math.Cos(e.angle)
	sinA := math.Sin(e.angle)
	vx := e.fixedVx * scale
	vy := e.fixedVy * scale
	e.x += (vx*cosA - vy*sinA) * dt
	e.y += (vx*sinA + vy*cosA) * dt
	e.fixedDistRemain -= step
	e.vx, e.vy, e.w = vx, vy, 0
	e.rVx, e.rVy = e.fixedVx, e.fixedVy
	e.isStop = false
	e.refreshNearestStationLocked()
}

func (e *Engine) stepCircularLocked(dt float64) {
	if e.circAngleRemain <= 0.005 {
		e.mode = ModeIdle
		e.taskStatus = TaskStatusCompleted
		e.moveStatusInfo = "completed"
		e.zeroVelocitiesLocked()
		return
	}
	r := math.Max(math.Abs(e.circRadius), 0.1)
	omega := e.circSpeed / r
	dA := math.Min(math.Abs(omega)*dt, e.circAngleRemain)
	sign := 1.0
	if omega < 0 {
		sign = -1.0
	}
	e.angle = normalizeAngle(e.angle + sign*dA)
	v := math.Abs(e.circSpeed)
	e.x += v * math.Cos(e.angle) * dt
	e.y += v * math.Sin(e.angle) * dt
	e.circAngleRemain -= dA
	e.vx = v
	e.vy = 0
	e.w = sign * math.Abs(omega)
	e.isStop = false
	e.refreshNearestStationLocked()
}

func (e *Engine) stepBatteryLocked(dt float64) {
	isCharging := e.charging || e.autoCharge || e.manualCharge
	if isCharging {
		// Charge ~2% per minute scaled by drainFactor
		e.batteryLevel += (0.02 / 60.0) * dt * e.drainFactor
		if e.batteryLevel >= 1.0 {
			e.batteryLevel = 1.0
		}
		e.current = 12.5
		e.voltage = 48.0 + 6.6*e.batteryLevel
		e.batteryTemp = 34.0
		return
	}

	speed := math.Hypot(e.vx, e.vy)
	// Base idle draw (~0.00001/s) + moving draw (~0.00015/s at 1 m/s)
	drainPerSec := (0.00001 + 0.00015*speed) * e.drainFactor
	e.batteryLevel -= drainPerSec * dt
	if e.batteryLevel < 0 {
		e.batteryLevel = 0
	}
	e.current = -(1.8 + 10.0*speed)
	e.voltage = 46.0 + 8.0*e.batteryLevel
	e.batteryTemp = 31.0 + 4.0*speed
}

// SetBattery adjusts battery level, charging state, and drain multiplier (Admin API).
func (e *Engine) SetBattery(level *float64, charging *bool, drainFactor *float64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if level != nil {
		v := *level
		if v > 1.0 {
			v = v / 100.0
		}
		e.batteryLevel = clamp(v, 0, 1)
	}
	if charging != nil {
		e.charging = *charging
		e.autoCharge = *charging
	}
	if drainFactor != nil && *drainFactor >= 0 {
		e.drainFactor = *drainFactor
	}
}

// SetTimeScale updates simulation speed multiplier (e.g., 1.0, 2.0, 5.0).
func (e *Engine) SetTimeScale(scale float64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.timeScale = clamp(scale, 0.1, 20.0)
}

// SwitchMap switches to an existing map by name.
func (e *Engine) SwitchMap(mapName string) error {
	e.mu.Lock()
	e.loadmapStatus = LoadmapLoading
	e.mu.Unlock()

	md, err := e.maps.LoadOrSwitch(mapName)
	e.mu.Lock()
	defer e.mu.Unlock()
	if err != nil {
		e.loadmapStatus = LoadmapFailed
		return err
	}
	e.loadmapStatus = LoadmapSuccess
	e.mode = ModeIdle
	e.activeRoute = nil
	e.turningInPlace = false
	e.nextCornerIdx = 0
	e.zeroVelocitiesLocked()
	if len(md.Stations) > 0 {
		st := md.Stations[0]
		e.x, e.y, e.angle = st.X, st.Y, st.Dir
		e.currentStation = st.ID
		e.lastStation = st.ID
	}
	return nil
}

// LoadMapRaw persists and activates a newly uploaded .smap JSON payload (Cmd 2025).
func (e *Engine) LoadMapRaw(raw []byte) error {
	e.mu.Lock()
	e.loadmapStatus = LoadmapLoading
	e.mu.Unlock()

	md, err := e.maps.SaveAndLoad(raw)
	e.mu.Lock()
	defer e.mu.Unlock()
	if err != nil {
		e.loadmapStatus = LoadmapFailed
		return err
	}
	e.loadmapStatus = LoadmapSuccess
	e.mode = ModeIdle
	e.activeRoute = nil
	e.turningInPlace = false
	e.nextCornerIdx = 0
	e.zeroVelocitiesLocked()
	if len(md.Stations) > 0 {
		st := md.Stations[0]
		e.x, e.y, e.angle = st.X, st.Y, st.Dir
		e.currentStation = st.ID
		e.lastStation = st.ID
	}
	return nil
}

// StartSlam enables SLAM mode and sets UDP streaming target (Cmd 6100).
func (e *Engine) StartSlam(slamType int, realTime bool, peerIP string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if slamType <= 0 {
		slamType = 2
	}
	if realTime && slamType == 1 {
		slamType = 2
	}
	e.slamStatus = slamType
	if e.cfg.SlamUDPHost != "" {
		e.slamTargetHost = e.cfg.SlamUDPHost
	} else if peerIP != "" {
		e.slamTargetHost = peerIP
	} else if e.slamTargetHost == "" {
		e.slamTargetHost = "127.0.0.1"
	}
	log.Printf("[SLAM] Started (status=%d, real_time=%v, udp_target=%s:%d)", e.slamStatus, realTime, e.slamTargetHost, e.slamTargetPort)
}

// StopSlam disables SLAM streaming (Cmd 6101).
func (e *Engine) StopSlam() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.slamStatus = 0
	log.Printf("[SLAM] Stopped")
}

// ScanLidar computes a live 2D LiDAR scan from the robot's current pose.
func (e *Engine) ScanLidar() lidar.ScanSummary {
	e.mu.RLock()
	x, y, ang := e.x, e.y, e.angle
	obs := make([]lidar.VirtualObstacle, len(e.obstacles))
	copy(obs, e.obstacles)
	e.mu.RUnlock()

	var grid *mapstore.OccupancyGrid
	if md := e.maps.Active(); md != nil {
		grid = md.Grid
	}
	return e.raycaster.Scan(grid, obs, x, y, ang)
}

// slamUDPLoop periodically sends protobuf Message_MapLog UDP packets when SLAM is active.
func (e *Engine) slamUDPLoop(ctx context.Context) {
	hz := e.cfg.SlamStreamHz
	if hz <= 0 {
		hz = 5.0
	}
	interval := time.Duration(float64(time.Second) / hz)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			e.mu.RLock()
			active := e.slamStatus == 2 || e.slamStatus == 4
			targetHost := e.slamTargetHost
			targetPort := e.slamTargetPort
			rx, ry, rw := e.x, e.y, e.angle
			e.mu.RUnlock()

			if !active || targetHost == "" || targetPort <= 0 {
				continue
			}

			scan := e.ScanLidar()
			stepRad := scan.LaserData.DeviceInfo.PubStep * math.Pi / 180.0
			payload := lidar.EncodeMessageMapLog(
				e.raycaster.Install.X,
				e.raycaster.Install.Y,
				e.raycaster.Install.Z,
				stepRad,
				e.raycaster.MaxRange,
				rx, ry, rw,
				scan.Distances,
				scan.AnglesRad,
			)

			addr := net.JoinHostPort(targetHost, strconv.Itoa(targetPort))
			conn, err := net.DialTimeout("udp", addr, 500*time.Millisecond)
			if err != nil {
				continue
			}
			_, _ = conn.Write(payload)
			_ = conn.Close()
		}
	}
}

// MapStore exposes the underlying map store for handlers and admin API.
func (e *Engine) MapStore() *mapstore.Store {
	return e.maps
}

// Snapshot captures a complete consistent snapshot of the virtual AMR state.
func (e *Engine) Snapshot() Snapshot {
	e.mu.RLock()
	defer e.mu.RUnlock()

	md := e.maps.Active()
	mapName, mapMD5 := "", ""
	areaIDs := []string{}
	if md != nil {
		mapName = md.Name
		mapMD5 = md.MD5
		areaIDs = md.AreasContaining(e.x, e.y)
	}

	elapsedMs := time.Since(e.startedAt).Milliseconds()
	pct := 0.0
	remainDist := 0.0
	sourceName := e.lastStation
	closestTarget := e.targetID
	var pathCoords [][]float64
	if e.activeRoute != nil {
		if e.activeRoute.TotalLength > 1e-6 {
			pct = clamp(e.routeProgress/e.activeRoute.TotalLength, 0, 1)
		}
		remainDist = math.Max(0, e.activeRoute.TotalLength-e.routeProgress)
		if len(e.activeRoute.StationIDs) > 0 {
			sourceName = e.activeRoute.StationIDs[0]
		}
		if e.nextMilestoneIdx < len(e.activeRoute.Milestones) {
			closestTarget = e.activeRoute.Milestones[e.nextMilestoneIdx].StationID
		}
		pathCoords = e.activeRoute.ToFloatPath(200)
	} else {
		pathCoords = [][]float64{}
		if e.taskStatus == TaskStatusCompleted {
			pct = 1.0
		}
	}

	copyAlarms := func(src []AlarmRecord) []AlarmRecord {
		if len(src) == 0 {
			return []AlarmRecord{}
		}
		out := make([]AlarmRecord, len(src))
		copy(out, src)
		return out
	}

	copyStrings := func(src []string) []string {
		if len(src) == 0 {
			return []string{}
		}
		out := make([]string, len(src))
		copy(out, src)
		return out
	}

	legs := make([]TaskLegState, len(e.taskLegs))
	copy(legs, e.taskLegs)

	obs := make([]lidar.VirtualObstacle, len(e.obstacles))
	copy(obs, e.obstacles)

	targetPt := make([]float64, len(e.targetPoint))
	copy(targetPt, e.targetPoint)

	macSuffix := strings.ToUpper(e.cfg.RobotID)
	if len(macSuffix) > 2 {
		macSuffix = macSuffix[len(macSuffix)-2:]
	}

	return Snapshot{
		Timestamp:         time.Now().UnixMilli(),
		RobotID:           e.cfg.RobotID,
		RobotModel:        e.cfg.RobotModel,
		VehicleID:         e.cfg.VehicleID,
		CurrentIP:         e.cfg.AdvertisedIP,
		MAC:               "02:AA:BB:CC:DD:" + fmt.Sprintf("%02X", byte(len(macSuffix)*17+1)),
		CurrentMap:        mapName,
		CurrentMapMD5:     mapMD5,
		LoadmapStatus:     e.loadmapStatus,
		X:                 math.Round(e.x*10000) / 10000,
		Y:                 math.Round(e.y*10000) / 10000,
		Angle:             math.Round(e.angle*10000) / 10000,
		Confidence:        e.confidence,
		CurrentStation:    e.currentStation,
		LastStation:       e.lastStation,
		LocMethod:         e.locMethod,
		RelocStatus:       e.relocStatus,
		AreaIDs:           areaIDs,
		Mode:              e.mode,
		IsStop:            e.isStop,
		Vx:                math.Round(e.vx*1000) / 1000,
		Vy:                math.Round(e.vy*1000) / 1000,
		W:                 math.Round(e.w*1000) / 1000,
		RVx:               math.Round(e.rVx*1000) / 1000,
		RVy:               math.Round(e.rVy*1000) / 1000,
		RW:                math.Round(e.rW*1000) / 1000,
		Steer:             e.steer,
		Spin:              e.spin,
		TimeScale:         e.timeScale,
		MotorLeft:         e.motorLeft,
		MotorRight:        e.motorRight,
		TaskStatus:        e.taskStatus,
		TaskType:          e.taskType,
		TargetID:          e.targetID,
		TargetPoint:       targetPt,
		FinishedPath:      copyStrings(e.finishedPath),
		UnfinishedPath:    copyStrings(e.unfinishedPath),
		PathCoords:        pathCoords,
		MoveStatusInfo:    e.moveStatusInfo,
		SourceName:        sourceName,
		ClosestTarget:     closestTarget,
		TaskPercentage:    math.Round(pct*1000) / 1000,
		RemainDistance:    math.Round(remainDist*1000) / 1000,
		TaskLegs:          legs,
		Emergency:         e.emergency,
		DriverEmc:         e.driverEmc,
		Electric:          e.electric,
		SoftEmc:           e.softEmc,
		Blocked:           e.manualBlock || e.autoBlock,
		BlockReason:       e.blockReason,
		BlockX:            e.blockX,
		BlockY:            e.blockY,
		Slowed:            e.slowed,
		SlowReason:        e.slowReason,
		SlowX:             e.slowX,
		SlowY:             e.slowY,
		ManualBlock:       e.manualBlock,
		AutoBlock:         e.autoBlock,
		Fatals:            copyAlarms(e.fatals),
		Errors:            copyAlarms(e.errors),
		Warnings:          copyAlarms(e.warnings),
		Notices:           copyAlarms(e.notices),
		BatteryLevel:      math.Round(e.batteryLevel*10000) / 10000,
		BatteryTemp:       math.Round(e.batteryTemp*10) / 10,
		Charging:          e.charging,
		AutoCharge:        e.autoCharge,
		ManualCharge:      e.manualCharge,
		Voltage:           math.Round(e.voltage*100) / 100,
		Current:           math.Round(e.current*100) / 100,
		MaxChargeVoltage:  54.6,
		MaxChargeCurrent:  20.0,
		BatteryCycle:      e.batteryCycle,
		Odo:               math.Round(e.odo*1000) / 1000,
		TodayOdo:          math.Round(e.todayOdo*1000) / 1000,
		RunTimeMs:         elapsedMs,
		TotalTimeMs:       elapsedMs + 3600_000, // base 1h lifetime mileage/time
		ControllerTemp:    e.controllerTemp,
		ControllerHumi:    e.controllerHumi,
		ControllerVoltage: e.controllerVoltage,
		LeftEncoder:       e.leftEncoder,
		RightEncoder:      e.rightEncoder,
		JackHeight:        e.jackHeight,
		JackIsFull:        e.jackIsFull,
		SlamStatus:        e.slamStatus,
		SlamTarget:        fmt.Sprintf("%s:%d", e.slamTargetHost, e.slamTargetPort),
		CurrentLock:       e.lock,
		Obstacles:         obs,
	}
}
