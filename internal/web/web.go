package web

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/pprof"
	"time"

	"example.com/chatserver/internal/config"
	"example.com/chatserver/internal/hub"
)

// Server exposes the HTTP side of the chat server: health, metrics, a live
// dashboard, and a WebSocket transport.
type Server struct {
	hub       *hub.Hub
	cfg       config.Config
	log       *slog.Logger
	wsHandler http.HandlerFunc
}

// New creates the web server. wsHandler serves /ws; it is usually
// server.Server.WebSocket.
func New(h *hub.Hub, cfg config.Config, log *slog.Logger, wsHandler http.HandlerFunc) *Server {
	return &Server{hub: h, cfg: cfg, log: log, wsHandler: wsHandler}
}

// Handler returns the HTTP routes.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", s.health)
	mux.HandleFunc("/metrics", s.metrics)
	mux.HandleFunc("/events", s.events)
	if s.wsHandler != nil {
		mux.HandleFunc("/ws", s.wsHandler)
	} else {
		mux.HandleFunc("/ws", func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "websocket transport not configured", http.StatusNotImplemented)
		})
	}
	mux.HandleFunc("/", s.dashboard)
	if s.cfg.Dev {
		mux.HandleFunc("/debug/pprof/", pprof.Index)
		mux.HandleFunc("/debug/pprof/cmdline", pprof.Cmdline)
		mux.HandleFunc("/debug/pprof/profile", pprof.Profile)
		mux.HandleFunc("/debug/pprof/symbol", pprof.Symbol)
		mux.HandleFunc("/debug/pprof/trace", pprof.Trace)
	}
	return mux
}

func (s *Server) health(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	fmt.Fprintln(w, "ok")
}

func (s *Server) metrics(w http.ResponseWriter, _ *http.Request) {
	st := s.hub.Stats()
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	fmt.Fprintf(w, "# HELP chatserver_clients Current connected clients.\n")
	fmt.Fprintf(w, "# TYPE chatserver_clients gauge\n")
	fmt.Fprintf(w, "chatserver_clients %d\n", st.Clients)
	fmt.Fprintf(w, "# HELP chatserver_rooms Current number of rooms.\n")
	fmt.Fprintf(w, "# TYPE chatserver_rooms gauge\n")
	fmt.Fprintf(w, "chatserver_rooms %d\n", st.Rooms)
	fmt.Fprintf(w, "# TYPE chatserver_messages_total counter\n")
	fmt.Fprintf(w, "chatserver_messages_total %d\n", st.Messages)
	fmt.Fprintf(w, "# TYPE chatserver_bytes_total counter\n")
	fmt.Fprintf(w, "chatserver_bytes_total %d\n", st.Bytes)
}

func (s *Server) events(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	ch, ok := s.hub.Subscribe()
	if !ok {
		http.Error(w, "shutting down", http.StatusServiceUnavailable)
		return
	}
	defer s.hub.Unsubscribe(ch)

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	enc := json.NewEncoder(w)
	ping := time.NewTicker(20 * time.Second)
	defer ping.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-ping.C:
			fmt.Fprint(w, ": ping\n\n")
			flusher.Flush()
		case e, open := <-ch:
			if !open {
				return
			}
			fmt.Fprint(w, "data: ")
			if err := enc.Encode(e); err != nil {
				return
			}
			fmt.Fprint(w, "\n")
			flusher.Flush()
		}
	}
}

func (s *Server) dashboard(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	fmt.Fprint(w, dashboardHTML)
}

