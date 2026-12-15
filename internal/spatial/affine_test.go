package spatial

import (
	"errors"
	"math"
	"testing"
)

func almostEq(a, b float64) bool { return math.Abs(a-b) < 1e-6 }

func TestFrameLocalWorldRoundTrip(t *testing.T) {
	frames := []Frame{
		{ID: "asrs", DeviceClass: "asrs", TXMM: -3000, TYMM: 500, TZMM: 200, RotDeg: 0, ScaleX: 1, ScaleY: 1},
		{ID: "rot90", DeviceClass: "amr", TXMM: 1000, TYMM: 2000, TZMM: 0, RotDeg: 90, ScaleX: 1, ScaleY: 1},
		{ID: "flip", DeviceClass: "shuttle", TXMM: 500, TYMM: -500, TZMM: 1000, RotDeg: 45, ScaleX: -1, ScaleY: 2},
	}
	pt := Point3D{X: 1200, Y: 3400, Z: 800}
	for _, f := range frames {
		w, err := f.LocalToWorld(pt)
		if err != nil {
			t.Fatalf("%s LocalToWorld: %v", f.ID, err)
		}
		back, err := f.WorldToLocal(w)
		if err != nil {
			t.Fatalf("%s WorldToLocal: %v", f.ID, err)
		}
		if !almostEq(back.X, pt.X) || !almostEq(back.Y, pt.Y) || !almostEq(back.Z, pt.Z) {
			t.Fatalf("%s round-trip got %+v want %+v", f.ID, back, pt)
		}
	}

	// Verify exact 90 deg CCW rotation: (100, 0) -> (0, 100) + translation (1000, 2000).
	w, _ := frames[1].LocalToWorld(Point3D{X: 100, Y: 0, Z: 0})
	if !almostEq(w.X, 1000) || !almostEq(w.Y, 2100) {
		t.Fatalf("rot90 got %+v, want (1000, 2100)", w)
	}
}

func TestFitAffineAndCollinearReject(t *testing.T) {
	// Ground truth: 90 deg rotation + translate (500, -300).
	trueFrame := Frame{ID: "t", TXMM: 500, TYMM: -300, RotDeg: 90, ScaleX: 1, ScaleY: 1}
	locals := [3]Point2D{{0, 0}, {1000, 0}, {0, 2000}}
	var pairs [3][2]Point2D
	for i, l := range locals {
		w, _ := trueFrame.LocalToWorld(Point3D{X: l.X, Y: l.Y})
		pairs[i] = [2]Point2D{l, {X: w.X, Y: w.Y}}
	}
	m, err := FitAffine(pairs)
	if err != nil {
		t.Fatalf("FitAffine: %v", err)
	}
	got := m.Apply(Point2D{X: 300, Y: 400})
	want, _ := trueFrame.LocalToWorld(Point3D{X: 300, Y: 400})
	if !almostEq(got.X, want.X) || !almostEq(got.Y, want.Y) {
		t.Fatalf("fitted apply got %+v want %+v", got, want)
	}

	// Collinear points must return ErrSingularMatrix.
	collinear := [3][2]Point2D{{{0, 0}, {0, 0}}, {{1, 1}, {2, 2}}, {{2, 2}, {4, 4}}}
	if _, err := FitAffine(collinear); !errors.Is(err, ErrSingularMatrix) {
		t.Fatalf("collinear err = %v, want ErrSingularMatrix", err)
	}
}

func TestPointInPolygon(t *testing.T) {
	// L-shaped concave polygon.
	poly := []Point2D{{0, 0}, {1000, 0}, {1000, 500}, {500, 500}, {500, 1000}, {0, 1000}}
	if !PointInPolygon(Point2D{250, 250}, poly) {
		t.Error("interior point rejected")
	}
	if !PointInPolygon(Point2D{250, 750}, poly) {
		t.Error("upper arm interior rejected")
	}
	if !PointInPolygon(Point2D{500, 0}, poly) {
		t.Error("boundary point rejected")
	}
	if PointInPolygon(Point2D{750, 750}, poly) {
		t.Error("concave cutout falsely reported inside")
	}
	if PointInPolygon(Point2D{-10, 500}, poly) {
		t.Error("exterior point falsely reported inside")
	}
}
