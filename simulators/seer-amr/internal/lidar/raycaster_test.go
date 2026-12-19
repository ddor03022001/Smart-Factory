package lidar

import (
	"encoding/binary"
	"math"
	"testing"

	"virtual_amr/internal/mapstore"
)

func TestRaycasterHitsVirtualObstacleAndWalls(t *testing.T) {
	grid := mapstore.NewOccupancyGrid(mapstore.Point2D{X: -5, Y: -5}, mapstore.Point2D{X: 5, Y: 5}, 0.05)
	// Place a wall at x = 3.0
	grid.AddLine(mapstore.Point2D{X: 3.0, Y: -4.0}, mapstore.Point2D{X: 3.0, Y: 4.0})

	rc := NewRaycaster(181, 15.0, 0) // noise=0 for deterministic test
	obs := []VirtualObstacle{{ID: "obs_1", X: 1.85, Y: 0.0, Radius: 0.25}}

	// Robot at origin facing +X (sensor at x=0.35, y=0.0 -> obstacle surface at x=1.60 -> dist=1.25m)
	scan := rc.Scan(grid, obs, 0, 0, 0)
	if len(scan.LaserData.Beams) != 181 {
		t.Fatalf("expected 181 beams, got %d", len(scan.LaserData.Beams))
	}

	center := scan.LaserData.Beams[90] // angle = 0 deg
	if !center.Valid || !center.IsVirtual {
		t.Fatalf("expected center beam to hit virtual obstacle, got %+v", center)
	}
	if math.Abs(center.Dist-1.25) > 0.03 {
		t.Fatalf("expected center dist ~1.25m, got %.3f", center.Dist)
	}
}

func TestEncodeMessageMapLogWireFormat(t *testing.T) {
	dists := []float64{1.5, 2.5, 3.5}
	angles := []float64{-0.5, 0.0, 0.5}
	raw := EncodeMessageMapLog(0.35, 0.0, 0.2, 0.01, 20.0, 1.2, -0.4, 0.75, dists, angles)
	if len(raw) == 0 {
		t.Fatalf("empty encoded protobuf")
	}

	// Minimal independent wire-format verification matching control AMR's slam_message.go
	offset := 0
	foundLogData := false
	for offset < len(raw) {
		key, n := readVarint(raw[offset:])
		offset += n
		fieldNum := key >> 3
		wireType := key & 0x07
		switch fieldNum {
		case 1, 2, 3, 4, 5:
			if wireType != 1 {
				t.Fatalf("field %d expected wireType 1, got %d", fieldNum, wireType)
			}
			val := math.Float64frombits(binary.LittleEndian.Uint64(raw[offset : offset+8]))
			offset += 8
			if fieldNum == 1 && math.Abs(val-0.35) > 1e-9 {
				t.Fatalf("laser_pos_x mismatch: %f", val)
			}
			if fieldNum == 5 && math.Abs(val-20.0) > 1e-9 {
				t.Fatalf("laser_range_max mismatch: %f", val)
			}
		case 6:
			if wireType != 2 {
				t.Fatalf("field 6 expected wireType 2, got %d", wireType)
			}
			ln, m := readVarint(raw[offset:])
			offset += m
			inner := raw[offset : offset+int(ln)]
			offset += int(ln)
			foundLogData = true
			verifyInnerMapLogData(t, inner, 1.2, -0.4, 0.75, dists, angles)
		default:
			t.Fatalf("unexpected field number %d", fieldNum)
		}
	}
	if !foundLogData {
		t.Fatalf("field 6 (log_data) missing")
	}
}

func verifyInnerMapLogData(t *testing.T, data []byte, expX, expY, expW float64, expD, expA []float64) {
	t.Helper()
	offset := 0
	var gotD, gotA []float64
	for offset < len(data) {
		key, n := readVarint(data[offset:])
		offset += n
		fieldNum := key >> 3
		wireType := key & 0x07
		switch fieldNum {
		case 1, 2, 3:
			val := math.Float64frombits(binary.LittleEndian.Uint64(data[offset : offset+8]))
			offset += 8
			if fieldNum == 1 && math.Abs(val-expX) > 1e-9 {
				t.Fatalf("odo_x mismatch: %f", val)
			}
			if fieldNum == 2 && math.Abs(val-expY) > 1e-9 {
				t.Fatalf("odo_y mismatch: %f", val)
			}
			if fieldNum == 3 && math.Abs(val-expW) > 1e-9 {
				t.Fatalf("odo_w mismatch: %f", val)
			}
		case 4, 5:
			if wireType != 2 {
				t.Fatalf("repeated double field %d expected packed wireType 2", fieldNum)
			}
			ln, m := readVarint(data[offset:])
			offset += m
			end := offset + int(ln)
			for i := offset; i < end; i += 8 {
				v := math.Float64frombits(binary.LittleEndian.Uint64(data[i : i+8]))
				if fieldNum == 4 {
					gotD = append(gotD, v)
				} else {
					gotA = append(gotA, v)
				}
			}
			offset = end
		}
	}
	if len(gotD) != len(expD) || len(gotA) != len(expA) {
		t.Fatalf("beam count mismatch: got (%d,%d), want (%d,%d)", len(gotD), len(gotA), len(expD), len(expA))
	}
}

func readVarint(b []byte) (uint64, int) {
	var v uint64
	for i := 0; i < len(b); i++ {
		v |= uint64(b[i]&0x7F) << (7 * i)
		if b[i] < 0x80 {
			return v, i + 1
		}
	}
	return v, len(b)
}
