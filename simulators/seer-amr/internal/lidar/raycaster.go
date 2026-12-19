package lidar

import (
	"fmt"
	"math"
	"math/rand"
	"sync/atomic"
	"time"

	"virtual_amr/internal/mapstore"
)

// VirtualObstacle represents a dynamically injected circular obstacle in map coordinates.
type VirtualObstacle struct {
	ID     string  `json:"id"`
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	Radius float64 `json:"radius"`
	Label  string  `json:"label,omitempty"`
}

// Beam matches SEER laser beam JSON structure expected by control AMR.
type Beam struct {
	Angle      float64 `json:"angle"`
	Dist       float64 `json:"dist"`
	IsObstacle bool    `json:"is_obstacle"`
	IsVirtual  bool    `json:"is_virtual"`
	RSSI       float64 `json:"rssi"`
	Valid      bool    `json:"valid"`
}

// DeviceInfo describes the simulated 2D LiDAR sensor.
type DeviceInfo struct {
	DeviceName    string  `json:"device_name"`
	MaxAngle      float64 `json:"max_angle"`
	MaxRange      float64 `json:"max_range"`
	MinAngle      float64 `json:"min_angle"`
	MinRange      float64 `json:"min_range"`
	PubStep       float64 `json:"pub_step"`
	RealStep      float64 `json:"real_step"`
	ScanFreq      float64 `json:"scan_freq"`
	TimeIncrement float64 `json:"time_increment"`
}

// Header carries laser frame metadata.
type Header struct {
	DataNsec string `json:"data_nsec"`
	FrameID  string `json:"frame_id"`
	PubNsec  string `json:"pub_nsec"`
	Seq      string `json:"seq"`
}

// InstallInfo describes sensor mounting offset in the robot frame (Yaw in degrees).
type InstallInfo struct {
	Upside bool    `json:"upside"`
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	Yaw    float64 `json:"yaw"`
	Z      float64 `json:"z"`
}

// LaserData matches laser_info_model.LaserData & robot_laser_point_cloud.LaserData.
type LaserData struct {
	Beams       []Beam      `json:"beams"`
	DeviceInfo  DeviceInfo  `json:"device_info"`
	Header      Header      `json:"header"`
	InstallInfo InstallInfo `json:"install_info"`
	UseForLoc   bool        `json:"use_forLoc"`
}

// ScanSummary contains both SEER LaserData and raw polar/world arrays for SLAM & Web UI.
type ScanSummary struct {
	LaserData   LaserData
	OriginX     float64
	OriginY     float64
	AnglesRad   []float64
	Distances   []float64
	WorldPoints [][2]float64
}

// Raycaster simulates a 2D LiDAR sensor against the static map grid and dynamic obstacles.
type Raycaster struct {
	NumBeams  int
	MinAngle  float64 // degrees
	MaxAngle  float64 // degrees
	MinRange  float64 // meters
	MaxRange  float64 // meters
	NoiseStd  float64 // meters
	Install   InstallInfo
	seq       uint64
}

// NewRaycaster creates a front-mounted 270-degree 2D LiDAR simulator.
func NewRaycaster(numBeams int, maxRange, noiseStd float64) *Raycaster {
	if numBeams < 36 {
		numBeams = 360
	}
	if maxRange <= 0 {
		maxRange = 20.0
	}
	return &Raycaster{
		NumBeams: numBeams,
		MinAngle: -135.0,
		MaxAngle: 135.0,
		MinRange: 0.05,
		MaxRange: maxRange,
		NoiseStd: noiseStd,
		Install: InstallInfo{
			Upside: false,
			X:      0.35,
			Y:      0.0,
			Z:      0.20,
			Yaw:    0.0,
		},
	}
}

