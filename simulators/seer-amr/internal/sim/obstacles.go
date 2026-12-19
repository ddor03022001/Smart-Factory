package sim

import (
	"fmt"
	"math"
	"sync/atomic"

	"virtual_amr/internal/lidar"
)

var obsCounter uint64

// AddObstacle injects a circular virtual obstacle at (x, y) with given radius (m).
func (e *Engine) AddObstacle(x, y, radius float64, label string) lidar.VirtualObstacle {
	if radius <= 0 {
		radius = 0.35
	}
	id := fmt.Sprintf("obs_%d", atomic.AddUint64(&obsCounter, 1))
	obs := lidar.VirtualObstacle{
		ID:     id,
		X:      math.Round(x*1000) / 1000,
		Y:      math.Round(y*1000) / 1000,
		Radius: math.Round(radius*1000) / 1000,
		Label:  label,
	}
	e.mu.Lock()
	e.obstacles = append(e.obstacles, obs)
	e.mu.Unlock()
	return obs
}

// RemoveObstacle removes a virtual obstacle by ID. Returns true if found.
func (e *Engine) RemoveObstacle(id string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	for i, o := range e.obstacles {
		if o.ID == id {
			e.obstacles = append(e.obstacles[:i], e.obstacles[i+1:]...)
			return true
		}
	}
	return false
}

// ClearObstacles removes all virtual obstacles.
func (e *Engine) ClearObstacles() {
	e.mu.Lock()
	e.obstacles = nil
	e.mu.Unlock()
}

// ListObstacles returns a copy of current virtual obstacles.
func (e *Engine) ListObstacles() []lidar.VirtualObstacle {
	e.mu.RLock()
	defer e.mu.RUnlock()
	out := make([]lidar.VirtualObstacle, len(e.obstacles))
	copy(out, e.obstacles)
	return out
}

// detectObstaclesAheadLocked checks whether any virtual obstacle lies inside the robot's
// forward safety/slowdown corridor. Caller must hold e.mu.
func (e *Engine) detectObstaclesAheadLocked() (blocked, slowed bool, hitX, hitY float64) {
	if !e.cfg.AutoObstacleBlock || len(e.obstacles) == 0 {
		return false, false, 0, 0
	}
	// Only check directional corridor if moving or navigating
	if e.mode == ModeIdle && e.taskStatus != TaskStatusRunning {
		return false, false, 0, 0
	}

	cosA := math.Cos(e.angle)
	sinA := math.Sin(e.angle)
	const halfCorridorWidth = 0.45 // robot half-width (0.35m) + safety margin

	minBlockDist := math.Inf(1)
	minSlowDist := math.Inf(1)
	var bx, by, sx, sy float64

	for _, obs := range e.obstacles {
		dx := obs.X - e.x
		dy := obs.Y - e.y
		// Transform into robot body frame: fwd along +X, lat along +Y
		fwd := dx*cosA + dy*sinA
		lat := -dx*sinA + dy*cosA

		// Must be in front of robot rear and within corridor width + obstacle radius
		if fwd < -0.2 || math.Abs(lat) > halfCorridorWidth+obs.Radius {
			continue
		}
		edgeDist := fwd - obs.Radius - 0.50 // subtract robot front bumper half-length (0.50m)
		if edgeDist < 0 {
			edgeDist = 0
		}

		if edgeDist <= e.cfg.BlockDistance && edgeDist < minBlockDist {
			minBlockDist = edgeDist
			bx, by = obs.X, obs.Y
			blocked = true
		} else if edgeDist <= e.cfg.SlowDistance && edgeDist < minSlowDist {
			minSlowDist = edgeDist
			sx, sy = obs.X, obs.Y
			slowed = true
		}
	}

	if blocked {
		return true, false, bx, by
	}
	if slowed {
		return false, true, sx, sy
	}
	return false, false, 0, 0
}
