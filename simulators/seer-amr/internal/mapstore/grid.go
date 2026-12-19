package mapstore

import "math"

// OccupancyGrid is a compact 2D spatial bitmap built from map wall points for fast raycasting.
type OccupancyGrid struct {
	OriginX  float64
	OriginY  float64
	CellSize float64
	Width    int
	Height   int
	Cells    []uint8 // 0=free, 1=occupied (map wall)
}

// NewOccupancyGrid allocates a grid covering [minPos, maxPos] with a safety margin.
func NewOccupancyGrid(minPos, maxPos Point2D, cellSize float64) *OccupancyGrid {
	if cellSize <= 0 {
		cellSize = 0.05
	}
	const margin = 1.0
	ox := minPos.X - margin
	oy := minPos.Y - margin
	w := int(math.Ceil((maxPos.X-minPos.X+2*margin)/cellSize)) + 1
	h := int(math.Ceil((maxPos.Y-minPos.Y+2*margin)/cellSize)) + 1

	// Guard against pathological extreme coordinates
	if w < 10 {
		w = 10
	}
	if h < 10 {
		h = 10
	}
	if w*h > 16_000_000 {
		scale := math.Sqrt(float64(w*h) / 16_000_000.0)
		cellSize *= scale
		w = int(math.Ceil((maxPos.X-minPos.X+2*margin)/cellSize)) + 1
		h = int(math.Ceil((maxPos.Y-minPos.Y+2*margin)/cellSize)) + 1
	}

	return &OccupancyGrid{
		OriginX:  ox,
		OriginY:  oy,
		CellSize: cellSize,
		Width:    w,
		Height:   h,
		Cells:    make([]uint8, w*h),
	}
}

// AddPoints marks all given world coordinates as occupied.
func (g *OccupancyGrid) AddPoints(pts []Point2D) {
	if g == nil {
		return
	}
	for _, p := range pts {
		cx, cy := g.WorldToCell(p.X, p.Y)
		g.setOccupied(cx, cy)
	}
}

// AddLine rasterizes a line segment into the occupancy grid.
func (g *OccupancyGrid) AddLine(a, b Point2D) {
	if g == nil {
		return
	}
	dist := math.Hypot(b.X-a.X, b.Y-a.Y)
	steps := int(math.Ceil(dist / (g.CellSize * 0.5)))
	if steps < 1 {
		steps = 1
	}
	for i := 0; i <= steps; i++ {
		t := float64(i) / float64(steps)
		cx, cy := g.WorldToCell(a.X+t*(b.X-a.X), a.Y+t*(b.Y-a.Y))
		g.setOccupied(cx, cy)
	}
}

func (g *OccupancyGrid) setOccupied(cx, cy int) {
	if cx < 0 || cx >= g.Width || cy < 0 || cy >= g.Height {
		return
	}
	g.Cells[cy*g.Width+cx] = 1
}

// WorldToCell converts world coordinates (m) to grid cell indices.
func (g *OccupancyGrid) WorldToCell(x, y float64) (int, int) {
	cx := int(math.Floor((x - g.OriginX) / g.CellSize))
	cy := int(math.Floor((y - g.OriginY) / g.CellSize))
	return cx, cy
}

// IsOccupied checks whether grid cell (cx, cy) is occupied.
func (g *OccupancyGrid) IsOccupied(cx, cy int) bool {
	if g == nil || cx < 0 || cx >= g.Width || cy < 0 || cy >= g.Height {
		return false
	}
	return g.Cells[cy*g.Width+cx] != 0
}

// Raycast casts a single 2D ray from (ox, oy) at angleRad up to maxRange using DDA.
// Returns (distance, hit).
func (g *OccupancyGrid) Raycast(ox, oy, angleRad, maxRange float64) (float64, bool) {
	if g == nil || maxRange <= 0 {
		return maxRange, false
	}
	dx := math.Cos(angleRad)
	dy := math.Sin(angleRad)

	// Start in grid coordinates (continuous)
	gx := (ox - g.OriginX) / g.CellSize
	gy := (oy - g.OriginY) / g.CellSize
	cx := int(math.Floor(gx))
	cy := int(math.Floor(gy))

	stepX := 1
	tDeltaX := math.Inf(1)
	tMaxX := math.Inf(1)
	if math.Abs(dx) > 1e-9 {
		tDeltaX = math.Abs(g.CellSize / dx)
		if dx < 0 {
			stepX = -1
			tMaxX = (gx - float64(cx)) * g.CellSize / (-dx)
		} else {
			tMaxX = (float64(cx+1) - gx) * g.CellSize / dx
		}
	}

	stepY := 1
	tDeltaY := math.Inf(1)
	tMaxY := math.Inf(1)
	if math.Abs(dy) > 1e-9 {
		tDeltaY = math.Abs(g.CellSize / dy)
		if dy < 0 {
			stepY = -1
			tMaxY = (gy - float64(cy)) * g.CellSize / (-dy)
		} else {
			tMaxY = (float64(cy+1) - gy) * g.CellSize / dy
		}
	}

	dist := 0.0
	for dist <= maxRange {
		if cx >= 0 && cx < g.Width && cy >= 0 && cy < g.Height {
			if g.Cells[cy*g.Width+cx] != 0 && dist > 0.05 {
				return dist, true
			}
		} else {
			// If ray moved outside grid and is heading further away, stop early
			if (cx < 0 && dx <= 0) || (cx >= g.Width && dx >= 0) || (cy < 0 && dy <= 0) || (cy >= g.Height && dy >= 0) {
				return maxRange, false
			}
		}

		if tMaxX < tMaxY {
			dist = tMaxX
			tMaxX += tDeltaX
			cx += stepX
		} else {
			dist = tMaxY
			tMaxY += tDeltaY
			cy += stepY
		}
	}
	return maxRange, false
}
