// Package asrs implements the Siemens S7 DB999 adapter for the AS/RS Gantry Crane.
package asrs

import (
	"encoding/binary"
	"fmt"
)

const (
	// DBSize is the minimum DB999 byte length covering Groups I..V (bytes 0..299).
	DBSize = 300
	// GroupISize is the gateway-writable header region of DB999 (bytes 0..15).
	GroupISize = 16
)

// GroupI holds the gateway-to-PLC writable signals in DB999 (bytes 0..15).
type GroupI struct {
	ClockSendPLC      bool
	StorageInRequest  bool
	StorageOutRequest bool
	CancelRequest     bool
	StorageInRow      int16
	StorageInRack     int16
	StorageInLevel    int16
	StorageOutRow     int16
	StorageOutRack    int16
	StorageOutLevel   int16
	StorageOutArea    int16
}

// Snapshot holds the decoded operational subset of DB999 needed by the adapter.
type Snapshot struct {
	GroupI GroupI

	// Group II (bytes 16..29)
	Clock1Hz            bool
	AutoMode            bool
	ManualMode          bool
	AutoRunning         bool
	GantryReady         bool
	Warning             bool
	StorageInAck        bool
	StorageInActive     bool
	StorageInDone       bool
	StorageOutAck       bool
	StorageOutActive    bool
	StorageOutDone      bool
	CancelAck           bool
	ReturnInfeedActive  bool
	ReturnInfeedDone    bool
	ReturnStorageActive bool
	ReturnStorageDone   bool
	Loading             bool
	Unloading           bool
	CraneProductPresent bool
	PositionGantryMM    int32
	PositionLifterMM    int32

	// Group III bounds (bytes 30..33)
	NumberRow   int16
	NumberLevel int16

	// Group V alarms (bytes 286..299)
	ErrorWords   [4]uint16
	WarningWords [3]uint16
}

// Busy reports whether the PLC state machine is actively running a job or return cycle.
func (s Snapshot) Busy() bool {
	return s.StorageInActive || s.StorageOutActive || s.ReturnInfeedActive || s.ReturnStorageActive
}

// JobState summarizes the current crane phase for canonical telemetry.
func (s Snapshot) JobState() string {
	switch {
	case s.ReturnInfeedActive:
		return "RETURNING_INFEED"
	case s.ReturnStorageActive:
		return "RETURNING_STORAGE"
	case s.Loading:
		return "LOADING"
	case s.Unloading:
		return "UNLOADING"
	case s.StorageInActive:
		return "INBOUND_ACTIVE"
	case s.StorageOutActive:
		return "OUTBOUND_ACTIVE"
	case s.Warning:
		return "WARNING"
	case s.ManualMode:
		return "MANUAL"
	default:
		return ""
	}
}

// FirstErrorCode decodes the lowest active bit in Error_W1..W4 as Error_01..Error_64.
func (s Snapshot) FirstErrorCode() string {
	for w, val := range s.ErrorWords {
		if val == 0 {
			continue
		}
		for bit := 0; bit < 16; bit++ {
			if (val & (1 << bit)) != 0 {
				return fmt.Sprintf("Error_%02d", w*16+bit+1)
			}
		}
	}
	return ""
}

// EncodeGroupI serializes Group I signals into the 16-byte Big-Endian DB999 header.
func EncodeGroupI(g GroupI) []byte {
	buf := make([]byte, GroupISize)
	setBit(buf, 0, 0, g.ClockSendPLC)
	setBit(buf, 0, 1, g.StorageInRequest)
	setBit(buf, 0, 2, g.StorageOutRequest)
	setBit(buf, 0, 3, g.CancelRequest)
	binary.BigEndian.PutUint16(buf[2:4], uint16(g.StorageInRow))
	binary.BigEndian.PutUint16(buf[4:6], uint16(g.StorageInRack))
	binary.BigEndian.PutUint16(buf[6:8], uint16(g.StorageInLevel))
	binary.BigEndian.PutUint16(buf[8:10], uint16(g.StorageOutRow))
	binary.BigEndian.PutUint16(buf[10:12], uint16(g.StorageOutRack))
	binary.BigEndian.PutUint16(buf[12:14], uint16(g.StorageOutLevel))
	binary.BigEndian.PutUint16(buf[14:16], uint16(g.StorageOutArea))
	return buf
}

