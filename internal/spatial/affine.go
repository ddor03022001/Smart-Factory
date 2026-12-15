// Package spatial manages multi-floor 2D/3D factory maps, vendor-to-world
// Affine coordinate transforms, SafeArea containment, and map versioning.
package spatial

import (
	"errors"
	"fmt"
	"math"
)

// ErrSingularMatrix is returned when an Affine transform cannot be inverted.
var ErrSingularMatrix = errors.New("spatial: singular affine matrix")

// Point2D is a Cartesian coordinate in millimeters.
type Point2D struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

// Point3D is a 3D Cartesian coordinate in millimeters.
type Point3D struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
	Z float64 `json:"z"`
}

// Matrix2D stores the top two rows of a 3x3 homogeneous 2D affine matrix:
//
//	| A  B  TX |
//	| C  D  TY |
//	| 0  0   1 |
type Matrix2D struct {
	A, B, TX float64
	C, D, TY float64
}

// IdentityMatrix returns the identity 2D affine transform.
func IdentityMatrix() Matrix2D { return Matrix2D{A: 1, D: 1} }

// Det returns the 2x2 linear determinant.
func (m Matrix2D) Det() float64 { return m.A*m.D - m.B*m.C }

// Apply transforms local point p into the target coordinate frame.
func (m Matrix2D) Apply(p Point2D) Point2D {
	return Point2D{
		X: m.A*p.X + m.B*p.Y + m.TX,
		Y: m.C*p.X + m.D*p.Y + m.TY,
	}
}

// Invert computes the exact inverse transform or returns ErrSingularMatrix.
func (m Matrix2D) Invert() (Matrix2D, error) {
	det := m.Det()
	if math.Abs(det) < 1e-9 {
		return Matrix2D{}, ErrSingularMatrix
	}
	invA := m.D / det
	invB := -m.B / det
	invC := -m.C / det
	invD := m.A / det
	return Matrix2D{
		A:  invA,
		B:  invB,
		TX: -(invA*m.TX + invB*m.TY),
		C:  invC,
		D:  invD,
		TY: -(invC*m.TX + invD*m.TY),
	}, nil
}

// FitAffine solves the unique 2D affine transform mapping 3 non-collinear
// (local -> world) landmark pairs for multi-vendor floor calibration.
func FitAffine(pairs [3][2]Point2D) (Matrix2D, error) {
	l0, l1, l2 := pairs[0][0], pairs[1][0], pairs[2][0]
	w0, w1, w2 := pairs[0][1], pairs[1][1], pairs[2][1]

	// Solve linear system M * [l0, l1, l2; 1, 1, 1] = [w0, w1, w2].
	det := l0.X*(l1.Y-l2.Y) - l0.Y*(l1.X-l2.X) + (l1.X*l2.Y - l2.X*l1.Y)
	if math.Abs(det) < 1e-9 {
		return Matrix2D{}, fmt.Errorf("%w: calibration points are collinear", ErrSingularMatrix)
	}
	solveRow := func(v0, v1, v2 float64) (a, b, t float64) {
		da := v0*(l1.Y-l2.Y) - l0.Y*(v1-v2) + (v1*l2.Y - v2*l1.Y)
		db := l0.X*(v1-v2) - v0*(l1.X-l2.X) + (l1.X*v2 - l2.X*v1)
		dt := l0.X*(l1.Y*v2-l2.Y*v1) - l0.Y*(l1.X*v2-l2.X*v1) + v0*(l1.X*l2.Y-l2.X*l1.Y)
		return da / det, db / det, dt / det
	}
	a, b, tx := solveRow(w0.X, w1.X, w2.X)
	c, d, ty := solveRow(w0.Y, w1.Y, w2.Y)
	m := Matrix2D{A: a, B: b, TX: tx, C: c, D: d, TY: ty}
	if math.Abs(m.Det()) < 1e-9 {
		return Matrix2D{}, fmt.Errorf("%w: world calibration points are collinear", ErrSingularMatrix)
	}
	return m, nil
}

