package config

import (
	"reflect"
	"testing"
)

func TestLoadWSOrigins(t *testing.T) {
	t.Setenv("CHAT_WS_ORIGINS", "https://chat.example.com, https://admin.example.com,")
	cfg := Load()
	want := []string{"https://chat.example.com", "https://admin.example.com"}
	if !reflect.DeepEqual(cfg.WSOrigins, want) {
		t.Fatalf("WSOrigins = %#v, want %#v", cfg.WSOrigins, want)
	}
}

func TestLoadWSOriginsEmpty(t *testing.T) {
	t.Setenv("CHAT_WS_ORIGINS", "")
	cfg := Load()
	if cfg.WSOrigins != nil {
		t.Fatalf("WSOrigins = %#v, want nil", cfg.WSOrigins)
	}
}
