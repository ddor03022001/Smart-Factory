package s7adapter

import (
	"encoding/binary"
	"io"
	"net"

	"github.com/otfabric/go-cotp"
)

// cotpCompatListener wraps accepted connections so the COTP Connection Confirm (CC)
// echoes Calling/Called TSAP selectors, matching Siemens S7 PLCs and strict clients like robinson/gos7.
type cotpCompatListener struct {
	net.Listener
}

func (l *cotpCompatListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return &cotpCompatConn{Conn: c}, nil
}

type cotpCompatConn struct {
	net.Conn
	rxBuf              []byte
	handshakeReadDone  bool
	handshakeWriteDone bool
	callingSel         []byte
	calledSel          []byte
}

func (c *cotpCompatConn) Read(p []byte) (int, error) {
	if c.handshakeReadDone {
		return c.Conn.Read(p)
	}
	if c.rxBuf == nil {
		var hdr [4]byte
		if _, err := io.ReadFull(c.Conn, hdr[:]); err != nil {
			return 0, err
		}
		total := int(binary.BigEndian.Uint16(hdr[2:4]))
		if hdr[0] != 0x03 || hdr[1] != 0x00 || total < 7 || total > 4096 {
			c.rxBuf = hdr[:]
		} else {
			body := make([]byte, total-4)
			if _, err := io.ReadFull(c.Conn, body); err != nil {
				return 0, err
			}
			if dec, err := cotp.Decode(body); err == nil && dec.Type == cotp.TypeCR && dec.CR != nil {
				c.callingSel = append([]byte(nil), dec.CR.CallingSelector...)
				c.calledSel = append([]byte(nil), dec.CR.CalledSelector...)
			}
			c.rxBuf = append(hdr[:], body...)
		}
	}

	n := copy(p, c.rxBuf)
	c.rxBuf = c.rxBuf[n:]
	if len(c.rxBuf) == 0 {
		c.rxBuf = nil
		c.handshakeReadDone = true
	}
	return n, nil
}

func (c *cotpCompatConn) Write(p []byte) (int, error) {
	if c.handshakeWriteDone {
		return c.Conn.Write(p)
	}
	c.handshakeWriteDone = true

	if len(p) >= 11 && p[0] == 0x03 && p[1] == 0x00 && (p[5]&0xF0) == 0xD0 &&
		(len(c.callingSel) > 0 || len(c.calledSel) > 0) {
		cc, err := cotp.DecodeCC(p[4:])
		if err == nil {
			if len(cc.CallingSelector) == 0 {
				cc.CallingSelector = c.callingSel
			}
			if len(cc.CalledSelector) == 0 {
				cc.CalledSelector = c.calledSel
			}
			if body, err := cc.MarshalBinary(); err == nil {
				frame := make([]byte, 4+len(body))
				frame[0] = 0x03
				frame[1] = 0x00
				binary.BigEndian.PutUint16(frame[2:4], uint16(len(frame)))
				copy(frame[4:], body)
				if err := writeFull(c.Conn, frame); err != nil {
					return 0, err
				}
				return len(p), nil
			}
		}
	}
	return c.Conn.Write(p)
}

func writeFull(w io.Writer, data []byte) error {
	for len(data) > 0 {
		n, err := w.Write(data)
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrShortWrite
		}
		data = data[n:]
	}
	return nil
}
