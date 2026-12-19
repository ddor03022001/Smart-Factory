package lidar

import (
	"encoding/binary"
	"math"
)

// EncodeMessageMapLog encodes a SEER protobuf Message_MapLog containing one embedded
// Message_MapLogData. The wire format matches control AMR/internal/models/slam_model/slam_message.go:
//
//	Message_MapLog:
//	  field 1 (fixed64 double): laser_pos_x
//	  field 2 (fixed64 double): laser_pos_y
//	  field 3 (fixed64 double): laser_pos_z
//	  field 4 (fixed64 double): laser_step
//	  field 5 (fixed64 double): laser_range_max
//	  field 6 (bytes):          log_data (Message_MapLogData)
//
//	Message_MapLogData:
//	  field 1 (fixed64 double):         robot_odo_x
//	  field 2 (fixed64 double):         robot_odo_y
//	  field 3 (fixed64 double):         robot_odo_w
//	  field 4 (packed repeated double): laser_beam_dist
//	  field 5 (packed repeated double): laser_beam_angle (radians)
func EncodeMessageMapLog(
	laserPosX, laserPosY, laserPosZ, laserStep, laserRangeMax float64,
	robotX, robotY, robotW float64,
	distances, anglesRad []float64,
) []byte {
	logData := EncodeMessageMapLogData(robotX, robotY, robotW, distances, anglesRad)

	out := make([]byte, 0, 64+len(logData))
	out = appendFixed64Double(out, 1, laserPosX)
	out = appendFixed64Double(out, 2, laserPosY)
	out = appendFixed64Double(out, 3, laserPosZ)
	out = appendFixed64Double(out, 4, laserStep)
	out = appendFixed64Double(out, 5, laserRangeMax)
	out = appendLengthDelimited(out, 6, logData)
	return out
}

// EncodeMessageMapLogData encodes an embedded Message_MapLogData protobuf message.
func EncodeMessageMapLogData(robotX, robotY, robotW float64, distances, anglesRad []float64) []byte {
	n := len(distances)
	if len(anglesRad) < n {
		n = len(anglesRad)
	}
	out := make([]byte, 0, 32+n*16+16)
	out = appendFixed64Double(out, 1, robotX)
	out = appendFixed64Double(out, 2, robotY)
	out = appendFixed64Double(out, 3, robotW)
	if n > 0 {
		out = appendPackedDoubles(out, 4, distances[:n])
		out = appendPackedDoubles(out, 5, anglesRad[:n])
	}
	return out
}

func appendTag(dst []byte, fieldNum uint64, wireType uint64) []byte {
	return appendVarint(dst, (fieldNum<<3)|wireType)
}

func appendVarint(dst []byte, v uint64) []byte {
	for v >= 0x80 {
		dst = append(dst, byte(v)|0x80)
		v >>= 7
	}
	return append(dst, byte(v))
}

func appendFixed64Double(dst []byte, fieldNum uint64, val float64) []byte {
	dst = appendTag(dst, fieldNum, 1) // wireType 1 = 64-bit fixed
	var buf [8]byte
	binary.LittleEndian.PutUint64(buf[:], math.Float64bits(val))
	return append(dst, buf[:]...)
}

func appendLengthDelimited(dst []byte, fieldNum uint64, payload []byte) []byte {
	dst = appendTag(dst, fieldNum, 2) // wireType 2 = length-delimited
	dst = appendVarint(dst, uint64(len(payload)))
	return append(dst, payload...)
}

func appendPackedDoubles(dst []byte, fieldNum uint64, vals []float64) []byte {
	dst = appendTag(dst, fieldNum, 2) // wireType 2 = packed repeated
	dst = appendVarint(dst, uint64(len(vals)*8))
	var buf [8]byte
	for _, v := range vals {
		binary.LittleEndian.PutUint64(buf[:], math.Float64bits(v))
		dst = append(dst, buf[:]...)
	}
	return dst
}
