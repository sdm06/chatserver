# 06 - WebSockets

SSE is one-way. To let the browser send chat messages, the server also speaks
WebSocket. Both transports run the same chat session; only the bytes on the wire
are different.

The implementation is standard library only and lives in `internal/ws`:

- `handshake.go`: validate the HTTP upgrade, compute `Sec-WebSocket-Accept`, and
  take over the connection with `http.Hijacker`.
- `conn.go`: read and write frames, mask incoming payloads, handle ping/pong,
  fragmentation, close frames, and size limits.

## The handshake

A browser starts with an ordinary HTTP request:

```http
GET /ws HTTP/1.1
Host: localhost:8080
Upgrade: websocket
Connection: Upgrade
Sec-WebSocket-Version: 13
Sec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==
Origin: http://localhost:8080
```

The server checks the method, the upgrade headers, version 13, a valid 16-byte
key, and the `Origin`. Then it replies:

```http
HTTP/1.1 101 Switching Protocols
Upgrade: websocket
Connection: Upgrade
Sec-WebSocket-Accept: s3pPLMBiTxaQ9kYGzzhZRbK+xOo=
```

The accept value is:

```go
sha1(key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11")
```

base64-encoded. `crypto/sha1` is required by the protocol here. It is not used
for passwords or signatures.

## Hijacking the connection

`net/http` normally owns the connection for the life of a handler. WebSocket
needs to keep using it after the response, so the handler calls
`http.Hijacker.Hijack()`:

```go
netConn, brw, err := w.(http.Hijacker).Hijack()
```

After writing and flushing the `101` response, the server reads frames directly
from `netConn`. The hijacked socket is no longer covered by the HTTP request
context, so the chat server tracks it with the same `WaitGroup` and shutdown
path as TCP connections.

`ws.Conn` implements `net.Conn`, which means the rest of the code does not need
a second set of read and write loops:

- `Read` returns one text message followed by `\n`, so `protocol.ReadLine`
  works.
- `Write` turns a line into one text frame, stripping the trailing newline.

## Frames

Every WebSocket frame starts with two bytes:

```
 1               1               1               1
 0 1 2 3 4 5 6 7 8 9 0 1 2 3 4 5
+-+-+-+-+-------+-+-------------+
|F|R|R|R| op    |M| payload len |
|I|S|S|S| code  |A|             |
|N|V|V|V|       |S|             |
| |1|2|3|       |K|             |
+-+-+-+-+-------+-+-------------+
```

- `FIN` says this is the last fragment of a message.
- The three `RSV` bits are reserved for extensions. This server rejects frames
  with any of them set.
- The opcode is text (`0x1`), binary (`0x2`), continuation (`0x0`), close
  (`0x8`), ping (`0x9`), or pong (`0xA`).
- The mask bit must be set on every client-to-server frame. Server-to-client
  frames are not masked.
- Lengths use 7 bits, then 16 bits, then 64 bits as the payload grows. Control
  frames are limited to 125 bytes.

Masking is not encryption. It is a protocol rule that stops old proxies from
mistaking WebSocket traffic for something else and makes it harder for a client
to inject bytes that look like a frame from another source.

## Control frames

Ping and pong keep a connection alive. The server sends a ping every 20 seconds
and replies to client pings with a pong carrying the same payload.

Close frames start the closing handshake. A close frame can carry a two-byte
status code and a UTF-8 reason. This server echoes the close and uses standard
codes:

| Code | Meaning |
|---|---|
| `1000` | normal close |
| `1002` | protocol error |
| `1003` | binary message not supported |
| `1007` | invalid UTF-8 in a text message |
| `1009` | message too large |

## Fragmentation

A message can arrive as a text frame with `FIN=0`, followed by continuation
frames. Control frames may appear between fragments. The reader accumulates the
fragments until it sees one with `FIN=1`, then returns the complete message.

The size check happens twice: each frame is capped by `CHAT_MAX_FRAME`, and the
running total for a fragmented message is checked before append. That prevents a
client from splitting an enormous message into small frames.

## Chat protocol

Send the same commands as TCP, one per WebSocket text message:

```
AUTH <token>
NICK <name>
JOIN <room>
MSG <text...>
WHO
HELP
QUIT
```

The server sends JSON. Status replies look like this:

```json
{"type":"status","text":"ok: nick set to alice"}
```

Room events look like this:

```json
{
  "type": "event",
  "time": "2026-12-03T12:00:00Z",
  "kind": "message",
  "room": "lobby",
  "nick": "alice",
  "text": "hi"
}
```

## Browser example

```js
const ws = new WebSocket('ws://localhost:8080/ws');
ws.onopen = () => {
  ws.send('AUTH secret');
  ws.send('NICK alice');
  ws.send('JOIN lobby');
  ws.send('MSG hello from the browser');
};
ws.onmessage = (m) => {
  const msg = JSON.parse(m.data);
  if (msg.type === 'event') console.log(msg.nick, msg.text);
  else console.log(msg.text);
};
```

The dashboard at `/` does the same thing. It asks for a token if one is
required, sends `NICK` and `JOIN`, and renders the JSON. If the socket cannot be
opened, it falls back to `new EventSource('/events')` and becomes read-only.

## Origin checking

WebSocket is not subject to the same-origin policy that protects `fetch` and
`EventSource`. A page on another site can attempt to open a socket to your
server, so the handshake checks `Origin` against the request `Host` by default.

Set `CHAT_WS_ORIGINS` to a comma-separated allowlist when the public origin
differs from the backend host, for example when a reverse proxy terminates TLS:

```sh
CHAT_WS_ORIGINS=https://chat.example.com make run
```

Requests without an `Origin` header are allowed because command-line clients and
servers do not normally send one.

## Why no library?

A small, focused implementation is part of the exercise. The project only needs
text messages, ping/pong, fragmentation, and the close handshake, so the
standard library is enough. The trade-off is that this is not a general-purpose
WebSocket library: it does not implement extensions, subprotocol negotiation, or
permessage-deflate.

For production use, a maintained library is a reasonable choice. For learning
how the upgrade and frames actually work, reading `internal/ws` is the point.
