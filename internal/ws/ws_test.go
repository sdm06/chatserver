package ws

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

type testConn struct {
	in     *bytes.Reader
	out    bytes.Buffer
	closed bool
}

func newTestConn(input []byte, maxMessage int) (*Conn, *testConn) {
	tc := &testConn{in: bytes.NewReader(input)}
	c := &Conn{
		conn:         tc,
		br:           bufio.NewReader(tc),
		maxMessage:   maxMessage,
		writeTimeout: time.Second,
		done:         make(chan struct{}),
	}
	return c, tc
}

func (c *testConn) Read(p []byte) (int, error)       { return c.in.Read(p) }
func (c *testConn) Write(p []byte) (int, error)      { return c.out.Write(p) }
func (c *testConn) Close() error                     { c.closed = true; return nil }
func (c *testConn) LocalAddr() net.Addr              { return testAddr("local") }
func (c *testConn) RemoteAddr() net.Addr             { return testAddr("remote") }
func (c *testConn) SetDeadline(time.Time) error      { return nil }
func (c *testConn) SetReadDeadline(time.Time) error  { return nil }
func (c *testConn) SetWriteDeadline(time.Time) error { return nil }

type testAddr string

func (a testAddr) Network() string { return "test" }
func (a testAddr) String() string  { return string(a) }

func clientFrame(fin bool, opcode byte, payload []byte) []byte {
	return encodeFrame(fin, opcode, payload, true)
}

func encodeFrame(fin bool, opcode byte, payload []byte, masked bool) []byte {
	b0 := opcode
	if fin {
		b0 |= 0x80
	}
	b1 := byte(len(payload))
	if masked {
		b1 |= 0x80
	}

	var head []byte
	head = append(head, b0, b1)
	switch {
	case len(payload) < 126:
		// Already in b1.
	case len(payload) <= 65535:
		head[1] = 126
		if masked {
			head[1] |= 0x80
		}
		var ext [2]byte
		binary.BigEndian.PutUint16(ext[:], uint16(len(payload)))
		head = append(head, ext[:]...)
	default:
		head[1] = 127
		if masked {
			head[1] |= 0x80
		}
		var ext [8]byte
		binary.BigEndian.PutUint64(ext[:], uint64(len(payload)))
		head = append(head, ext[:]...)
	}

	body := append([]byte(nil), payload...)
	if masked {
		mask := [4]byte{0x37, 0xfa, 0x21, 0x3d}
		head = append(head, mask[:]...)
		for i := range body {
			body[i] ^= mask[i%4]
		}
	}
	return append(head, body...)
}

func decodeServerFrame(t *testing.T, b []byte) (byte, []byte) {
	t.Helper()
	if len(b) < 2 {
		t.Fatalf("short frame: %x", b)
	}
	opcode := b[0] & 0x0f
	if b[0]&0x80 == 0 {
		t.Fatal("server frame did not set FIN")
	}
	if b[1]&0x80 != 0 {
		t.Fatal("server frame was masked")
	}
	length := int(b[1] & 0x7f)
	offset := 2
	switch length {
	case 126:
		length = int(binary.BigEndian.Uint16(b[offset:]))
		offset += 2
	case 127:
		length = int(binary.BigEndian.Uint64(b[offset:]))
		offset += 8
	}
	if len(b) < offset+length {
		t.Fatalf("truncated frame: %x", b)
	}
	return opcode, b[offset : offset+length]
}

func TestAcceptKey(t *testing.T) {
	// Example from RFC 6455 section 1.3.
	got := acceptKey("dGhlIHNhbXBsZSBub25jZQ==")
	want := "s3pPLMBiTxaQ9kYGzzhZRbK+xOo="
	if got != want {
		t.Fatalf("acceptKey = %q, want %q", got, want)
	}
}

func TestOriginAllowed(t *testing.T) {
	req := &http.Request{Host: "localhost:8080", Header: make(http.Header)}
	req.Header.Set("Origin", "http://localhost:8080")
	if !originAllowed(req, nil) {
		t.Fatal("same-origin should be allowed")
	}
	req.Header.Set("Origin", "http://evil.example")
	if originAllowed(req, nil) {
		t.Fatal("cross-origin should be rejected by default")
	}
	if !originAllowed(req, []string{"http://evil.example"}) {
		t.Fatal("configured origin should be allowed")
	}
	req.Header.Del("Origin")
	if !originAllowed(req, nil) {
		t.Fatal("missing Origin should be allowed")
	}
}

func handshakeRequest() *http.Request {
	req := httptest.NewRequest(http.MethodGet, "/ws", nil)
	req.Host = "localhost:8080"
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", "websocket")
	req.Header.Set("Sec-WebSocket-Version", "13")
	req.Header.Set("Sec-WebSocket-Key", "dGhlIHNhbXBsZSBub25jZQ==")
	return req
}

func TestUpgradeRejectsBadVersion(t *testing.T) {
	req := handshakeRequest()
	req.Header.Set("Sec-WebSocket-Version", "12")
	rec := httptest.NewRecorder()
	if _, err := Upgrade(rec, req, Options{}); err == nil {
		t.Fatal("expected error")
	}
	if rec.Code != http.StatusUpgradeRequired {
		t.Fatalf("status = %d", rec.Code)
	}
	if got := rec.Header().Get("Sec-WebSocket-Version"); got != "13" {
		t.Fatalf("version header = %q", got)
	}
}

