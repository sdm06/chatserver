// Package ws implements the server side of the WebSocket protocol (RFC 6455)
// with the standard library only.
package ws

import (
	"crypto/sha1"
	"encoding/base64"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const acceptGUID = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"

// Options tunes the upgraded connection.
type Options struct {
	// MaxMessage caps one complete incoming message. Values <= 0 default to
	// 4096.
	MaxMessage int
	// AllowedOrigins is an exact list of browser origins. When empty, the
	// server only accepts the origin that matches the request Host.
	AllowedOrigins []string
	// PingInterval sends WebSocket pings on this interval. Zero disables
	// keepalive pings.
	PingInterval time.Duration
	// WriteTimeout bounds control-frame writes made by this package.
	WriteTimeout time.Duration
}

// Upgrade validates a WebSocket handshake, hijacks the HTTP connection, and
// returns a net.Conn that carries whole text messages.
func Upgrade(w http.ResponseWriter, r *http.Request, opts Options) (*Conn, error) {
	if opts.MaxMessage <= 0 {
		opts.MaxMessage = 4096
	}
	if opts.WriteTimeout <= 0 {
		opts.WriteTimeout = 10 * time.Second
	}

	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return nil, fmt.Errorf("ws: method %s is not allowed", r.Method)
	}
	if !headerHasToken(r.Header, "Connection", "upgrade") ||
		!headerHasToken(r.Header, "Upgrade", "websocket") {
		http.Error(w, "not a websocket handshake", http.StatusBadRequest)
		return nil, fmt.Errorf("ws: missing upgrade headers")
	}
	if r.Header.Get("Sec-WebSocket-Version") != "13" {
		w.Header().Set("Sec-WebSocket-Version", "13")
		http.Error(w, "unsupported websocket version", http.StatusUpgradeRequired)
		return nil, fmt.Errorf("ws: unsupported version %q", r.Header.Get("Sec-WebSocket-Version"))
	}

	key := r.Header.Get("Sec-WebSocket-Key")
	decoded, err := base64.StdEncoding.DecodeString(key)
	if err != nil || len(decoded) != 16 {
		http.Error(w, "invalid websocket key", http.StatusBadRequest)
		return nil, fmt.Errorf("ws: invalid websocket key")
	}
	if !originAllowed(r, opts.AllowedOrigins) {
		http.Error(w, "origin not allowed", http.StatusForbidden)
		return nil, fmt.Errorf("ws: origin %q not allowed", r.Header.Get("Origin"))
	}

	hijacker, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "websocket upgrade unsupported", http.StatusInternalServerError)
		return nil, fmt.Errorf("ws: response writer does not support hijacking")
	}
	netConn, brw, err := hijacker.Hijack()
	if err != nil {
		return nil, err
	}

	accept := acceptKey(key)
	_, err = fmt.Fprintf(brw,
		"HTTP/1.1 101 Switching Protocols\r\n"+
			"Upgrade: websocket\r\n"+
			"Connection: Upgrade\r\n"+
			"Sec-WebSocket-Accept: %s\r\n"+
			"\r\n", accept)
	if err == nil {
		err = brw.Flush()
	}
	if err != nil {
		netConn.Close()
		return nil, err
	}

	if tc, ok := netConn.(*net.TCPConn); ok {
		tc.SetKeepAlive(true)
		tc.SetKeepAlivePeriod(30 * time.Second)
	}

	c := &Conn{
		conn:         netConn,
		br:           brw.Reader,
		maxMessage:   opts.MaxMessage,
		writeTimeout: opts.WriteTimeout,
		done:         make(chan struct{}),
	}
	if opts.PingInterval > 0 {
		go c.pingLoop(opts.PingInterval)
	}
	return c, nil
}

func acceptKey(key string) string {
	sum := sha1.Sum([]byte(key + acceptGUID))
	return base64.StdEncoding.EncodeToString(sum[:])
}

func headerHasToken(h http.Header, key, token string) bool {
	for _, value := range h.Values(key) {
		for _, part := range strings.Split(value, ",") {
			if strings.EqualFold(strings.TrimSpace(part), token) {
				return true
			}
		}
	}
	return false
}

func originAllowed(r *http.Request, allowed []string) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		// Non-browser clients usually omit Origin.
		return true
	}
	if len(allowed) > 0 {
		want := strings.TrimRight(origin, "/")
		for _, a := range allowed {
			if strings.EqualFold(strings.TrimRight(a, "/"), want) {
				return true
			}
		}
		return false
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" {
		return false
	}
	return strings.EqualFold(u.Host, r.Host)
}
