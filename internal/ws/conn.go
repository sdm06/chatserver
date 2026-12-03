package ws

import (
	"bufio"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	opContinuation byte = 0x0
	opText         byte = 0x1
	opBinary       byte = 0x2
	opClose        byte = 0x8
	opPing         byte = 0x9
	opPong         byte = 0xA
)

// Conn is a WebSocket connection. It implements net.Conn, with one twist:
// Read returns a whole text message followed by a newline, so the existing
// line-based chat protocol works unchanged.
type Conn struct {
	conn         net.Conn
	br           *bufio.Reader
	maxMessage   int
	writeTimeout time.Duration

	writeMu   sync.Mutex
	closeOnce sync.Once
	done      chan struct{}

	pending    []byte
	readErr    error
	fragmented []byte
	inFragment bool
}

// Read returns the next chat line from the peer. A text message without a
// trailing newline gets one appended.
func (c *Conn) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	for len(c.pending) == 0 {
		if c.readErr != nil {
			return 0, c.readErr
		}
		msg, err := c.readMessage()
		if err != nil {
			c.readErr = err
			return 0, err
		}
		if len(msg) == 0 || msg[len(msg)-1] != '\n' {
			msg = append(msg, '\n')
		}
		c.pending = msg
	}
	n := copy(p, c.pending)
	c.pending = c.pending[n:]
	return n, nil
}

// Write sends one text frame. A trailing newline from the line-oriented chat
// layer is stripped: WebSocket messages already have boundaries.
func (c *Conn) Write(p []byte) (int, error) {
	payload := p
	if len(payload) > 0 && payload[len(payload)-1] == '\n' {
		payload = payload[:len(payload)-1]
		if len(payload) > 0 && payload[len(payload)-1] == '\r' {
			payload = payload[:len(payload)-1]
		}
	}

	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if err := c.writeFrameLocked(opText, payload); err != nil {
		return 0, err
	}
	return len(p), nil
}

type frame struct {
	fin     bool
	opcode  byte
	payload []byte
}

func (c *Conn) readMessage() ([]byte, error) {
	for {
		f, err := c.readFrame()
		if err != nil {
			return nil, err
		}
		switch f.opcode {
		case opPing:
			if err := c.writeControl(opPong, f.payload); err != nil {
				return nil, err
			}
		case opPong:
			// Keepalive acknowledgement; nothing else to do.
		case opClose:
			if len(f.payload) == 1 {
				return nil, c.fail(1002, "invalid close frame")
			}
			code := uint16(1000)
			if len(f.payload) >= 2 {
				code = binary.BigEndian.Uint16(f.payload[:2])
			}
			c.closeWith(closePayload(code, ""))
			return nil, io.EOF
		case opText:
			if c.inFragment {
				return nil, c.fail(1002, "new message during fragmented message")
			}
			if !f.fin {
				c.inFragment = true
				c.fragmented = append(c.fragmented[:0], f.payload...)
				continue
			}
			if !utf8.Valid(f.payload) {
				return nil, c.fail(1007, "invalid utf-8")
			}
			return f.payload, nil
		case opBinary:
			return nil, c.fail(1003, "binary messages are not supported")
		case opContinuation:
			if !c.inFragment {
				return nil, c.fail(1002, "unexpected continuation frame")
			}
			if len(c.fragmented)+len(f.payload) > c.maxMessage {
				return nil, c.fail(1009, "message too large")
			}
			c.fragmented = append(c.fragmented, f.payload...)
			if !f.fin {
				continue
			}
			msg := c.fragmented
			c.fragmented = nil
			c.inFragment = false
			if !utf8.Valid(msg) {
				return nil, c.fail(1007, "invalid utf-8")
			}
			return msg, nil
		default:
			return nil, c.fail(1002, "unknown opcode")
		}
	}
}

