package server

import (
	"context"
	"net"
	"sync"
	"time"

	"example.com/chatserver/internal/chat"
	"example.com/chatserver/internal/config"
	"example.com/chatserver/internal/hub"
)

// client is one TCP connection. The command handling lives in chat.Session so
// the WebSocket transport can use the same rules.
type client struct {
	cfg       config.Config
	conn      net.Conn
	sess      *chat.Session
	closeOnce sync.Once
}

func newClient(conn net.Conn, cfg config.Config, h *hub.Hub, codec chat.Codec) *client {
	if tc, ok := conn.(*net.TCPConn); ok {
		tc.SetKeepAlive(true)
		tc.SetKeepAlivePeriod(30 * time.Second)
	}
	c := &client{cfg: cfg, conn: conn}
	c.sess = chat.New(cfg, h, conn.RemoteAddr().String(), codec, c.Close)
	return c
}

// Close is idempotent: the read loop, write loop, and hub may all call it.
func (c *client) Close() {
	c.closeOnce.Do(func() {
		c.sess.Stop()
		c.conn.Close()
	})
}

func (c *client) serve(ctx context.Context) {
	chat.Serve(ctx, c.conn, c.cfg, c.sess)
}
