// Package spatial manages multi-floor 2D/3D factory maps, vendor-to-world
// Affine coordinate transforms, SafeArea containment, and map versioning.
package spatial

import (
	"errors"
	"fmt"
	"math"
	"time"
)

var (
	// ErrSingularMatrix is returned when an Affine transform cannot be inverted.
	ErrSingularMatrix = errors.New("spatial: singular affine matrix")
	// ErrInsufficientPoints is returned when calibrating Affine with fewer than 4 points.
	ErrInsufficientPoints = errors.New("spatial: at least 4 control points are required for affine calibration")
	// ErrAffineErrorTooHigh is returned when calibration max residual exceeds maxAllowedErrorMm.
	ErrAffineErrorTooHigh = errors.New("spatial: affine calibration error exceeds threshold")
)

// DefaultMaxAffineErrorMM is the default maximum allowed calibration residual (mm).
const DefaultMaxAffineErrorMM = 50.0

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

// Matrix2D stores the top two rows of a general 6-DOF 3x3 homogeneous 2D affine matrix:
//
//	| A  B  TX |
//	| C  D  TY |
//	| 0  0   1 |
type Matrix2D struct {
	A  float64 `json:"a"`
	B  float64 `json:"b"`
	TX float64 `json:"tx"`
	C  float64 `json:"c"`
	D  float64 `json:"d"`
	TY float64 `json:"ty"`
}

// IdentityMatrix returns the identity 2D affine transform.
func IdentityMatrix() Matrix2D { return Matrix2D{A: 1, D: 1} }

// RigidMatrix builds a pure translation + CCW rotation matrix (mm, degrees).
func RigidMatrix(tx, ty, rotDeg float64) Matrix2D {
	rad := rotDeg * math.Pi / 180.0
	cos, sin := math.Cos(rad), math.Sin(rad)
	return Matrix2D{A: cos, B: -sin, TX: tx, C: sin, D: cos, TY: ty}
}

// Compose returns m * other (applies other first, then m).
func (m Matrix2D) Compose(other Matrix2D) Matrix2D {
	return Matrix2D{
		A:  m.A*other.A + m.B*other.C,
		B:  m.A*other.B + m.B*other.D,
		TX: m.A*other.TX + m.B*other.TY + m.TX,
		C:  m.C*other.A + m.D*other.C,
		D:  m.C*other.B + m.D*other.D,
		TY: m.C*other.TX + m.D*other.TY + m.TY,
	}
}

// Valid reports whether all matrix entries are finite and the determinant is non-zero.
func (m Matrix2D) Valid() bool {
	for _, v := range []float64{m.A, m.B, m.TX, m.C, m.D, m.TY} {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return false
		}
	}
	return math.Abs(m.Det()) >= 1e-9
}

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

// ControlPoint pairs a measured device-local landmark with its known floor/world position (mm).
type ControlPoint struct {
	Local Point2D `json:"local"`
	World Point2D `json:"world"`
}

// CalibrationResult holds the fitted 6-DOF affine matrix and measured residual errors (mm).
type CalibrationResult struct {
	Matrix     Matrix2D `json:"matrix"`
	RMSErrorMM float64  `json:"rmsErrorMm"`
	MaxErrorMM float64  `json:"maxErrorMm"`
}

// CalibrationMode indicates how a LayerFrame's affine matrix was produced.
type CalibrationMode string

const (
	CalibrationCalibrated  CalibrationMode = "CALIBRATED"
	CalibrationManualRigid CalibrationMode = "MANUAL_RIGID"
)

// LayerFrame stores a lossless 6-DOF affine transform for one (device/layer, floor) pair.
// Runtime always evaluates Matrix directly so shear and non-uniform scaling are preserved.
type LayerFrame struct {
	DeviceID          string          `json:"deviceId,omitempty"`
	FloorID           string          `json:"floorId"`
	CalibrationMode   CalibrationMode `json:"calibrationMode"`
	Matrix            Matrix2D        `json:"matrix"`
	TZMM              float64         `json:"tzMm,omitempty"`
	ControlPoints     []ControlPoint  `json:"controlPoints,omitempty"`
	RMSErrorMM        float64         `json:"rmsErrorMm,omitempty"`
	MaxErrorMM        float64         `json:"maxErrorMm,omitempty"`
	MaxAllowedErrorMM float64         `json:"maxAllowedErrorMm,omitempty"`
	CalibratedAt      *time.Time      `json:"calibratedAt,omitempty"`
}

// LocalToFloor maps a device-local 3D point (mm) into the floor's coordinate frame.
func (f LayerFrame) LocalToFloor(p Point3D) (Point3D, error) {
	if !f.Matrix.Valid() {
		return Point3D{}, ErrSingularMatrix
	}
	w := f.Matrix.Apply(Point2D{X: p.X, Y: p.Y})
	return Point3D{X: w.X, Y: w.Y, Z: p.Z + f.TZMM}, nil
}

// FloorToLocal maps a floor-frame 3D point (mm) back into device-local coordinates.
func (f LayerFrame) FloorToLocal(p Point3D) (Point3D, error) {
	inv, err := f.Matrix.Invert()
	if err != nil {
		return Point3D{}, err
	}
	l := inv.Apply(Point2D{X: p.X, Y: p.Y})
	return Point3D{X: l.X, Y: l.Y, Z: p.Z - f.TZMM}, nil
}