// DecodeDB999 decodes a raw DB999 byte buffer (>= 300 bytes) into a Snapshot.
func DecodeDB999(raw []byte) (Snapshot, error) {
	if len(raw) < DBSize {
		return Snapshot{}, fmt.Errorf("asrs: DB999 buffer too short: %d < %d", len(raw), DBSize)
	}
	var s Snapshot
	s.GroupI = GroupI{
		ClockSendPLC:      bit(raw, 0, 0),
		StorageInRequest:  bit(raw, 0, 1),
		StorageOutRequest: bit(raw, 0, 2),
		CancelRequest:     bit(raw, 0, 3),
		StorageInRow:      int16(binary.BigEndian.Uint16(raw[2:4])),
		StorageInRack:     int16(binary.BigEndian.Uint16(raw[4:6])),
		StorageInLevel:    int16(binary.BigEndian.Uint16(raw[6:8])),
		StorageOutRow:     int16(binary.BigEndian.Uint16(raw[8:10])),
		StorageOutRack:    int16(binary.BigEndian.Uint16(raw[10:12])),
		StorageOutLevel:   int16(binary.BigEndian.Uint16(raw[12:14])),
		StorageOutArea:    int16(binary.BigEndian.Uint16(raw[14:16])),
	}

	s.Clock1Hz = bit(raw, 16, 0)
	s.AutoMode = bit(raw, 16, 1)
	s.ManualMode = bit(raw, 16, 2)
	s.AutoRunning = bit(raw, 16, 3)
	s.GantryReady = bit(raw, 16, 4)
	s.Warning = bit(raw, 16, 5)

	s.StorageInAck = bit(raw, 18, 0)
	s.StorageInActive = bit(raw, 18, 1)
	s.StorageInDone = bit(raw, 18, 2)
	s.StorageOutAck = bit(raw, 18, 3)
	s.StorageOutActive = bit(raw, 18, 4)
	s.StorageOutDone = bit(raw, 18, 5)
	s.CancelAck = bit(raw, 18, 6)
	s.ReturnInfeedActive = bit(raw, 18, 7)

	s.ReturnInfeedDone = bit(raw, 19, 0)
	s.ReturnStorageActive = bit(raw, 19, 1)
	s.ReturnStorageDone = bit(raw, 19, 2)
	s.Loading = bit(raw, 19, 3) || bit(raw, 19, 4)
	s.Unloading = bit(raw, 19, 5) || bit(raw, 19, 6) || bit(raw, 19, 7) || bit(raw, 20, 0)
	s.CraneProductPresent = bit(raw, 20, 3)

	s.PositionGantryMM = int32(binary.BigEndian.Uint32(raw[22:26]))
	s.PositionLifterMM = int32(binary.BigEndian.Uint32(raw[26:30]))

	s.NumberRow = int16(binary.BigEndian.Uint16(raw[30:32]))
	s.NumberLevel = int16(binary.BigEndian.Uint16(raw[32:34]))

	for i := 0; i < 4; i++ {
		off := 286 + i*2
		s.ErrorWords[i] = binary.BigEndian.Uint16(raw[off : off+2])
	}
	for i := 0; i < 3; i++ {
		off := 294 + i*2
		s.WarningWords[i] = binary.BigEndian.Uint16(raw[off : off+2])
	}
	return s, nil
}

func bit(b []byte, byteOff, bitOff int) bool {
	return (b[byteOff] & (1 << bitOff)) != 0
}

func setBit(b []byte, byteOff, bitOff int, v bool) {
	if v {
		b[byteOff] |= 1 << bitOff
	} else {
		b[byteOff] &^= 1 << bitOff
	}
}
