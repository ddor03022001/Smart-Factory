package seer

import (
	"bytes"
	"errors"
	"io"
	"math"
	"testing"
)

// chunkReader delivers at most chunk bytes per Read to simulate fragmented TCP packets.
type chunkReader struct {
	data  []byte
	chunk int
}

func (c *chunkReader) Read(p []byte) (int, error) {
	if len(c.data) == 0 {
		return 0, io.EOF
	}
	n := c.chunk
	if n > len(p) {
		n = len(p)
	}
	if n > len(c.data) {
		n = len(c.data)
	}
	copy(p[:n], c.data[:n])
	c.data = c.data[n:]
	return n, nil
}

func TestFrameReaderHandlesFragmentedAndCoalescedStreams(t *testing.T) {
	f1 := EncodeFrame(ResponseID(ReqRobotStatusAll1), 1, []byte(`{"ret_code":0,"x":1.5}`))
	f2 := EncodeFrame(ResponseID(ReqStopRobot), 2, nil)
	f3 := EncodeFrame(ResponseID(ReqPureFixedPath), 3, []byte(`{"ret_code":0,"err_msg":""}`))
	combined := append(append(append([]byte(nil), f1...), f2...), f3...)

	// 1. Coalesced: all 3 frames arrive in a single TCP read buffer.
	frCoalesced := NewFrameReader(bytes.NewReader(combined), 1024)
	// 2. Fragmented: stream arrives 1 byte per Read (worst-case TCP segmentation).
	frFrag := NewFrameReader(&chunkReader{data: combined, chunk: 1}, 1024)

	want := []Frame{
		{Seq: 1, MsgType: ResponseID(ReqRobotStatusAll1), Body: []byte(`{"ret_code":0,"x":1.5}`)},
		{Seq: 2, MsgType: ResponseID(ReqStopRobot), Body: nil},
		{Seq: 3, MsgType: ResponseID(ReqPureFixedPath), Body: []byte(`{"ret_code":0,"err_msg":""}`)},
	}
	for name, fr := range map[string]*FrameReader{"coalesced": frCoalesced, "fragmented-1B": frFrag} {
		for i, w := range want {
			got, err := fr.ReadFrame()
			if err != nil {
				t.Fatalf("%s frame %d err: %v", name, i, err)
			}
			if got.Seq != w.Seq || got.MsgType != w.MsgType || string(got.Body) != string(w.Body) {
				t.Fatalf("%s frame %d = %+v, want %+v", name, i, got, w)
			}
		}
		if _, err := fr.ReadFrame(); !errors.Is(err, io.EOF) {
			t.Fatalf("%s trailing err = %v, want EOF", name, err)
		}
	}
}

func TestFrameReaderRejectsInvalidMagicAndOversizeBody(t *testing.T) {
	badMagic := EncodeFrame(11100, 1, []byte(`{}`))
	badMagic[0] = 0xAA
	if _, err := NewFrameReader(bytes.NewReader(badMagic), 1024).ReadFrame(); !errors.Is(err, ErrInvalidMagic) {
		t.Fatalf("bad magic err = %v, want ErrInvalidMagic", err)
	}

	// Header advertises 2048 bytes against a 64-byte limit -> rejected BEFORE allocating/reading body.
	big := EncodeFrame(11100, 1, make([]byte, 2048))
	if _, err := NewFrameReader(bytes.NewReader(big[:HeaderLength]), 64).ReadFrame(); !errors.Is(err, ErrBodyTooLarge) {
		t.Fatalf("oversize err = %v, want ErrBodyTooLarge", err)
	}
}

func TestUnitConversionsAndAlarmExtraction(t *testing.T) {
	if got := MetersToMM(1.234); math.Abs(got-1234.0) > 1e-6 {
		t.Fatalf("MetersToMM = %v", got)
	}
	if got := RadToDeg(math.Pi / 2); math.Abs(got-90.0) > 1e-6 {
		t.Fatalf("RadToDeg = %v", got)
	}
	if BatteryToPercent(0.856) != 86 || BatteryToPercent(-0.1) != 0 || BatteryToPercent(1.5) != 100 {
		t.Fatalf("BatteryToPercent mismatch")
	}

	st := StatusAll1{
		Errors: []map[string]any{{"52900": float64(1700000000), "desc": "motor fault", "times": float64(1)}},
	}
	if code := st.FirstAlarmCode(); code != "52900" {
		t.Fatalf("FirstAlarmCode = %q, want 52900", code)
	}
}
