package protocol

import (
	"bytes"
	"errors"
	"testing"
)

func TestEncodeDecodeFrameRoundTrip(t *testing.T) {
	var buf bytes.Buffer
	payload1 := []byte(`{"source_id":"SELF_POSITION","id":"LM10"}`)
	if err := WriteFrame(&buf, ReqPureFixedPath, 42, payload1); err != nil {
		t.Fatalf("WriteFrame 1 failed: %v", err)
	}
	if err := WriteFrame(&buf, ReqLocation, 43, nil); err != nil {
		t.Fatalf("WriteFrame 2 failed: %v", err)
	}

	f1, err := ReadFrame(&buf)
	if err != nil {
		t.Fatalf("ReadFrame 1 failed: %v", err)
	}
	if f1.MsgType != ReqPureFixedPath || f1.Seq != 42 || !bytes.Equal(f1.Body, payload1) {
		t.Fatalf("unexpected frame 1: %+v", f1)
	}

	f2, err := ReadFrame(&buf)
	if err != nil {
		t.Fatalf("ReadFrame 2 failed: %v", err)
	}
	if f2.MsgType != ReqLocation || f2.Seq != 43 || len(f2.Body) != 0 {
		t.Fatalf("unexpected frame 2: %+v", f2)
	}
}

func TestReadFrameInvalidMagic(t *testing.T) {
	bad := make([]byte, HeaderLength)
	bad[0] = 0xFF
	bad[1] = 0x00
	_, err := ReadFrame(bytes.NewReader(bad))
	if !errors.Is(err, ErrInvalidMagic) {
		t.Fatalf("expected ErrInvalidMagic, got %v", err)
	}
}
