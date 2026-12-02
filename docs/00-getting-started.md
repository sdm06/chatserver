# 00 - Getting started

A short tour of the project, how to run it, and where to start reading.

It's a chat server with TCP and WebSocket transports and a small HTTP sidecar.
Everything uses the Go standard library, so once Go is installed you can build
it offline.

## What you need

- Go 1.27 or newer (`go version`)
- `nc` for manual testing, if you want to poke at it by hand
- Docker, only if you want to build the image

## Layout

```
cmd/chatserver     program entry point (main)
cmd/gencert        writes a local dev TLS certificate
internal/config    settings from environment variables
internal/protocol  line framing and command parsing
internal/bufpool   sync.Pool of bufio readers and writers
internal/hub       rooms, broadcast, history, stats (one goroutine)
internal/chat      shared auth, commands, read/write loops
internal/server    connection lifecycle, TCP listener, WebSocket handler
internal/ws        small RFC 6455 handshake and frame implementation
internal/security  auth, rate limiting, validation
internal/web       health, metrics, dashboard, SSE and /ws routing
docs               these notes
```

The `internal/` prefix means other modules can't import these packages. That's a
sensible default for application code. Each folder is a package: a set of `.go`
files that compile together.

## Run it

```sh
CHAT_AUTH_TOKEN=secret go run ./cmd/chatserver
```

In another terminal:

```sh
nc localhost 4000
```

The first thing the server sends is a welcome line and an auth prompt. Type one
command per line:

```
AUTH secret
NICK alice
MSG hello world
WHO
QUIT
```

If you paste only the token, the server will tell you it wants `AUTH <token>`.
That tripped me up the first time.

Open <http://localhost:8080/> in a browser. The dashboard tries WebSocket first,
so it can both show messages and send them. If the socket fails, it falls back
to the read-only SSE stream at `/events`. With `CHAT_AUTH_TOKEN` set, enter the
token in the dashboard and press Connect.

## How the program starts

`cmd/chatserver/main.go` has `func main()`. Go runs it, and when it returns the
process exits. Here it does six things:

1. reads config from the environment
2. starts the hub goroutine
3. opens the TCP listener
4. starts the HTTP server
5. waits for Ctrl-C or SIGTERM
6. shuts everything down and waits for connections to finish

## Where to start reading

If you're new to Go, this order worked for me:

1. `internal/protocol/frame.go`: pure functions, easy to test
2. `internal/hub/ring.go`: a small fixed-size data structure
3. `internal/hub/hub.go`: channels and one owner of shared state
4. `internal/chat/session.go`: command handling with no transport knowledge
5. `internal/chat/serve.go`: the read/write loops shared by TCP and WebSocket
6. `internal/server/server.go`: connection lifecycle and shutdown
7. `internal/ws`: handshake and framing (read `handshake.go`, then `conn.go`)
8. `internal/web/web.go`: HTTP handlers and the dashboard
9. `internal/security`: small helpers you can read in one sitting

## Everyday commands

```sh
gofmt -w .                         # format
go vet ./...                       # catch suspicious code
go test ./...                      # run tests
go test -race ./...                # look for data races
go test -bench . -benchmem ./...   # speed and allocations
```

The `Makefile` wraps these, so `make test`, `make race`, and `make bench` work
too.
