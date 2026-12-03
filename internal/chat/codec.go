package chat

import (
	"encoding/json"

	"example.com/chatserver/internal/hub"
)

// Codec decides how a session renders replies and room events for its
// transport. TCP uses plain text; WebSocket uses JSON.
type Codec struct {
	// Status renders a reply or error aimed at one client.
	Status func(string) []byte
	// Encode renders a room event. A nil Encode means the hub's default text
	// format should be used.
	Encode func(hub.Event) []byte
}

// TextCodec is the original line-based TCP format.
var TextCodec = Codec{
	Status: func(text string) []byte { return []byte(text + "\n") },
}

// JSONCodec is the browser-friendly WebSocket format.
//
//	{"type":"status","text":"ok: nick set to alice"}
//	{"type":"event","time":"...","kind":"message","room":"lobby","nick":"alice","text":"hi"}
var JSONCodec = Codec{
	Status: func(text string) []byte {
		b, err := json.Marshal(statusMessage{Type: "status", Text: text})
		if err != nil {
			return []byte(`{"type":"status","text":"internal encoding error"}`)
		}
		return b
	},
	Encode: func(e hub.Event) []byte {
		b, err := json.Marshal(eventMessage{Type: "event", Event: e})
		if err != nil {
			return []byte(`{"type":"status","text":"internal encoding error"}`)
		}
		return b
	},
}

type statusMessage struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type eventMessage struct {
	Type string `json:"type"`
	hub.Event
}
