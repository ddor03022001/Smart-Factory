package mapstore

import "math"

// EvalCubicBezier evaluates B(t) for a cubic Bezier curve at parameter t in [0, 1].
func EvalCubicBezier(p0, p1, p2, p3 Point2D, t float64) Point2D {
	u := 1.0 - t
	u2 := u * u
	u3 := u2 * u
	t2 := t * t
	t3 := t2 * t
	return Point2D{
		X: u3*p0.X + 3*u2*t*p1.X + 3*u*t2*p2.X + t3*p3.X,
		Y: u3*p0.Y + 3*u2*t*p1.Y + 3*u*t2*p2.Y + t3*p3.Y,
	}
}

// SampleCubicBezier samples a cubic Bezier curve roughly every stepMeters and returns
// the sampled points (including start and end) plus total arc length in meters.
func SampleCubicBezier(p0, p1, p2, p3 Point2D, stepMeters float64) ([]Point2D, float64) {
	if stepMeters <= 0 {
		stepMeters = 0.05
	}

	// First pass: dense polyline to measure arc length accurately
	const denseN = 64
	densePts := make([]Point2D, denseN+1)
	cumLen := make([]float64, denseN+1)
	densePts[0] = p0
	for i := 1; i <= denseN; i++ {
		t := float64(i) / float64(denseN)
		densePts[i] = EvalCubicBezier(p0, p1, p2, p3, t)
		cumLen[i] = cumLen[i-1] + math.Hypot(densePts[i].X-densePts[i-1].X, densePts[i].Y-densePts[i-1].Y)
	}
	totalLen := cumLen[denseN]
	if totalLen < 1e-6 {
		return []Point2D{p0, p3}, 0
	}

	numSegs := int(math.Ceil(totalLen / stepMeters))
	if numSegs < 2 {
		numSegs = 2
	}
	if numSegs > 4000 {
		numSegs = 4000
	}

	out := make([]Point2D, 0, numSegs+1)
	out = append(out, p0)

	j := 1
	for k := 1; k < numSegs; k++ {
		targetDist := totalLen * float64(k) / float64(numSegs)
		for j < denseN && cumLen[j] < targetDist {
			j++
		}
		segLen := cumLen[j] - cumLen[j-1]
		alpha := 0.0
		if segLen > 1e-9 {
			alpha = (targetDist - cumLen[j-1]) / segLen
		}
		a := densePts[j-1]
		b := densePts[j]
		out = append(out, Point2D{
			X: a.X + alpha*(b.X-a.X),
			Y: a.Y + alpha*(b.Y-a.Y),
		})
	}
	out = append(out, p3)
	return out, totalLen
}

// SampleLine samples a straight line segment roughly every stepMeters.
func SampleLine(a, b Point2D, stepMeters float64) ([]Point2D, float64) {
	if stepMeters <= 0 {
		stepMeters = 0.05
	}
	dist := math.Hypot(b.X-a.X, b.Y-a.Y)
	if dist < 1e-6 {
		return []Point2D{a, b}, 0
	}
	n := int(math.Ceil(dist / stepMeters))
	if n < 1 {
		n = 1
	}
	out := make([]Point2D, 0, n+1)
	for i := 0; i <= n; i++ {
		t := float64(i) / float64(n)
		out = append(out, Point2D{
			X: a.X + t*(b.X-a.X),
			Y: a.Y + t*(b.Y-a.Y),
		})
	}
	return out, dist
}
