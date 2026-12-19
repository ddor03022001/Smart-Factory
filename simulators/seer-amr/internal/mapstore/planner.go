package mapstore

import (
	"container/heap"
	"fmt"
	"math"
	"strings"
)

// StationMilestone records the cumulative arc distance where the robot passes a station.
type StationMilestone struct {
	StationID string
	Distance  float64
	X         float64
	Y         float64
	Dir       float64
	IgnoreDir bool
}

// RouteCorner marks a sharp heading change along a planned route where a
// differential-drive AMR should decelerate to a stop and spin in place.
type RouteCorner struct {
	Distance  float64
	X         float64
	Y         float64
	ExitAngle float64
	TurnAngle float64
}

// PlannedRoute is a continuous sampled 2D trajectory with station milestones.
type PlannedRoute struct {
	StationIDs  []string           // Ordered station IDs along the route
	Points      []Point2D          // Sampled dense polyline points
	CumDist     []float64          // Cumulative distance at each point in Points
	TotalLength float64            // Total path length in meters
	Milestones  []StationMilestone // Station arrival checkpoints along CumDist
	Corners     []RouteCorner      // Sharp turn points requiring stop-and-spin
}

// PlanStations computes the shortest station sequence from startID to targetID using Dijkstra.
func (m *MapData) PlanStations(startID, targetID string) ([]string, []Curve, error) {
	if m == nil {
		return nil, nil, fmt.Errorf("no active map loaded")
	}
	if _, ok := m.StationMap[targetID]; !ok {
		return nil, nil, fmt.Errorf("target station %q not found on map %q", targetID, m.Name)
	}
	if _, ok := m.StationMap[startID]; !ok {
		return nil, nil, fmt.Errorf("source station %q not found on map %q", startID, m.Name)
	}
	if startID == targetID {
		return []string{startID}, nil, nil
	}

	dist := map[string]float64{startID: 0}
	prevStation := map[string]string{}
	prevCurve := map[string]Curve{}
	visited := map[string]bool{}

	pq := &dijkstraHeap{{id: startID, dist: 0}}
	heap.Init(pq)

	for pq.Len() > 0 {
		cur := heap.Pop(pq).(dijkstraItem)
		if visited[cur.id] {
			continue
		}
		visited[cur.id] = true
		if cur.id == targetID {
			break
		}
		for _, edge := range m.Adj[cur.id] {
			w := edge.Length
			if w <= 0 {
				w = math.Hypot(edge.P3.X-edge.P0.X, edge.P3.Y-edge.P0.Y)
			}
			nd := cur.dist + w
			if old, exists := dist[edge.To]; !exists || nd < old {
				dist[edge.To] = nd
				prevStation[edge.To] = cur.id
				prevCurve[edge.To] = edge
				heap.Push(pq, dijkstraItem{id: edge.To, dist: nd})
			}
		}
	}

	if !visited[targetID] {
		// Disconnected graph fallback: synthesize a direct straight curve between stations
		s0 := m.StationMap[startID]
		s1 := m.StationMap[targetID]
		samples, length := SampleLine(Point2D{X: s0.X, Y: s0.Y}, Point2D{X: s1.X, Y: s1.Y}, 0.05)
		synth := Curve{
			ID:        startID + "-" + targetID,
			ClassName: "StraightFallback",
			From:      startID,
			To:        targetID,
			P0:        Point2D{X: s0.X, Y: s0.Y},
			P3:        Point2D{X: s1.X, Y: s1.Y},
			Length:    length,
			Samples:   samples,
		}
		return []string{startID, targetID}, []Curve{synth}, nil
	}

	// Reconstruct station sequence & curves
	var revStations []string
	var revCurves []Curve
	cur := targetID
	for cur != startID {
		revStations = append(revStations, cur)
		revCurves = append(revCurves, prevCurve[cur])
		cur = prevStation[cur]
	}
	revStations = append(revStations, startID)

	stations := make([]string, len(revStations))
	for i := range revStations {
		stations[i] = revStations[len(revStations)-1-i]
	}
	curves := make([]Curve, len(revCurves))
	for i := range revCurves {
		curves[i] = revCurves[len(revCurves)-1-i]
	}
	return stations, curves, nil
}