func TestUpgradeRejectsBadOrigin(t *testing.T) {
	req := handshakeRequest()
	req.Header.Set("Origin", "http://evil.example")
	rec := httptest.NewRecorder()
	if _, err := Upgrade(rec, req, Options{}); err == nil {
		t.Fatal("expected error")
	}
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d", rec.Code)
	}
}

func TestUpgradeRejectsBadKey(t *testing.T) {
	req := handshakeRequest()
	req.Header.Set("Sec-WebSocket-Key", "not-base64")
	rec := httptest.NewRecorder()
	if _, err := Upgrade(rec, req, Options{}); err == nil {
		t.Fatal("expected error")
	}
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d", rec.Code)
	}
}

func TestReadMaskedText(t *testing.T) {
	c, _ := newTestConn(clientFrame(true, opText, []byte("hello")), 4096)
	buf := make([]byte, 32)
	n, err := c.Read(buf)
	if err != nil {
		t.Fatal(err)
	}
	if got := string(buf[:n]); got != "hello\n" {
		t.Fatalf("read = %q", got)
	}
}

func TestReadFragmentedText(t *testing.T) {
	input := append(clientFrame(false, opText, []byte("he")), clientFrame(true, opContinuation, []byte("llo"))...)
	c, _ := newTestConn(input, 4096)
	buf := make([]byte, 32)
	n, err := c.Read(buf)
	if err != nil {
		t.Fatal(err)
	}
	if got := string(buf[:n]); got != "hello\n" {
		t.Fatalf("read = %q", got)
	}
}

func TestPingGetsPong(t *testing.T) {
	c, tc := newTestConn(clientFrame(true, opPing, []byte("x")), 4096)
	// The ping is consumed, the pong is written, then the reader hits EOF after
	// looking for a data message.
	_, _ = c.Read(make([]byte, 8))
	opcode, payload := decodeServerFrame(t, tc.out.Bytes())
	if opcode != opPong || string(payload) != "x" {
		t.Fatalf("opcode=%d payload=%q", opcode, payload)
	}
}

func TestRejectsUnmaskedFrame(t *testing.T) {
	input := encodeFrame(true, opText, []byte("hello"), false)
	c, tc := newTestConn(input, 4096)
	_, err := c.Read(make([]byte, 8))
	if err == nil {
		t.Fatal("expected error")
	}
	opcode, payload := decodeServerFrame(t, tc.out.Bytes())
	if opcode != opClose {
		t.Fatalf("opcode = %d, want close", opcode)
	}
	if code := binary.BigEndian.Uint16(payload[:2]); code != 1002 {
		t.Fatalf("close code = %d", code)
	}
}

func TestRejectsOversizedMessage(t *testing.T) {
	c, tc := newTestConn(clientFrame(true, opText, []byte("toolong")), 4)
	_, err := c.Read(make([]byte, 8))
	if err == nil {
		t.Fatal("expected error")
	}
	opcode, payload := decodeServerFrame(t, tc.out.Bytes())
	if opcode != opClose {
		t.Fatalf("opcode = %d, want close", opcode)
	}
	if code := binary.BigEndian.Uint16(payload[:2]); code != 1009 {
		t.Fatalf("close code = %d", code)
	}
}

func TestRejectsInvalidUTF8(t *testing.T) {
	c, tc := newTestConn(clientFrame(true, opText, []byte{0xff}), 4096)
	_, err := c.Read(make([]byte, 8))
	if err == nil {
		t.Fatal("expected error")
	}
	opcode, payload := decodeServerFrame(t, tc.out.Bytes())
	if opcode != opClose {
		t.Fatalf("opcode = %d, want close", opcode)
	}
	if code := binary.BigEndian.Uint16(payload[:2]); code != 1007 {
		t.Fatalf("close code = %d", code)
	}
}

func TestWriteTextFrame(t *testing.T) {
	c, tc := newTestConn(nil, 4096)
	n, err := c.Write([]byte("hi\n"))
	if err != nil {
		t.Fatal(err)
	}
	if n != 3 {
		t.Fatalf("n = %d", n)
	}
	opcode, payload := decodeServerFrame(t, tc.out.Bytes())
	if opcode != opText || string(payload) != "hi" {
		t.Fatalf("opcode=%d payload=%q", opcode, payload)
	}
}

func TestCloseHandshake(t *testing.T) {
	c, tc := newTestConn(clientFrame(true, opClose, []byte{0x03, 0xe8}), 4096)
	_, err := c.Read(make([]byte, 8))
	if !errors.Is(err, io.EOF) {
		t.Fatalf("err = %v, want EOF", err)
	}
	opcode, payload := decodeServerFrame(t, tc.out.Bytes())
	if opcode != opClose || binary.BigEndian.Uint16(payload[:2]) != 1000 {
		t.Fatalf("close reply = %x", tc.out.Bytes())
	}
}
