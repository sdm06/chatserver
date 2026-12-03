package server

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"example.com/chatserver/internal/config"
	"example.com/chatserver/internal/hub"
)

type wsMessage struct {
	Type string `json:"type"`
	Kind string `json:"kind"`
	Room string `json:"room"`
	Nick string `json:"nick"`
	Text string `json:"text"`
}

func startWebSocketServer(t *testing.T, cfg config.Config) *httptest.Server {
	t.Helper()
	h := hub.New(cfg.HistorySize)
	ctx, cancel := context.WithCancel(context.Background())
	go h.Run(ctx)

	srv := New(cfg, h, slog.New(slog.NewTextHandler(io.Discard, nil)))
	ts := httptest.NewServer(http.HandlerFunc(srv.WebSocket))
	t.Cleanup(func() {
		shCtx, shCancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer shCancel()
		_ = srv.Shutdown(shCtx)
		cancel()
		ts.Close()
	})
	return ts
}

func dialWebSocket(t *testing.T, ts *httptest.Server) (net.Conn, *bufio.Reader) {
	t.Helper()
	u, err := url.Parse(ts.URL)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := net.Dial("tcp", u.Host)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	conn.SetDeadline(time.Now().Add(5 * time.Second))

	key := "dGhlIHNhbXBsZSBub25jZQ=="
	fmt.Fprintf(conn, "GET /ws HTTP/1.1\r\nHost: %s\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Version: 13\r\nSec-WebSocket-Key: %s\r\n\r\n", u.Host, key)

	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodGet})
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	if got := resp.Header.Get("Sec-WebSocket-Accept"); got != "s3pPLMBiTxaQ9kYGzzhZRbK+xOo=" {
		t.Fatalf("accept = %q", got)
	}
	return conn, br
}

func writeWSCommand(t *testing.T, conn net.Conn, text string) {
	t.Helper()
	payload := []byte(text)
	mask := [4]byte{0x37, 0xfa, 0x21, 0x3d}
	frame := []byte{0x81, 0x80 | byte(len(payload))}
	frame = append(frame, mask[:]...)
	for i, b := range payload {
		frame = append(frame, b^mask[i%4])
	}
	if _, err := conn.Write(frame); err != nil {
		t.Fatal(err)
	}
}

func readWSFrame(t *testing.T, br *bufio.Reader) (byte, []byte) {
	t.Helper()
	var head [2]byte
	if _, err := io.ReadFull(br, head[:]); err != nil {
		t.Fatal(err)
	}
	opcode := head[0] & 0x0f
	if head[0]&0x80 == 0 {
		t.Fatal("server frame did not set FIN")
	}
	if head[1]&0x80 != 0 {
		t.Fatal("server frame was masked")
	}
	length := int(head[1] & 0x7f)
	switch length {
	case 126:
		var ext [2]byte
		if _, err := io.ReadFull(br, ext[:]); err != nil {
			t.Fatal(err)
		}
		length = int(binary.BigEndian.Uint16(ext[:]))
	case 127:
		var ext [8]byte
		if _, err := io.ReadFull(br, ext[:]); err != nil {
			t.Fatal(err)
		}
		length = int(binary.BigEndian.Uint64(ext[:]))
	}
	payload := make([]byte, length)
	if _, err := io.ReadFull(br, payload); err != nil {
		t.Fatal(err)
	}
	return opcode, payload
}

func readWSMessage(t *testing.T, br *bufio.Reader) wsMessage {
	t.Helper()
	opcode, payload := readWSFrame(t, br)
	if opcode != 0x1 {
		t.Fatalf("opcode = %d, want text", opcode)
	}
	var msg wsMessage
	if err := json.Unmarshal(payload, &msg); err != nil {
		t.Fatalf("invalid JSON %q: %v", payload, err)
	}
	return msg
}

func expectWSStatus(t *testing.T, br *bufio.Reader, sub string) {
	t.Helper()
	for i := 0; i < 10; i++ {
		msg := readWSMessage(t, br)
		if msg.Type == "status" {
			if strings.Contains(msg.Text, sub) {
				return
			}
			continue
		}
		if msg.Type == "event" && strings.Contains(msg.Kind, sub) {
			return
		}
	}
	t.Fatalf("did not see status %q", sub)
}

func expectWSEvent(t *testing.T, br *bufio.Reader, kind, text string) {
	t.Helper()
	for i := 0; i < 10; i++ {
		msg := readWSMessage(t, br)
		if msg.Type == "event" && msg.Kind == kind && strings.Contains(msg.Text, text) {
			return
		}
	}
	t.Fatalf("did not see event kind=%q text=%q", kind, text)
}

func TestWebSocketChat(t *testing.T) {
	cfg := testConfig()
	cfg.AuthToken = "secret"
	ts := startWebSocketServer(t, cfg)
	conn, br := dialWebSocket(t, ts)

	writeWSCommand(t, conn, "AUTH secret")
	expectWSStatus(t, br, "authenticated")

	writeWSCommand(t, conn, "NICK alice")
	expectWSStatus(t, br, "nick set to alice")
	expectWSEvent(t, br, "join", "")

	writeWSCommand(t, conn, "MSG hello over websocket")
	expectWSEvent(t, br, "message", "hello over websocket")
}

func TestWebSocketBadAuth(t *testing.T) {
	cfg := testConfig()
	cfg.AuthToken = "secret"
	ts := startWebSocketServer(t, cfg)
	conn, br := dialWebSocket(t, ts)

	writeWSCommand(t, conn, "AUTH nope")
	expectWSStatus(t, br, "invalid token")
}
