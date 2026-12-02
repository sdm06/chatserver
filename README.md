# chatserver

A small chat server in Go, with TCP and WebSocket transports and a web
dashboard next to them. No dependencies, just the standard library.

I wrote this to practice the parts of Go I kept reading about but hadn't used
together: raw TCP, framing, goroutines and channels, TLS, auth, rate limiting,
WebSockets, and keeping allocations down. The code is meant to be read, and the
`docs/` folder walks through each piece.

## What's new

This version adds a bidirectional WebSocket transport at `/ws`. The browser
dashboard now uses WebSocket when it can send and receive chat messages, and
falls back to the original Server-Sent Events stream at `/events` when it cannot
open a socket. SSE is still there and still works on its own.

## Run it

```sh
# terminal 1
CHAT_AUTH_TOKEN=secret make run

# terminal 2
nc localhost 4000
AUTH secret
NICK alice
MSG hello world
QUIT
```

Each line you type in `nc` is a command. If you send just `secret`, the server
will ask for `AUTH secret`.

Then open <http://localhost:8080/>. The dashboard connects over WebSocket, asks
for the token if auth is enabled, and lets you send messages from the browser.
If the WebSocket cannot connect, it shows the read-only SSE feed instead.

## What's in here

- TCP server with line-based framing and a hard size limit per line
- bidirectional WebSocket transport at `/ws`, with a small RFC 6455
  implementation and no external packages
- rooms, broadcast, and a fixed-size history per room
- token auth, per-client rate limiting, and input validation
- TLS support, plus a small helper to generate a local cert
- HTTP sidecar with health, metrics, a WebSocket dashboard, and an SSE fallback
- pooled buffers and bounded queues, with benchmarks to show the cost

## Commands

| Command | What it does |
|---|---|
| `make run` | Run the server |
| `make test` | Unit and integration tests |
| `make race` | Tests with the race detector |
| `make bench` | Benchmarks with allocation stats |
| `make vet` | Static analysis |
| `make fmt` | Format all Go files |
| `make cert` | Generate a local self-signed TLS cert |
| `make docker` | Build the container image |

## Protocol

One command per line, arguments separated by spaces:

```
AUTH <token>      authenticate (required when CHAT_AUTH_TOKEN is set)
NICK <name>       set a nickname (1-32 letters, digits, _ or -)
JOIN <room>       join a room (default: lobby)
MSG <text...>     send a message to the current room
WHO               show client/room counts
HELP              list commands
QUIT              disconnect
```

### WebSocket

Connect to `ws://localhost:8080/ws` (`wss://` behind a TLS proxy). Send the same
line commands as TCP, one per WebSocket text message. The server replies with
JSON:

```json
{"type":"status","text":"ok: nick set to alice"}
{"type":"event","time":"2026-12-03T12:00:00Z","kind":"message","room":"lobby","nick":"alice","text":"hi"}
```

A tiny browser client:

```js
const ws = new WebSocket('ws://localhost:8080/ws');
ws.onopen = () => {
  ws.send('AUTH secret');
  ws.send('NICK alice');
  ws.send('JOIN lobby');
  ws.send('MSG hello from the browser');
};
ws.onmessage = (m) => console.log(JSON.parse(m.data));
```

`/events` remains a one-way SSE stream and is used automatically by the
dashboard when WebSocket is unavailable.

## Configuration

Everything is set through environment variables.

| Variable | Default | Meaning |
|---|---|---|
| `CHAT_TCP_ADDR` | `:4000` | TCP listen address |
| `CHAT_HTTP_ADDR` | `:8080` | HTTP listen address |
| `CHAT_AUTH_TOKEN` | empty | Shared token; empty disables auth |
| `CHAT_TLS_CERT` / `CHAT_TLS_KEY` | empty | Enable TLS when both set |
| `CHAT_MAX_FRAME` | `4096` | Max bytes per line (clamped 512-4096) |
| `CHAT_MAX_CLIENTS` | `1000` | Max concurrent connections |
| `CHAT_HISTORY` | `50` | Messages replayed per room |
| `CHAT_READ_TIMEOUT` | `10m` | Idle read deadline |
| `CHAT_WRITE_TIMEOUT` | `10s` | Per-write deadline |
| `CHAT_RATE` / `CHAT_RATE_BURST` | `5` / `10` | Per-client rate limit |
| `CHAT_DEV` | `false` | Silence the auth warning and mount pprof |
| `CHAT_WS_ORIGINS` | empty | Comma-separated WebSocket origins; empty means same-origin only |

## TLS

```sh
make cert
CHAT_TLS_CERT=cert.pem CHAT_TLS_KEY=key.pem CHAT_AUTH_TOKEN=secret make run
openssl s_client -connect localhost:4000 -quiet
```

The generated cert is for local testing only. Use a real CA in production. It
covers the TCP listener; the HTTP dashboard is plain HTTP here, so terminate TLS
at a reverse proxy and use `wss://` if you expose WebSocket publicly.

## Docs

- [Getting started](docs/00-getting-started.md)
- [Networking](docs/01-networking.md)
- [Concurrency](docs/02-concurrency.md)
- [Web](docs/03-web.md)
- [Security](docs/04-security.md)
- [Memory efficiency](docs/05-memory-efficiency.md)
- [WebSockets](docs/06-websockets.md)

## If I keep going

The obvious next steps are persistence (SQLite or Redis), real user accounts
with hashed passwords, and a proper metrics dashboard instead of the raw text
endpoint. After that, WebSocket compression and proper TLS termination for the
HTTP side would be the next transport improvements.
