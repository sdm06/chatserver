package chat

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"time"

	"example.com/chatserver/internal/bufpool"
	"example.com/chatserver/internal/config"
	"example.com/chatserver/internal/protocol"
)

// Serve runs the read and write loops for one connection. It owns the
// connection lifetime: it unregisters from the hub, lets the writer flush any
// final reply, and closes the socket.
func Serve(ctx context.Context, conn net.Conn, cfg config.Config, s *Session) {
	writeDone := make(chan struct{})
	go func() {
		defer close(writeDone)
		writeLoop(ctx, conn, cfg, s)
	}()

	readLoop(ctx, conn, cfg, s)
	s.hub.Unregister(s.hc)
	s.Stop()

	select {
	case <-writeDone:
	case <-time.After(500 * time.Millisecond):
	}
	conn.Close()
}

func readLoop(ctx context.Context, conn net.Conn, cfg config.Config, s *Session) {
	r := bufpool.GetReader(conn)
	defer bufpool.PutReader(r)

	for {
		select {
		case <-ctx.Done():
			return
		case <-s.Done():
			return
		default:
		}

		conn.SetReadDeadline(time.Now().Add(cfg.ReadTimeout))
		line, err := protocol.ReadLine(r, cfg.MaxFrame)
		if err != nil {
			switch {
			case errors.Is(err, io.EOF):
				return
			case errors.Is(err, protocol.ErrFrameTooLarge):
				s.Reply("error: frame too large")
				return
			default:
				return
			}
		}
		cmd, err := protocol.Parse(line)
		if err != nil {
			s.Reply("error: " + err.Error())
			continue
		}
		if s.Handle(cmd) {
			return
		}
	}
}

func writeLoop(ctx context.Context, conn net.Conn, cfg config.Config, s *Session) {
	w := bufpool.GetWriter(conn)
	defer bufpool.PutWriter(w)

	fail := func() {
		s.Stop()
		conn.Close()
	}
	drain := func() {
		for {
			select {
			case msg := <-s.Out():
				if err := writeMessage(w, conn, cfg, msg); err != nil {
					fail()
					return
				}
			default:
				_ = w.Flush()
				return
			}
		}
	}

	for {
		select {
		case <-ctx.Done():
			drain()
			return
		case <-s.Done():
			drain()
			return
		case msg := <-s.Out():
			if err := writeMessage(w, conn, cfg, msg); err != nil {
				fail()
				return
			}
		}
	}
}

func writeMessage(w *bufio.Writer, conn net.Conn, cfg config.Config, msg []byte) error {
	conn.SetWriteDeadline(time.Now().Add(cfg.WriteTimeout))
	if _, err := w.Write(msg); err != nil {
		return err
	}
	return w.Flush()
}