// PlanFromPose builds a complete continuous PlannedRoute from robot's current pose
// (or explicit sourceID) to targetID.
func (m *MapData) PlanFromPose(robotX, robotY float64, sourceID, targetID string) (*PlannedRoute, error) {
	if m == nil {
		return nil, fmt.Errorf("no active map loaded")
	}
	if _, ok := m.StationMap[targetID]; !ok {
		return nil, fmt.Errorf("target station %q not found on map %q", targetID, m.Name)
	}

	useSelf := sourceID == "" || strings.EqualFold(sourceID, "SELF_POSITION")
	startID := sourceID
	if useSelf {
		nearest, _, ok := m.NearestStation(robotX, robotY)
		if !ok {
			return nil, fmt.Errorf("map %q has no stations", m.Name)
		}
		startID = nearest.ID
	}

	stations, curves, err := m.PlanStations(startID, targetID)
	if err != nil {
		return nil, err
	}

	return m.buildTrajectory(robotX, robotY, stations, curves)
}

// PlanSequence builds a continuous PlannedRoute visiting an explicit list of target stations
// in order (used by DesignatedNavigation 3066).
func (m *MapData) PlanSequence(robotX, robotY float64, initialSource string, targets []string) (*PlannedRoute, error) {
	if m == nil {
		return nil, fmt.Errorf("no active map loaded")
	}
	if len(targets) == 0 {
		return nil, fmt.Errorf("empty target sequence")
	}

	useSelf := initialSource == "" || strings.EqualFold(initialSource, "SELF_POSITION")
	curStation := initialSource
	if useSelf {
		nearest, _, ok := m.NearestStation(robotX, robotY)
		if !ok {
			return nil, fmt.Errorf("map %q has no stations", m.Name)
		}
		curStation = nearest.ID
	}

	allStations := []string{curStation}
	var allCurves []Curve
	for _, tgt := range targets {
		if tgt == "" {
			continue
		}
		if tgt == curStation {
			continue
		}
		legStations, legCurves, err := m.PlanStations(curStation, tgt)
		if err != nil {
			return nil, err
		}
		if len(legStations) > 1 {
			allStations = append(allStations, legStations[1:]...)
			allCurves = append(allCurves, legCurves...)
		}
		curStation = tgt
	}

	return m.buildTrajectory(robotX, robotY, allStations, allCurves)
}

func (m *MapData) buildTrajectory(robotX, robotY float64, stations []string, curves []Curve) (*PlannedRoute, error) {
	route := &PlannedRoute{
		StationIDs: make([]string, 0, len(stations)),
		Points:     make([]Point2D, 0, 256),
		CumDist:    make([]float64, 0, 256),
		Milestones: make([]StationMilestone, 0, len(stations)),
	}

	appendPoints := func(pts []Point2D) {
		for _, p := range pts {
			if len(route.Points) == 0 {
				route.Points = append(route.Points, p)
				route.CumDist = append(route.CumDist, 0)
				continue
			}
			last := route.Points[len(route.Points)-1]
			seg := math.Hypot(p.X-last.X, p.Y-last.Y)
			if seg < 1e-6 {
				continue
			}
			route.TotalLength += seg
			route.Points = append(route.Points, p)
			route.CumDist = append(route.CumDist, route.TotalLength)
		}
	}

	firstSt := m.StationMap[stations[0]]
	distToFirst := math.Hypot(firstSt.X-robotX, firstSt.Y-robotY)
	if distToFirst > 0.05 {
		approach, _ := SampleLine(Point2D{X: robotX, Y: robotY}, Point2D{X: firstSt.X, Y: firstSt.Y}, 0.05)
		appendPoints(approach)
	} else {
		appendPoints([]Point2D{{X: robotX, Y: robotY}})
	}

	route.StationIDs = append(route.StationIDs, firstSt.ID)
	route.Milestones = append(route.Milestones, StationMilestone{
		StationID: firstSt.ID,
		Distance:  route.TotalLength,
		X:         firstSt.X,
		Y:         firstSt.Y,
		Dir:       firstSt.Dir,
		IgnoreDir: firstSt.IgnoreDir,
	})

	for _, c := range curves {
		appendPoints(c.Samples)
		toSt := m.StationMap[c.To]
		route.StationIDs = append(route.StationIDs, toSt.ID)
		route.Milestones = append(route.Milestones, StationMilestone{
			StationID: toSt.ID,
			Distance:  route.TotalLength,
			X:         toSt.X,
			Y:         toSt.Y,
			Dir:       toSt.Dir,
			IgnoreDir: toSt.IgnoreDir,
		})
	}

	route.detectCorners(0.35) // ~20 degrees threshold for stop-and-spin corners
	return route, nil
}

