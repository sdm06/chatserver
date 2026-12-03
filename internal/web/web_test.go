package web

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"example.com/chatserver/internal/config"
	"example.com/chatserver/internal/hub"
)

func newTestServer(t *testing.T) *httptest.Server {
	t.Helper()
	h := hub.New(4)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go h.Run(ctx)

	s := New(h, config.Config{}, slog.New(slog.NewTextHandler(io.Discard, nil)), nil)
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(ts.Close)
	return ts
}

func getBody(t *testing.T, url string) (int, string) {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, string(body)
}

func TestHealth(t *testing.T) {
	ts := newTestServer(t)
	status, body := getBody(t, ts.URL+"/healthz")
	if status != http.StatusOK || !strings.Contains(body, "ok") {
		t.Fatalf("status=%d body=%q", status, body)
	}
}

func TestMetrics(t *testing.T) {
	ts := newTestServer(t)
	status, body := getBody(t, ts.URL+"/metrics")
	if status != http.StatusOK || !strings.Contains(body, "chatserver_clients") {
		t.Fatalf("status=%d body=%q", status, body)
	}
}

func TestDashboard(t *testing.T) {
	ts := newTestServer(t)
	status, body := getBody(t, ts.URL+"/")
	if status != http.StatusOK || !strings.Contains(body, "WebSocket") || !strings.Contains(body, "EventSource") {
		t.Fatalf("status=%d body=%q", status, body)
	}
}

func TestSSEStillStreams(t *testing.T) {
	h := hub.New(4)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go h.Run(ctx)

	s := New(h, config.Config{}, slog.New(slog.NewTextHandler(io.Discard, nil)), nil)
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(ts.Close)

	client := &http.Client{Timeout: 2 * time.Second}
	resp, err := client.Get(ts.URL + "/events")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })

	h.Broadcast(hub.Event{
		Time: time.Now(),
		Kind: "message",
		Room: "lobby",
		Nick: "alice",
		Text: "sse still works",
	})

	br := bufio.NewReader(resp.Body)
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		var e hub.Event
		if err := json.Unmarshal([]byte(strings.TrimSpace(strings.TrimPrefix(line, "data: "))), &e); err != nil {
			t.Fatal(err)
		}
		if e.Text != "sse still works" {
			t.Fatalf("event = %+v", e)
		}
		return
	}
}
