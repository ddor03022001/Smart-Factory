package protocol

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

const (
	HeaderLength = 16
	MagicByte    = 0x5A
	VersionByte  = 0x01
	MaxBodySize  = 64 * 1024 * 1024 // 64 MiB (supports large .smap uploads)
)

var (
	ErrInvalidMagic = errors.New("invalid magic header (expected 0x5A 0x01)")
	ErrBodyTooLarge = errors.New("frame body length exceeds max limit")
)

// Frame represents a single SEER/RBK TCP binary message.
type Frame struct {
	Seq     uint16
	MsgType uint16
	Body    []byte
}

// EncodeFrame serializes a Frame into a 16-byte header + raw body payload.
func EncodeFrame(msgType uint16, seq uint16, body []byte) []byte {
	buf := make([]byte, HeaderLength+len(body))
	buf[0] = MagicByte
	buf[1] = VersionByte
	binary.BigEndian.PutUint16(buf[2:4], seq)
	binary.BigEndian.PutUint32(buf[4:8], uint32(len(body)))
	binary.BigEndian.PutUint16(buf[8:10], msgType)
	// buf[10:16] remain zero (reserved)
	if len(body) > 0 {
		copy(buf[HeaderLength:], body)
	}
	return buf
}

// WriteFrame writes a binary frame atomically to w.
func WriteFrame(w io.Writer, msgType uint16, seq uint16, body []byte) error {
	raw := EncodeFrame(msgType, seq, body)
	_, err := w.Write(raw)
	return err
}

// ReadFrame reads a complete binary frame from r.
func ReadFrame(r io.Reader) (*Frame, error) {
	var header [HeaderLength]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return nil, err
	}
	if header[0] != MagicByte || header[1] != VersionByte {
		return nil, fmt.Errorf("%w: got 0x%02X 0x%02X", ErrInvalidMagic, header[0], header[1])
	}

	seq := binary.BigEndian.Uint16(header[2:4])
	bodyLen := binary.BigEndian.Uint32(header[4:8])
	msgType := binary.BigEndian.Uint16(header[8:10])

	if bodyLen > MaxBodySize {
		return nil, fmt.Errorf("%w: %d bytes", ErrBodyTooLarge, bodyLen)
	}

	var body []byte
	if bodyLen > 0 {
		body = make([]byte, bodyLen)
		if _, err := io.ReadFull(r, body); err != nil {
			return nil, err
		}
	}

	return &Frame{
		Seq:     seq,
		MsgType: msgType,
		Body:    body,
	}, nil
}