// detectCorners scans the sampled polyline for sharp heading discontinuities.
func (r *PlannedRoute) detectCorners(minTurnRad float64) {
	n := len(r.Points)
	if n < 3 {
		return
	}
	const minCornerGap = 0.20 // meters
	for i := 1; i < n-1; i++ {
		if r.CumDist[i] < 0.05 || r.TotalLength-r.CumDist[i] < 0.05 {
			continue
		}
		hIn := math.Atan2(r.Points[i].Y-r.Points[i-1].Y, r.Points[i].X-r.Points[i-1].X)
		hOut := math.Atan2(r.Points[i+1].Y-r.Points[i].Y, r.Points[i+1].X-r.Points[i].X)
		turn := wrapAngle(hOut - hIn)
		if math.Abs(turn) < minTurnRad {
			continue
		}
		if len(r.Corners) > 0 && r.CumDist[i]-r.Corners[len(r.Corners)-1].Distance < minCornerGap {
			// Merge close corner samples by keeping the sharpest turn exit heading
			last := &r.Corners[len(r.Corners)-1]
			last.ExitAngle = hOut
			last.TurnAngle = wrapAngle(last.TurnAngle + turn)
			continue
		}
		r.Corners = append(r.Corners, RouteCorner{
			Distance:  r.CumDist[i],
			X:         r.Points[i].X,
			Y:         r.Points[i].Y,
			ExitAngle: hOut,
			TurnAngle: turn,
		})
	}
}

func wrapAngle(a float64) float64 {
	for a > math.Pi {
		a -= 2 * math.Pi
	}
	for a < -math.Pi {
		a += 2 * math.Pi
	}
	return a
}

// SampleAtDistance returns interpolated (x, y, tangentHeading) at arc distance s along the route.
func (r *PlannedRoute) SampleAtDistance(s float64) (float64, float64, float64) {
	if r == nil || len(r.Points) == 0 {
		return 0, 0, 0
	}
	if len(r.Points) == 1 {
		return r.Points[0].X, r.Points[0].Y, 0
	}
	if s <= 0 {
		h := math.Atan2(r.Points[1].Y-r.Points[0].Y, r.Points[1].X-r.Points[0].X)
		return r.Points[0].X, r.Points[0].Y, h
	}
	if s >= r.TotalLength {
		n := len(r.Points)
		h := math.Atan2(r.Points[n-1].Y-r.Points[n-2].Y, r.Points[n-1].X-r.Points[n-2].X)
		return r.Points[n-1].X, r.Points[n-1].Y, h
	}

	// Binary search CumDist
	lo, hi := 0, len(r.CumDist)-1
	for lo < hi-1 {
		mid := (lo + hi) / 2
		if r.CumDist[mid] <= s {
			lo = mid
		} else {
			hi = mid
		}
	}
	a := r.Points[lo]
	b := r.Points[hi]
	seg := r.CumDist[hi] - r.CumDist[lo]
	alpha := 0.0
	if seg > 1e-9 {
		alpha = (s - r.CumDist[lo]) / seg
	}
	x := a.X + alpha*(b.X-a.X)
	y := a.Y + alpha*(b.Y-a.Y)
	heading := math.Atan2(b.Y-a.Y, b.X-a.X)
	return x, y, heading
}

// ToFloatPath exports route coordinates as [][]float64 (downsampled for compact telemetry).
func (r *PlannedRoute) ToFloatPath(maxPoints int) [][]float64 {
	if r == nil || len(r.Points) == 0 {
		return [][]float64{}
	}
	step := 1
	if maxPoints > 0 && len(r.Points) > maxPoints {
		step = len(r.Points) / maxPoints
		if step < 1 {
			step = 1
		}
	}
	out := make([][]float64, 0, len(r.Points)/step+2)
	for i := 0; i < len(r.Points); i += step {
		p := r.Points[i]
		out = append(out, []float64{
			math.Round(p.X*1000) / 1000,
			math.Round(p.Y*1000) / 1000,
		})
	}
	last := r.Points[len(r.Points)-1]
	if len(out) == 0 || out[len(out)-1][0] != math.Round(last.X*1000)/1000 || out[len(out)-1][1] != math.Round(last.Y*1000)/1000 {
		out = append(out, []float64{
			math.Round(last.X*1000) / 1000,
			math.Round(last.Y*1000) / 1000,
		})
	}
	return out
}

type dijkstraItem struct {
	id   string
	dist float64
}

type dijkstraHeap []dijkstraItem

func (h dijkstraHeap) Len() int           { return len(h) }
func (h dijkstraHeap) Less(i, j int) bool { return h[i].dist < h[j].dist }
func (h dijkstraHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *dijkstraHeap) Push(x any)        { *h = append(*h, x.(dijkstraItem)) }
func (h *dijkstraHeap) Pop() any {
	old := *h
	n := len(old)
	item := old[n-1]
	*h = old[:n-1]
	return item
}
