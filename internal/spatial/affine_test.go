package spatial

import (
	"errors"
	"math"
	"testing"
)

func almostEq(a, b float64) bool { return math.Abs(a-b) < 1e-6 }

func TestLayerFrameLocalFloorRoundTrip(t *testing.T) {
	frames := []LayerFrame{
		{FloorID: "F1", CalibrationMode: CalibrationManualRigid, Matrix: RigidMatrix(-3000, 500, 0), TZMM: 200},
		{FloorID: "F1", CalibrationMode: CalibrationManualRigid, Matrix: RigidMatrix(1000, 2000, 90), TZMM: 0},
		{FloorID: "F2", CalibrationMode: CalibrationManualRigid, Matrix: Matrix2D{A: -0.95, B: 0.12, TX: 500, C: 0.08, D: 1.8, TY: -500}, TZMM: 1000},
	}
	pt := Point3D{X: 1200, Y: 3400, Z: 800}
	for i, f := range frames {
		w, err := f.LocalToFloor(pt)
		if err != nil {
			t.Fatalf("frame[%d] LocalToFloor: %v", i, err)
		}
		back, err := f.FloorToLocal(w)
		if err != nil {
			t.Fatalf("frame[%d] FloorToLocal: %v", i, err)
		}
		if !almostEq(back.X, pt.X) || !almostEq(back.Y, pt.Y) || !almostEq(back.Z, pt.Z) {
			t.Fatalf("frame[%d] round-trip got %+v want %+v", i, back, pt)
		}
	}

	// Verify exact 90 deg CCW rotation: (100, 0) -> (0, 100) + translation (1000, 2000).
	w, _ := frames[1].LocalToFloor(Point3D{X: 100, Y: 0, Z: 0})
	if !almostEq(w.X, 1000) || !almostEq(w.Y, 2100) {
		t.Fatalf("rot90 got %+v, want (1000, 2100)", w)
	}
}

func TestMatrixComposeAndInvert(t *testing.T) {
	m1 := RigidMatrix(500, -300, 90)
	m2 := Matrix2D{A: 1.05, B: 0.1, TX: 200, C: -0.05, D: 0.95, TY: 400}
	comp := m1.Compose(m2)
	pt := Point2D{X: 300, Y: 400}
	got := comp.Apply(pt)
	want := m1.Apply(m2.Apply(pt))
	if !almostEq(got.X, want.X) || !almostEq(got.Y, want.Y) {
		t.Fatalf("Compose got %+v want %+v", got, want)
	}
	inv, err := comp.Invert()
	if err != nil {
		t.Fatalf("Invert: %v", err)
	}
	back := inv.Apply(got)
	if !almostEq(back.X, pt.X) || !almostEq(back.Y, pt.Y) {
		t.Fatalf("Invert round-trip got %+v want %+v", back, pt)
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

func TestFitAffineLSPreservesShearAndRequiresFourPoints(t *testing.T) {
	// Fewer than 4 points must be rejected.
	three := []ControlPoint{
		{Local: Point2D{0, 0}, World: Point2D{0, 0}},
		{Local: Point2D{1000, 0}, World: Point2D{1000, 0}},
		{Local: Point2D{0, 1000}, World: Point2D{0, 1000}},
	}
	if _, err := FitAffineLS(three); !errors.Is(err, ErrInsufficientPoints) {
		t.Fatalf("3 points err = %v, want ErrInsufficientPoints", err)
	}

	// True 6-DOF affine with shear (B = 0.15) + non-uniform scale + translation.
	trueM := Matrix2D{A: 1.02, B: 0.15, TX: 1200, C: -0.05, D: 0.98, TY: -400}
	locals := []Point2D{{0, 0}, {2000, 0}, {0, 3000}, {2000, 3000}}
	pts := make([]ControlPoint, len(locals))
	for i, l := range locals {
		pts[i] = ControlPoint{Local: l, World: trueM.Apply(l)}
	}
	res, err := FitAffineLS(pts)
	if err != nil {
		t.Fatalf("FitAffineLS: %v", err)
	}
	if !almostEq(res.Matrix.A, trueM.A) || !almostEq(res.Matrix.B, trueM.B) || !almostEq(res.Matrix.TX, trueM.TX) ||
		!almostEq(res.Matrix.C, trueM.C) || !almostEq(res.Matrix.D, trueM.D) || !almostEq(res.Matrix.TY, trueM.TY) {
		t.Fatalf("fitted matrix = %+v, want %+v", res.Matrix, trueM)
	}
	if res.MaxErrorMM > 1e-6 || res.RMSErrorMM > 1e-6 {
		t.Fatalf("expected ~0 residual on exact points, got rms=%v max=%v", res.RMSErrorMM, res.MaxErrorMM)
	}

	// Inject 120 mm measurement error on point 4 -> residual caught and LayerFrame rejects Publish (> 20 mm).
	noisy := append([]ControlPoint(nil), pts...)
	noisy[3].World.X += 120
	noisyRes, err := FitAffineLS(noisy)
	if err != nil {
		t.Fatalf("noisy FitAffineLS: %v", err)
	}
	if noisyRes.MaxErrorMM < 20 || noisyRes.RMSErrorMM <= 0 {
		t.Fatalf("expected non-trivial residual on noisy point, got %+v", noisyRes)
	}
	badFrame := LayerFrame{
		FloorID: "F1", CalibrationMode: CalibrationCalibrated,
		Matrix: noisyRes.Matrix, ControlPoints: noisy,
		RMSErrorMM: noisyRes.RMSErrorMM, MaxErrorMM: noisyRes.MaxErrorMM,
		MaxAllowedErrorMM: 20,
	}
	if err := badFrame.Validate(); !errors.Is(err, ErrAffineErrorTooHigh) {
		t.Fatalf("expected ErrAffineErrorTooHigh, got %v", err)
	}

	// 4 collinear points must fail with ErrSingularMatrix.
	collinear := []ControlPoint{
		{Local: Point2D{0, 0}, World: Point2D{0, 0}},
		{Local: Point2D{100, 100}, World: Point2D{100, 100}},
		{Local: Point2D{200, 200}, World: Point2D{200, 200}},
		{Local: Point2D{300, 300}, World: Point2D{300, 300}},
	}
	if _, err := FitAffineLS(collinear); !errors.Is(err, ErrSingularMatrix) {
		t.Fatalf("collinear 4 pts err = %v, want ErrSingularMatrix", err)
	}
}
