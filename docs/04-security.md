# 04 - Security

The assumption here is that clients are hostile. None of this is exotic, but
it's the minimum I'd want before putting a socket on the internet.

## What can go wrong

- Someone sends a gigantic line and exhausts memory.
- Someone floods messages and burns CPU or bandwidth.
- Someone guesses the auth token by timing the comparison.
- Someone opens thousands of connections.
- A random website opens a WebSocket to the chat server from a visitor's browser.
- Someone sends a malformed WebSocket frame.
- Someone sniffs the traffic.
- A weird message breaks the dashboard.

Each one has a matching defense in the code.

## TLS

Set `CHAT_TLS_CERT` and `CHAT_TLS_KEY` to serve over TLS. We force
`MinVersion: tls.VersionTLS12`, so SSLv3 and TLS 1.0/1.1 are refused.

`make cert` generates a self-signed cert for local testing. Don't ship that to
production. Use a real CA.

The TLS listener covers the TCP transport. The HTTP sidecar is plain HTTP here,
so terminate TLS at a reverse proxy in front of it and use `wss://` for the
WebSocket. The same token then travels inside the encrypted connection instead
of on the wire in clear text.

## Token auth

When `CHAT_AUTH_TOKEN` is set, a client has to send `AUTH <token>` before it can
do anything else. The comparison uses `crypto/subtle`:

```go
return subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
```

A normal `==` stops at the first byte that differs. If an attacker can measure
timing, that leaks information one byte at a time. Constant-time comparison looks
at every byte.

A couple of notes:

- The WebSocket transport uses the same `AUTH <token>` command. The dashboard
  asks for it before trying to send messages.
- It's a shared secret, so hand it out over a separate channel.
- Send it over TLS, or it's visible on the wire.
- For real users, replace it with per-user credentials or signed tokens.

## WebSocket checks

The handshake is a normal HTTP request, so the server validates it before
hijacking the connection:

- `Sec-WebSocket-Version` must be `13`.
- `Sec-WebSocket-Key` must be valid base64 for 16 bytes.
- `Origin` must match the request host, unless `CHAT_WS_ORIGINS` lists an
  explicit allowlist. A missing `Origin` is allowed for non-browser clients.
- Client frames must be masked.
- RSV bits must be zero, control frames must be final and at most 125 bytes, and
  unknown opcodes close the connection.
- A complete message, including all fragments, is capped by `CHAT_MAX_FRAME`.
- Text payloads must be valid UTF-8.

The server closes with the matching status code (`1002` protocol error, `1003`
unsupported binary message, `1007` invalid UTF-8, `1009` too large). It also
sends periodic pings so idle proxies are less likely to drop a browser
connection.

## Rate limiting

Each client gets a token bucket in `internal/security/ratelimit.go`:

- it starts with `burst` tokens
- each command spends one
- tokens refill at `rate` per second, up to `burst`

So a client can send a quick burst, then settles into a steady rate. Anything
over the limit gets `error: rate limit exceeded`.

This keeps normal bursts working while capping abuse.

## Input validation

`internal/security/validate.go` checks:

- nicknames and rooms: 1-32 characters, letters, digits, `_` and `-` only
- messages: length capped, NUL bytes rejected

The frame size cap already limits the bytes, so why validate the characters?
Because these values end up in formatted output and JSON. Restricting the
character set keeps control characters out of terminals and logs.

## Limits everywhere

- `CHAT_MAX_FRAME` caps each line, with a hard maximum of 4096 bytes. The
  WebSocket frame reader applies the same limit to each complete message.
- The `bufio` reader is fixed-size, so oversized input fails fast.
- `CHAT_MAX_CLIENTS` caps concurrent connections across both transports.
- The outgoing buffer per client is bounded at 64 messages. Slow clients get
  dropped.
- History per room is a fixed-size ring, sized by `CHAT_HISTORY`.

Every queue has a ceiling. An unbounded queue is a denial-of-service bug waiting
for traffic.

## Timeouts

- Read deadline: idle clients get disconnected.
- Write deadline: a client that stops reading can't block a writer forever.
- WebSocket pings every 20 seconds keep idle browser connections alive.
- HTTP `ReadHeaderTimeout`: limits slow header attacks.
- Shutdown timeout: the process won't hang forever on exit.

## The container

The `Dockerfile` builds with `CGO_ENABLED=0`, runs on distroless `static:nonroot`,
runs as a non-root user, and ships only the binary. No shell, no package manager.
Less in the image means less to attack.

## Secrets

Config comes from environment variables, so secrets aren't baked into the binary.
Don't log them. In a real deployment, use your platform's secret manager instead
of plain env vars.

## What this doesn't do

- No password hashing. The token is a pre-shared secret, not a user password. If
  you add accounts, hash passwords with argon2 or bcrypt.
- No persistence. Restart and the history is gone.
- No encryption beyond TLS. The HTTP sidecar needs TLS termination in front of
  it if you expose WebSocket to the internet.
- No WebSocket extensions (compression or subprotocols). The server ignores
  extension offers.

The shared token is the part I'd change first for real use. Everyone knowing the
same secret means you can't revoke one person without rotating it for everyone.
