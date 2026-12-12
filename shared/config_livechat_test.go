package shared

import (
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func liveChatTestEnv(t *testing.T) {
	t.Helper()
	setRequiredAPIEnv(t)
	t.Setenv("LIVE_ENABLED", "true")
	t.Setenv("LIVE_AUTH_SECRET", "live-test-secret")
	t.Setenv("LIVE_CHAT_ENABLED", "true")
	t.Setenv("CENTRIFUGO_API_URL", "http://centrifugo:8001")
	t.Setenv("CENTRIFUGO_WS_URL", "wss://api.example.test/centrifugo/connection/websocket")
	t.Setenv("CENTRIFUGO_API_KEY", "test-api-key")
	t.Setenv("CENTRIFUGO_TOKEN_SECRET", strings.Repeat("s", 32))
	t.Setenv("LIVE_CHAT_TOKEN_TTL", "2h")
	t.Setenv("LIVE_CHAT_RETENTION", "168h")
	t.Setenv("LIVE_CHAT_PRESENCE_CACHE_TTL", "5s")
}

func TestLoadAPI_LiveChatDefaultsDisabled(t *testing.T) {
	setRequiredAPIEnv(t)
	for _, key := range []string{
		"LIVE_ENABLED", "LIVE_CHAT_ENABLED", "CENTRIFUGO_API_URL", "CENTRIFUGO_WS_URL",
		"CENTRIFUGO_API_KEY", "CENTRIFUGO_TOKEN_SECRET", "LIVE_CHAT_TOKEN_TTL",
		"LIVE_CHAT_RETENTION", "LIVE_CHAT_PRESENCE_CACHE_TTL", "LIVE_CHAT_MODERATOR_USER_IDS",
	} {
		t.Setenv(key, "")
	}

	cfg, err := LoadAPI()
	if err != nil {
		t.Fatalf("LoadAPI() error = %v", err)
	}
	if cfg.LiveChatEnabled {
		t.Fatal("live chat must default disabled")
	}
	if cfg.CentrifugoAPIURL != "http://centrifugo:8001" {
		t.Fatalf("API URL = %q", cfg.CentrifugoAPIURL)
	}
	if cfg.CentrifugoWSURL != "wss://api.mokibox.my.id/centrifugo/connection/websocket" {
		t.Fatalf("WS URL = %q", cfg.CentrifugoWSURL)
	}
	if cfg.LiveChatTokenTTL != 2*time.Hour {
		t.Fatalf("token TTL = %s", cfg.LiveChatTokenTTL)
	}
	if cfg.LiveChatRetention != 168*time.Hour {
		t.Fatalf("retention = %s", cfg.LiveChatRetention)
	}
	if cfg.LiveChatPresenceTTL != 5*time.Second {
		t.Fatalf("presence TTL = %s", cfg.LiveChatPresenceTTL)
	}
	if len(cfg.LiveChatModeratorIDs) != 0 {
		t.Fatalf("moderators = %v", cfg.LiveChatModeratorIDs)
	}
}

func TestLoadAPI_LiveChatEnabledParsesModeratorsAndTrimsURL(t *testing.T) {
	liveChatTestEnv(t)
	modA, modB := uuid.New(), uuid.New()
	t.Setenv("CENTRIFUGO_API_URL", "http://centrifugo:8001/")
	t.Setenv("LIVE_CHAT_MODERATOR_USER_IDS", modA.String()+","+modB.String())

	cfg, err := LoadAPI()
	if err != nil {
		t.Fatalf("LoadAPI() error = %v", err)
	}
	if !cfg.LiveChatEnabled {
		t.Fatal("live chat should be enabled")
	}
	if cfg.CentrifugoAPIURL != "http://centrifugo:8001" {
		t.Fatalf("API URL = %q", cfg.CentrifugoAPIURL)
	}
	if len(cfg.LiveChatModeratorIDs) != 2 || cfg.LiveChatModeratorIDs[0] != modA || cfg.LiveChatModeratorIDs[1] != modB {
		t.Fatalf("moderators = %v", cfg.LiveChatModeratorIDs)
	}
}

func TestLoadAPI_LiveChatRejectsInvalidConfig(t *testing.T) {
	tests := []struct {
		name  string
		key   string
		value string
	}{
		{name: "flag", key: "LIVE_CHAT_ENABLED", value: "sometimes"},
		{name: "live flag", key: "LIVE_ENABLED", value: "false"},
		{name: "api url scheme", key: "CENTRIFUGO_API_URL", value: "ftp://centrifugo"},
		{name: "api url relative", key: "CENTRIFUGO_API_URL", value: "centrifugo:8001"},
		{name: "ws url scheme", key: "CENTRIFUGO_WS_URL", value: "https://api.example.test/ws"},
		{name: "empty api key", key: "CENTRIFUGO_API_KEY", value: ""},
		{name: "short secret", key: "CENTRIFUGO_TOKEN_SECRET", value: "short"},
		{name: "token ttl", key: "LIVE_CHAT_TOKEN_TTL", value: "0s"},
		{name: "retention", key: "LIVE_CHAT_RETENTION", value: "-1h"},
		{name: "presence", key: "LIVE_CHAT_PRESENCE_CACHE_TTL", value: "0s"},
		{name: "moderator uuid", key: "LIVE_CHAT_MODERATOR_USER_IDS", value: "not-a-uuid"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			liveChatTestEnv(t)
			t.Setenv(tc.key, tc.value)
			if _, err := LoadAPI(); err == nil {
				t.Fatalf("LoadAPI() must reject %s=%q", tc.key, tc.value)
			}
		})
	}
}

func TestLoadAPI_LiveChatRequiresLiveEnabled(t *testing.T) {
	liveChatTestEnv(t)
	t.Setenv("LIVE_ENABLED", "false")
	t.Setenv("LIVE_AUTH_SECRET", "")

	_, err := LoadAPI()
	if err == nil {
		t.Fatal("LoadAPI() must reject LIVE_CHAT_ENABLED without LIVE_ENABLED")
	}
}
