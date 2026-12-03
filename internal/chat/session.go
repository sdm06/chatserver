package chat

import (
	"fmt"
	"strings"
	"sync"
	"time"

	"example.com/chatserver/internal/config"
	"example.com/chatserver/internal/hub"
	"example.com/chatserver/internal/protocol"
	"example.com/chatserver/internal/security"
)

// Session is the protocol half of a chat connection: auth, nickname, room,
// command handling, and hub registration. It does not know whether the bytes
// travel over TCP or a WebSocket frame.
type Session struct {
	cfg   config.Config
	hub   *hub.Hub
	hc    *hub.Client
	codec Codec
	send  chan []byte
	quit  chan struct{}

	closeOnce sync.Once

	nick       string
	room       string
	authed     bool
	registered bool
	lim        *security.Limiter
}

// New creates a session and queues the welcome messages. closeFn is called if
// the hub evicts the client; it should close the underlying transport.
func New(cfg config.Config, h *hub.Hub, id string, codec Codec, closeFn func()) *Session {
	if codec.Status == nil {
		codec = TextCodec
	}
	s := &Session{
		cfg:    cfg,
		hub:    h,
		codec:  codec,
		send:   make(chan []byte, 64),
		quit:   make(chan struct{}),
		room:   "lobby",
		authed: cfg.AuthToken == "",
		lim:    security.NewLimiter(cfg.RatePerSecond, cfg.RateBurst),
	}
	s.hc = &hub.Client{
		ID:     id,
		Room:   s.room,
		Send:   s.send,
		Encode: codec.Encode,
		Close: func() {
			s.Stop()
			if closeFn != nil {
				closeFn()
			}
		},
	}
	s.Reply("welcome to chatserver; type HELP for commands")
	if !s.authed {
		s.Reply("authentication required: type AUTH <token>")
	}
	return s
}

// Out is the channel the transport writer drains.
func (s *Session) Out() <-chan []byte { return s.send }

// Client returns the hub handle. It is safe to pass this to Unregister.
func (s *Session) Client() *hub.Client { return s.hc }

// Done closes when the session is stopped.
func (s *Session) Done() <-chan struct{} { return s.quit }

// Stop tells both loops to finish. It is idempotent.
func (s *Session) Stop() {
	s.closeOnce.Do(func() { close(s.quit) })
}

// Reply queues a status line for this client. It never blocks: a slow client
// loses the reply instead of stalling the server.
func (s *Session) Reply(text string) {
	msg := s.codec.Status(text)
	select {
	case s.send <- msg:
	case <-s.quit:
	default:
	}
}

// Handle processes one command. It returns true when the connection should be
// closed.
func (s *Session) Handle(cmd protocol.Command) bool {
	if !s.lim.Allow() {
		s.Reply("error: rate limit exceeded, slow down")
		return false
	}

	if !s.authed {
		if cmd.Name != "AUTH" {
			s.Reply("error: authentication required (send: AUTH <token>)")
			return false
		}
		if len(cmd.Args) != 1 || !security.TokenEqual(cmd.Args[0], s.cfg.AuthToken) {
			s.Reply("error: invalid token")
			return true
		}
		s.authed = true
		s.Reply("ok: authenticated")
		return false
	}

	switch cmd.Name {
	case "AUTH":
		s.Reply("ok: already authenticated")
	case "NICK":
		if s.registered {
			s.Reply("error: nick already set; reconnect to change it")
			return false
		}
		if len(cmd.Args) != 1 || !security.ValidNick(cmd.Args[0]) {
			s.Reply("error: invalid nickname (1-32 letters, digits, _ or -)")
			return false
		}
		s.nick = cmd.Args[0]
		s.hc.Nick = s.nick
		s.Reply("ok: nick set to " + s.nick)
		s.register()
	case "JOIN":
		if len(cmd.Args) != 1 || !security.ValidRoom(cmd.Args[0]) {
			s.Reply("error: invalid room (1-32 letters, digits, _ or -)")
			return false
		}
		s.changeRoom(cmd.Args[0])
		s.Reply("ok: joined " + cmd.Args[0])
	case "MSG":
		if len(cmd.Args) == 0 {
			s.Reply("error: empty message")
			return false
		}
		if s.nick == "" {
			s.Reply("error: set a nick first: NICK <name>")
			return false
		}
		s.register()
		text := strings.Join(cmd.Args, " ")
		if !security.ValidMessage(text, s.cfg.MaxFrame-64) {
			s.Reply("error: message too long")
			return false
		}
		s.hub.Broadcast(hub.Event{
			Time: time.Now(),
			Kind: "message",
			Room: s.room,
			Nick: s.nick,
			Text: text,
		})
	case "WHO":
		st := s.hub.Stats()
		s.Reply(fmt.Sprintf("ok: %d clients in %d rooms", st.Clients, st.Rooms))
	case "HELP":
		s.Reply("commands: AUTH <token>, NICK <name>, JOIN <room>, MSG <text>, WHO, QUIT")
	case "QUIT":
		s.Reply("bye")
		return true
	default:
		s.Reply("error: unknown command " + cmd.Name)
	}
	return false
}

func (s *Session) register() {
	if s.registered || s.nick == "" {
		return
	}
	s.registered = true
	s.hub.Register(s.hc)
}

func (s *Session) changeRoom(room string) {
	if s.registered {
		s.hub.Unregister(s.hc)
		s.registered = false
	}
	s.room = room
	s.hc.Room = room
	s.register()
}