// Frame maps one vendor or device local frame into the Factory World Frame.
// Transform order: Scale(ScaleX, ScaleY) -> Rotate(RotDeg CCW) -> Translate(TXMM, TYMM, TZMM).
type Frame struct {
	ID          string  `json:"id"`
	DeviceClass string  `json:"deviceClass"`
	TXMM        float64 `json:"txMm"`
	TYMM        float64 `json:"tyMm"`
	TZMM        float64 `json:"tzMm"`
	RotDeg      float64 `json:"rotDeg"`
	ScaleX      float64 `json:"scaleX"`
	ScaleY      float64 `json:"scaleY"`
}

// Normalized returns a copy with zero scales defaulted to 1.
func (f Frame) Normalized() Frame {
	if f.ScaleX == 0 {
		f.ScaleX = 1
	}
	if f.ScaleY == 0 {
		f.ScaleY = 1
	}
	return f
}

// Matrix builds the 2D affine matrix from f (rejecting degenerate scales).
func (f Frame) Matrix() (Matrix2D, error) {
	sx, sy := f.ScaleX, f.ScaleY
	if sx == 0 {
		sx = 1
	}
	if sy == 0 {
		sy = 1
	}
	if math.IsNaN(sx) || math.IsNaN(sy) || math.IsNaN(f.RotDeg) || math.IsNaN(f.TXMM) || math.IsNaN(f.TYMM) {
		return Matrix2D{}, fmt.Errorf("%w: NaN parameter in frame %q", ErrSingularMatrix, f.ID)
	}
	rad := f.RotDeg * math.Pi / 180.0
	cos, sin := math.Cos(rad), math.Sin(rad)
	m := Matrix2D{
		A:  cos * sx,
		B:  -sin * sy,
		TX: f.TXMM,
		C:  sin * sx,
		D:  cos * sy,
		TY: f.TYMM,
	}
	if math.Abs(m.Det()) < 1e-9 {
		return Matrix2D{}, fmt.Errorf("%w: frame %q has zero determinant", ErrSingularMatrix, f.ID)
	}
	return m, nil
}

// LocalToWorld maps a device-local 3D point (mm) into the Factory World Frame.
func (f Frame) LocalToWorld(p Point3D) (Point3D, error) {
	m, err := f.Matrix()
	if err != nil {
		return Point3D{}, err
	}
	w := m.Apply(Point2D{X: p.X, Y: p.Y})
	return Point3D{X: w.X, Y: w.Y, Z: p.Z + f.TZMM}, nil
}

// WorldToLocal maps a Factory World Frame point (mm) back into device-local coordinates.
func (f Frame) WorldToLocal(p Point3D) (Point3D, error) {
	m, err := f.Matrix()
	if err != nil {
		return Point3D{}, err
	}
	inv, err := m.Invert()
	if err != nil {
		return Point3D{}, err
	}
	l := inv.Apply(Point2D{X: p.X, Y: p.Y})
	return Point3D{X: l.X, Y: l.Y, Z: p.Z - f.TZMM}, nil
}

// PointInPolygon checks whether pt lies inside or on the boundary of poly (ray casting).
func PointInPolygon(pt Point2D, poly []Point2D) bool {
	n := len(poly)
	if n < 3 {
		return false
	}
	inside := false
	for i, j := 0, n-1; i < n; j, i = i, i+1 {
		pi, pj := poly[i], poly[j]
		if pointOnSegment(pt, pj, pi) {
			return true
		}
		if ((pi.Y > pt.Y) != (pj.Y > pt.Y)) &&
			(pt.X < (pj.X-pi.X)*(pt.Y-pi.Y)/(pj.Y-pi.Y)+pi.X) {
			inside = !inside
		}
	}
	return inside
}

func pointOnSegment(p, a, b Point2D) bool {
	const eps = 1e-6
	cross := (p.Y-a.Y)*(b.X-a.X) - (p.X-a.X)*(b.Y-a.Y)
	if math.Abs(cross) > eps*(math.Hypot(b.X-a.X, b.Y-a.Y)+1) {
		return false
	}
	minX, maxX := math.Min(a.X, b.X)-eps, math.Max(a.X, b.X)+eps
	minY, maxY := math.Min(a.Y, b.Y)-eps, math.Max(a.Y, b.Y)+eps
	return p.X >= minX && p.X <= maxX && p.Y >= minY && p.Y <= maxY
}