// Scan computes a complete 2D LiDAR scan from robot pose (robotX, robotY, robotAngleRad).
func (r *Raycaster) Scan(grid *mapstore.OccupancyGrid, obstacles []VirtualObstacle, robotX, robotY, robotAngleRad float64) ScanSummary {
	cosA := math.Cos(robotAngleRad)
	sinA := math.Sin(robotAngleRad)
	originX := robotX + (r.Install.X*cosA - r.Install.Y*sinA)
	originY := robotY + (r.Install.X*sinA + r.Install.Y*cosA)
	installYawRad := r.Install.Yaw * math.Pi / 180.0

	stepDeg := (r.MaxAngle - r.MinAngle) / float64(r.NumBeams-1)
	nowNsec := fmt.Sprintf("%d", time.Now().UnixNano())
	seq := atomic.AddUint64(&r.seq, 1)

	beams := make([]Beam, r.NumBeams)
	anglesRad := make([]float64, 0, r.NumBeams)
	distances := make([]float64, 0, r.NumBeams)
	worldPts := make([][2]float64, 0, r.NumBeams)

	// Local fast PRNG seeded per scan for deterministic-speed thread safety
	rng := rand.New(rand.NewSource(int64(seq)*7919 + time.Now().UnixNano()))

	for i := 0; i < r.NumBeams; i++ {
		beamDeg := r.MinAngle + float64(i)*stepDeg
		beamRad := beamDeg * math.Pi / 180.0
		worldAngle := robotAngleRad + installYawRad + beamRad

		bestDist := r.MaxRange
		hit := false
		hitVirtual := false

		// 1. Static map walls
		if grid != nil {
			if d, ok := grid.Raycast(originX, originY, worldAngle, bestDist); ok && d < bestDist {
				bestDist = d
				hit = true
			}
		}

		// 2. Dynamic virtual obstacles
		dx := math.Cos(worldAngle)
		dy := math.Sin(worldAngle)
		for _, obs := range obstacles {
			if d, ok := rayCircleIntersect(originX, originY, dx, dy, obs.X, obs.Y, obs.Radius); ok && d >= r.MinRange && d < bestDist {
				bestDist = d
				hit = true
				hitVirtual = true
			}
		}

		if hit && r.NoiseStd > 0 {
			noisy := bestDist + rng.NormFloat64()*r.NoiseStd
			if noisy >= r.MinRange && noisy <= r.MaxRange {
				bestDist = noisy
			}
		}

		distRounded := math.Round(bestDist*1000) / 1000
		if !hit {
			distRounded = 0
		}

		beams[i] = Beam{
			Angle:      math.Round(beamDeg*1000) / 1000,
			Dist:       distRounded,
			IsObstacle: hit && bestDist < 1.5,
			IsVirtual:  hitVirtual,
			RSSI:       200,
			Valid:      hit && bestDist >= r.MinRange,
		}

		if hit && bestDist >= r.MinRange {
			anglesRad = append(anglesRad, beamRad+installYawRad)
			distances = append(distances, bestDist)
			wx := originX + bestDist*dx
			wy := originY + bestDist*dy
			worldPts = append(worldPts, [2]float64{
				math.Round(wx*1000) / 1000,
				math.Round(wy*1000) / 1000,
			})
		}
	}

	return ScanSummary{
		LaserData: LaserData{
			Beams: beams,
			DeviceInfo: DeviceInfo{
				DeviceName:    "VirtualSICK2D",
				MinAngle:      r.MinAngle,
				MaxAngle:      r.MaxAngle,
				MinRange:      r.MinRange,
				MaxRange:      r.MaxRange,
				PubStep:       stepDeg,
				RealStep:      stepDeg,
				ScanFreq:      15.0,
				TimeIncrement: 1.0 / (15.0 * float64(r.NumBeams)),
			},
			Header: Header{
				DataNsec: nowNsec,
				PubNsec:  nowNsec,
				FrameID:  "laser_front",
				Seq:      fmt.Sprintf("%d", seq),
			},
			InstallInfo: r.Install,
			UseForLoc:   true,
		},
		OriginX:     originX,
		OriginY:     originY,
		AnglesRad:   anglesRad,
		Distances:   distances,
		WorldPoints: worldPts,
	}
}

// rayCircleIntersect computes the nearest positive distance t along ray (ox,oy)+t*(dx,dy)
// intersecting circle (cx,cy,radius). Assumes (dx,dy) is unit length.
func rayCircleIntersect(ox, oy, dx, dy, cx, cy, radius float64) (float64, bool) {
	if radius <= 0 {
		return 0, false
	}
	fx := ox - cx
	fy := oy - cy
	b := 2.0 * (fx*dx + fy*dy)
	c := fx*fx + fy*fy - radius*radius
	disc := b*b - 4.0*c
	if disc < 0 {
		return 0, false
	}
	sqrtDisc := math.Sqrt(disc)
	t1 := (-b - sqrtDisc) * 0.5
	if t1 > 0 {
		return t1, true
	}
	t2 := (-b + sqrtDisc) * 0.5
	if t2 > 0 {
		return t2, true
	}
	return 0, false
}