// Validate checks invertibility, calibration point count (>=4 when CALIBRATED), and residual threshold.
func (f LayerFrame) Validate() error {
	if f.FloorID == "" {
		return fmt.Errorf("%w: frame floorId is required", ErrInvalidMap)
	}
	if !f.Matrix.Valid() || math.IsNaN(f.TZMM) || math.IsInf(f.TZMM, 0) {
		return fmt.Errorf("%w: invalid matrix on floor %q", ErrSingularMatrix, f.FloorID)
	}
	limit := f.MaxAllowedErrorMM
	if limit <= 0 {
		limit = DefaultMaxAffineErrorMM
	}
	switch f.CalibrationMode {
	case "", CalibrationManualRigid:
		if f.MaxErrorMM > limit {
			return fmt.Errorf("%w: floor %q maxErrorMm %.2f > %.2f", ErrAffineErrorTooHigh, f.FloorID, f.MaxErrorMM, limit)
		}
	case CalibrationCalibrated:
		if len(f.ControlPoints) < 4 {
			return fmt.Errorf("%w: floor %q has %d points", ErrInsufficientPoints, f.FloorID, len(f.ControlPoints))
		}
		_, maxErr := EvalResiduals(f.Matrix, f.ControlPoints)
		if maxErr > limit {
			return fmt.Errorf("%w: floor %q measured maxErrorMm %.2f > %.2f", ErrAffineErrorTooHigh, f.FloorID, maxErr, limit)
		}
		if f.MaxErrorMM > limit {
			return fmt.Errorf("%w: floor %q maxErrorMm %.2f > %.2f", ErrAffineErrorTooHigh, f.FloorID, f.MaxErrorMM, limit)
		}
	default:
		return fmt.Errorf("%w: unknown calibrationMode %q", ErrInvalidMap, f.CalibrationMode)
	}
	return nil
}

// FitAffineLS solves the overdetermined 6-DOF 2D affine transform by Least Squares
// from at least 4 control points and returns the matrix plus RMS/max residuals (mm).
func FitAffineLS(points []ControlPoint) (CalibrationResult, error) {
	if len(points) < 4 {
		return CalibrationResult{}, fmt.Errorf("%w: got %d", ErrInsufficientPoints, len(points))
	}
	// Normal equations: (A^T A) * coeff = A^T * rhs, where each row of A is [x, y, 1].
	var ata [3][3]float64
	var atbx, atby [3]float64
	for _, p := range points {
		row := [3]float64{p.Local.X, p.Local.Y, 1}
		for i := 0; i < 3; i++ {
			for j := 0; j < 3; j++ {
				ata[i][j] += row[i] * row[j]
			}
			atbx[i] += row[i] * p.World.X
			atby[i] += row[i] * p.World.Y
		}
	}
	cx, err := solve3x3(ata, atbx)
	if err != nil {
		return CalibrationResult{}, fmt.Errorf("%w: control points are collinear or degenerate", ErrSingularMatrix)
	}
	cy, err := solve3x3(ata, atby)
	if err != nil {
		return CalibrationResult{}, fmt.Errorf("%w: control points are collinear or degenerate", ErrSingularMatrix)
	}
	m := Matrix2D{A: cx[0], B: cx[1], TX: cx[2], C: cy[0], D: cy[1], TY: cy[2]}
	if !m.Valid() {
		return CalibrationResult{}, fmt.Errorf("%w: fitted matrix has zero determinant", ErrSingularMatrix)
	}
	rms, maxErr := EvalResiduals(m, points)
	return CalibrationResult{Matrix: m, RMSErrorMM: rms, MaxErrorMM: maxErr}, nil
}

// EvalResiduals measures the RMS and max Euclidean error (mm) of m across points.
func EvalResiduals(m Matrix2D, points []ControlPoint) (rmsMM, maxMM float64) {
	if len(points) == 0 {
		return 0, 0
	}
	var sumSq float64
	for _, p := range points {
		got := m.Apply(p.Local)
		d := math.Hypot(got.X-p.World.X, got.Y-p.World.Y)
		sumSq += d * d
		if d > maxMM {
			maxMM = d
		}
	}
	return math.Sqrt(sumSq / float64(len(points))), maxMM
}

// solve3x3 solves A*x = b using Gaussian elimination with partial pivoting.
func solve3x3(a [3][3]float64, b [3]float64) ([3]float64, error) {
	for col := 0; col < 3; col++ {
		pivot := col
		for r := col + 1; r < 3; r++ {
			if math.Abs(a[r][col]) > math.Abs(a[pivot][col]) {
				pivot = r
			}
		}
		if math.Abs(a[pivot][col]) < 1e-9 {
			return [3]float64{}, ErrSingularMatrix
		}
		if pivot != col {
			a[col], a[pivot] = a[pivot], a[col]
			b[col], b[pivot] = b[pivot], b[col]
		}
		for r := col + 1; r < 3; r++ {
			f := a[r][col] / a[col][col]
			for k := col; k < 3; k++ {
				a[r][k] -= f * a[col][k]
			}
			b[r] -= f * b[col]
		}
	}
	var x [3]float64
	for i := 2; i >= 0; i-- {
		sum := b[i]
		for j := i + 1; j < 3; j++ {
			sum -= a[i][j] * x[j]
		}
		x[i] = sum / a[i][i]
	}
	return x, nil
}
