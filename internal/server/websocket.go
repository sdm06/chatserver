package server

import (
	"net/http"
	"time"

	"example.com/chatserver/internal/chat"
	"example.com/chatserver/internal/ws"
)

// WebSocket upgrades an HTTP request and serves it as a chat connection.
//
// It goes through serveConn, so WebSocket clients share the TCP server's client
// limit, shutdown handling, and session logic.
func (s *Server) WebSocket(w http.ResponseWriter, r *http.Request) {
	if s.atCapacity() {
		http.Error(w, "max clients reached", http.StatusServiceUnavailable)
		return
	}
	conn, err := ws.Upgrade(w, r, ws.Options{
		MaxMessage:     s.cfg.MaxFrame,
		AllowedOrigins: s.cfg.WSOrigins,
		PingInterval:   20 * time.Second,
		WriteTimeout:   s.cfg.WriteTimeout,
	})
	if err != nil {
		s.log.Warn("websocket upgrade failed", "remote", r.RemoteAddr, "err", err)
		return
	}
	s.serveConn(conn, chat.JSONCodec)
}
