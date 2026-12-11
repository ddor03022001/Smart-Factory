package asrs

import (
	"encoding/binary"
	"testing"
)

func TestEncodeAndDecodeDB999(t *testing.T) {
	if _, err := DecodeDB999(make([]byte, DBSize-1)); err == nil {
		t.Fatal("short buffer accepted")
	}

	g1 := GroupI{
		ClockSendPLC:      true,
		StorageInRequest:  true,
		CancelRequest:     true,
		StorageInRow:      5,
		StorageInRack:     2,
		StorageInLevel:    4,
		StorageOutRow:     7,
		StorageOutRack:    1,
		StorageOutLevel:   3,
		StorageOutArea:    1,
	}
	raw := make([]byte, DBSize)
	copy(raw[:GroupISize], EncodeGroupI(g1))

	raw[16] = (1 << 0) | (1 << 1) | (1 << 3) | (1 << 4) // clock1hz, auto, autoRunning, ready
	raw[18] = (1 << 0) | (1 << 1)                      // inAck, inActive
	raw[19] = (1 << 3)                                 // inCraneLoading
	raw[20] = (1 << 3)                                 // craneProductPresent
	binary.BigEndian.PutUint32(raw[22:26], uint32(12500))
	binary.BigEndian.PutUint32(raw[26:30], uint32(3400))
	binary.BigEndian.PutUint16(raw[30:32], 12)
	binary.BigEndian.PutUint16(raw[32:34], 6)
	binary.BigEndian.PutUint16(raw[290:292], 1<<12) // error_w3 bit 12 -> Error_45

	s, err := DecodeDB999(raw)
	if err != nil {
		t.Fatal(err)
	}
	if s.GroupI != g1 {
		t.Fatalf("GroupI mismatch: got %+v want %+v", s.GroupI, g1)
	}
	if !s.Clock1Hz || !s.AutoMode || !s.AutoRunning || !s.GantryReady || !s.StorageInAck || !s.StorageInActive || !s.Loading || !s.CraneProductPresent {
		t.Fatalf("GroupII flags wrong: %+v", s)
	}
	if s.PositionGantryMM != 12500 || s.PositionLifterMM != 3400 || s.NumberRow != 12 || s.NumberLevel != 6 {
		t.Fatalf("positions/bounds wrong: %+v", s)
	}
	if got := s.FirstErrorCode(); got != "Error_45" {
		t.Fatalf("FirstErrorCode = %q, want Error_45", got)
	}
	if got := s.JobState(); got != "LOADING" {
		t.Fatalf("JobState = %q, want LOADING", got)
	}
	if !s.Busy() {
		t.Fatal("expected Busy=true")
	}
}

func TestFirstErrorCodeNumbering(t *testing.T) {
	tests := []struct {
		words [4]uint16
		want  string
	}{
		{[4]uint16{}, ""},
		{[4]uint16{1 << 0, 0, 0, 0}, "Error_01"},
		{[4]uint16{0, 1 << 0, 0, 0}, "Error_17"},
		{[4]uint16{0, 0, 1 << 0, 0}, "Error_33"},
		{[4]uint16{0, 0, 0, 1 << 15}, "Error_64"},
	}
	for _, tc := range tests {
		s := Snapshot{ErrorWords: tc.words}
		if got := s.FirstErrorCode(); got != tc.want {
			t.Errorf("words %v: got %q want %q", tc.words, got, tc.want)
		}
	}
}
