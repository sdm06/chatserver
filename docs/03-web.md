# 03 - Web

The HTTP side is small on purpose. It's there to show that the same events that
go to TCP clients can also feed a browser.

Routing and the dashboard live in `internal/web/web.go`. The WebSocket
handshake and framing live in `internal/ws`, and command handling is shared with
TCP through `internal/chat`.

## Handlers

A handler is a function with this shape:

```go
func(w http.ResponseWriter, r *http.Request)
```

`http.ServeMux` maps paths to handlers:

```go
mux.HandleFunc("/healthz", s.health)
mux.HandleFunc("/metrics", s.metrics)
mux.HandleFunc("/events", s.events)
mux.HandleFunc("/ws", s.wsHandler)
mux.HandleFunc("/", s.dashboard)
```

The `/` pattern is the catch-all, so it serves the dashboard for anything that
doesn't match a more specific path. Set `Content-Type` before you write the body.

## Health check

`/healthz` returns `200 ok`. Load balancers and orchestrators poll endpoints like
this to decide whether the process is alive. Keep them cheap and free of
dependencies.

## Metrics

`/metrics` prints a Prometheus-compatible text format:

```
# TYPE chatserver_clients gauge
chatserver_clients 3
# TYPE chatserver_messages_total counter
chatserver_messages_total 42
```

The values come from `hub.Stats()`, which asks the hub goroutine for a consistent
snapshot. `Messages` and `Bytes` are `atomic.Uint64` counters that get bumped
during dispatch.

## Server-Sent Events

SSE is one-way: the server pushes events, and the browser cannot send anything
back over the stream. It is still useful as a lightweight read-only feed, and it
is the fallback when WebSocket cannot connect. SSE is just an HTTP response that
stays open and keeps sending lines like this:

```
data: {"kind":"message","room":"lobby","nick":"alice","text":"hi"}

```

The browser reads it with the built-in `EventSource` API, so no JavaScript
library is needed.

On the server:

1. Check that the `ResponseWriter` supports flushing (`http.Flusher`).
2. Subscribe to the hub to get a channel of events.
3. Set the SSE headers and flush right away, so the browser knows the stream is
   live.
4. For each event, write `data: `, encode the event as JSON, write a blank line,
   and flush.
5. Send a `: ping` comment every 20 seconds so proxies don't time the stream out.
6. Stop when `r.Context()` is done or the hub closes the channel.

A few gotchas:

- `json.Encoder.Encode` already adds a newline, so you need one more for the blank
  line between events.
- `Flush` is what actually pushes bytes to the client. Without it everything sits
  in a buffer.
- If a subscriber's channel is full, the hub drops events for that subscriber
  instead of blocking the whole server.

## WebSocket

`/ws` upgrades the HTTP connection and then runs a normal chat session. The
browser sends the same line commands as TCP (`AUTH`, `NICK`, `JOIN`, `MSG`), and
the server replies with JSON:

```json
{"type":"status","text":"ok: nick set to alice"}
{"type":"event","time":"...","kind":"message","room":"lobby","nick":"alice","text":"hi"}
```

The pieces:

1. `internal/ws.Upgrade` validates the handshake, computes
   `Sec-WebSocket-Accept`, and calls `http.Hijacker.Hijack()`.
2. The returned `ws.Conn` implements `net.Conn`. Its `Read` turns each text
   message into a line, so `protocol.ReadLine` works unchanged.
3. `server.Server.WebSocket` hands that connection to the same `serveConn` path
   used by the TCP accept loop. This keeps `CHAT_MAX_CLIENTS`, shutdown, and
   connection tracking in one place.
4. The chat session uses `chat.JSONCodec`, while TCP keeps `chat.TextCodec`.

The implementation is standard library only. `crypto/sha1` is required by the
WebSocket handshake; it is not being used as a password hash. Frame parsing,
masking, ping/pong, fragmentation, and the close handshake are in
`internal/ws/conn.go`. See [WebSockets](06-websockets.md) for a deeper walk
through the protocol.

`CHAT_WS_ORIGINS` is an optional comma-separated allowlist. With it unset, a
browser connection must come from the same host that served the page.

## Dashboard

`/` serves a small HTML page with a log and a message box. On load it opens
`new WebSocket(... '/ws')`, then sends its nick and room. Status messages and
room events are appended to the log. If the socket fails, the page opens
`new EventSource('/events')` instead and becomes read-only. The point is to show
both transports, not to build a polished UI.

## pprof in dev

Start the server with `CHAT_DEV=true` and the profiler is mounted at
<http://localhost:8080/debug/pprof/>. It's off by default because you don't want
that exposed in production.

## Serving HTTP safely

In `cmd/chatserver/main.go` the HTTP server sets:

```go
ReadHeaderTimeout: 5 * time.Second
```

That limits slowloris-style attacks, where a client sends headers a byte at a
time. Production setups often set `ReadTimeout`, `WriteTimeout`, and `IdleTimeout`
as well.