func (c *Conn) readFrame() (frame, error) {
	var head [2]byte
	if _, err := io.ReadFull(c.br, head[:]); err != nil {
		return frame{}, err
	}

	fin := head[0]&0x80 != 0
	if head[0]&0x70 != 0 {
		return frame{}, c.fail(1002, "reserved bits set")
	}
	opcode := head[0] & 0x0f
	if head[1]&0x80 == 0 {
		return frame{}, c.fail(1002, "client frames must be masked")
	}

	length := uint64(head[1] & 0x7f)
	switch length {
	case 126:
		var ext [2]byte
		if _, err := io.ReadFull(c.br, ext[:]); err != nil {
			return frame{}, err
		}
		length = uint64(binary.BigEndian.Uint16(ext[:]))
	case 127:
		var ext [8]byte
		if _, err := io.ReadFull(c.br, ext[:]); err != nil {
			return frame{}, err
		}
		if ext[0]&0x80 != 0 {
			return frame{}, c.fail(1002, "invalid frame length")
		}
		length = binary.BigEndian.Uint64(ext[:])
	}

	if opcode >= 0x8 && (!fin || length > 125) {
		return frame{}, c.fail(1002, "invalid control frame")
	}
	if length > uint64(c.maxMessage) {
		return frame{}, c.fail(1009, "message too large")
	}

	var mask [4]byte
	if _, err := io.ReadFull(c.br, mask[:]); err != nil {
		return frame{}, err
	}
	payload := make([]byte, int(length))
	if _, err := io.ReadFull(c.br, payload); err != nil {
		return frame{}, err
	}
	for i := range payload {
		payload[i] ^= mask[i%4]
	}
	return frame{fin: fin, opcode: opcode, payload: payload}, nil
}

func (c *Conn) writeControl(opcode byte, payload []byte) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	c.conn.SetWriteDeadline(time.Now().Add(c.writeTimeout))
	return c.writeFrameLocked(opcode, payload)
}

func (c *Conn) writeFrameLocked(opcode byte, payload []byte) error {
	var header [10]byte
	header[0] = 0x80 | opcode // FIN set, server frames are unmasked
	offset := 2
	n := len(payload)
	switch {
	case n < 126:
		header[1] = byte(n)
	case n <= 65535:
		header[1] = 126
		binary.BigEndian.PutUint16(header[2:], uint16(n))
		offset = 4
	default:
		header[1] = 127
		binary.BigEndian.PutUint64(header[2:], uint64(n))
		offset = 10
	}
	if _, err := c.conn.Write(header[:offset]); err != nil {
		return err
	}
	if n > 0 {
		if _, err := c.conn.Write(payload); err != nil {
			return err
		}
	}
	return nil
}

func (c *Conn) pingLoop(interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-c.done:
			return
		case <-ticker.C:
			if err := c.writeControl(opPing, nil); err != nil {
				c.closeWith(nil)
				return
			}
		}
	}
}

func (c *Conn) fail(code uint16, reason string) error {
	c.closeWith(closePayload(code, reason))
	return fmt.Errorf("ws: %s", reason)
}

func (c *Conn) closeWith(payload []byte) {
	c.closeOnce.Do(func() {
		close(c.done)
		if payload != nil && c.writeMu.TryLock() {
			c.conn.SetWriteDeadline(time.Now().Add(c.writeTimeout))
			_ = c.writeFrameLocked(opClose, payload)
			c.writeMu.Unlock()
		}
		c.conn.Close()
	})
}

func closePayload(code uint16, reason string) []byte {
	if len(reason) > 123 {
		reason = reason[:123]
	}
	b := make([]byte, 2+len(reason))
	binary.BigEndian.PutUint16(b, code)
	copy(b[2:], reason)
	return b
}

// Close performs a best-effort close handshake and closes the socket.
func (c *Conn) Close() error {
	c.closeWith(closePayload(1000, ""))
	return nil
}

func (c *Conn) LocalAddr() net.Addr                { return c.conn.LocalAddr() }
func (c *Conn) RemoteAddr() net.Addr               { return c.conn.RemoteAddr() }
func (c *Conn) SetDeadline(t time.Time) error      { return c.conn.SetDeadline(t) }
func (c *Conn) SetReadDeadline(t time.Time) error  { return c.conn.SetReadDeadline(t) }
func (c *Conn) SetWriteDeadline(t time.Time) error { return c.conn.SetWriteDeadline(t) }