const dashboardHTML = `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<title>chatserver dashboard</title>
<style>
  body { font-family: ui-monospace, monospace; margin: 2rem; background: #111; color: #eee; }
  h1 { font-size: 1.1rem; }
  #status { min-height: 1.2rem; margin: .4rem 0 .9rem; color: #aaa; }
  #status.error { color: #f0a0a0; }
  #controls, #send { display: flex; flex-wrap: wrap; gap: .5rem; margin-bottom: 1rem; }
  #controls input, #send input { background: #1b1b1b; color: #eee; border: 1px solid #333; padding: .35rem .5rem; }
  #controls input#token { width: 15rem; }
  #controls input#nick { width: 9rem; }
  #controls input#room { width: 8rem; }
  #send input { flex: 1; min-width: 12rem; }
  #log { border: 1px solid #333; padding: 1rem; height: 58vh; overflow-y: auto; white-space: pre-wrap; }
  .message { color: #9ecbff; }
  .join { color: #8bd17c; }
  .leave { color: #d17c7c; }
</style>
</head>
<body>
<h1>chatserver live dashboard</h1>
<div id="status">connecting...</div>
<form id="controls">
  <input id="token" type="password" placeholder="AUTH token (if required)" autocomplete="off">
  <input id="nick" placeholder="nick">
  <input id="room" placeholder="room" value="lobby">
  <button type="submit">Connect</button>
</form>
<div id="log"></div>
<form id="send">
  <input id="text" placeholder="message" autocomplete="off">
  <button type="submit">Send</button>
</form>
<script>
const log = document.getElementById('log');
const statusLine = document.getElementById('status');
let ws = null;
let es = null;

function setStatus(text, isError) {
  statusLine.textContent = text;
  statusLine.className = isError ? 'error' : '';
}

function renderEvent(e) {
  const row = document.createElement('div');
  row.className = e.kind || '';
  const who = e.nick ? e.nick + ' ' : '';
  row.textContent = '[' + (e.room || '') + '] ' + (e.kind || 'event') + ' ' + who + (e.text || '');
  log.appendChild(row);
  log.scrollTop = log.scrollHeight;
}

function handleMessage(data) {
  let m;
  try {
    m = JSON.parse(data);
  } catch (_) {
    setStatus('bad message from server', true);
    return;
  }
  if (m.type === 'event') {
    renderEvent(m);
    return;
  }
  if (m.type === 'status') {
    setStatus(m.text, m.text.indexOf('error:') === 0);
    return;
  }
  // SSE sends a bare event object.
  renderEvent(m);
}

function startSSE() {
  if (es) return;
  es = new EventSource('/events');
  es.onmessage = function(m) { handleMessage(m.data); };
  es.onerror = function() { setStatus('SSE stream reconnecting...', true); };
}

function connect() {
  if (ws) {
    ws.onclose = null;
    ws.close();
    ws = null;
  }
  if (es) {
    es.close();
    es = null;
  }

  const protocol = location.protocol === 'https:' ? 'wss://' : 'ws://';
  setStatus('connecting...');
  let socket;
  try {
    socket = new WebSocket(protocol + location.host + '/ws');
  } catch (_) {
    setStatus('websocket unavailable; showing read-only SSE stream', true);
    startSSE();
    return;
  }
  ws = socket;

  socket.onopen = function() {
    if (ws !== socket) return;
    if (es) {
      es.close();
      es = null;
    }
    setStatus('connected over websocket');
    const token = document.getElementById('token').value;
    if (token) socket.send('AUTH ' + token);
    socket.send('NICK ' + document.getElementById('nick').value);
    socket.send('JOIN ' + document.getElementById('room').value);
  };
  socket.onmessage = function(m) {
    if (ws === socket) handleMessage(m.data);
  };
  socket.onclose = function() {
    if (ws !== socket) return;
    ws = null;
    setStatus('websocket closed; showing read-only SSE stream', true);
    startSSE();
  };
}

document.getElementById('controls').addEventListener('submit', function(event) {
  event.preventDefault();
  connect();
});

document.getElementById('send').addEventListener('submit', function(event) {
  event.preventDefault();
  const input = document.getElementById('text');
  const text = input.value.trim();
  if (!text) return;
  if (!ws || ws.readyState !== WebSocket.OPEN) {
    setStatus('not connected; press Connect first', true);
    return;
  }
  ws.send('MSG ' + text);
  input.value = '';
});

document.getElementById('nick').value = 'guest-' + Math.floor(1000 + Math.random() * 9000);
connect();
</script>
</body>
</html>
`
