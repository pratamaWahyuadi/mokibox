package shared

import (
	"strings"
	"testing"
	"time"
)

func TestLoadAPI_LiveDefaultsDisabled(t *testing.T) {
	setRequiredAPIEnv(t)
	for _, key := range []string{
		"LIVE_ENABLED", "LIVE_RTMP_HOST", "LIVE_RTMP_PORT", "LIVE_PUBLIC_URL",
		"LIVE_TOKEN_TTL", "MEDIAMTX_API_URL", "LIVE_AUTH_SECRET",
		"LIVE_CHAT_ENABLED",
	} {
		t.Setenv(key, "")
	}

	cfg, err := LoadAPI()
	if err != nil {
		t.Fatalf("LoadAPI() error = %v", err)
	}
	if cfg.LiveEnabled {
		t.Fatal("live streaming must default disabled")
	}
	if cfg.LiveRTMPHost != "live.mokibox.my.id" || cfg.LiveRTMPPort != 1935 {
		t.Fatalf("RTMP defaults = %s:%d", cfg.LiveRTMPHost, cfg.LiveRTMPPort)
	}
	if cfg.LivePublicURL != "https://live.mokibox.my.id" {
		t.Fatalf("public URL = %q", cfg.LivePublicURL)
	}
	if cfg.LiveTokenTTL != 12*time.Hour {
		t.Fatalf("token TTL = %s", cfg.LiveTokenTTL)
	}
	if cfg.MediaMTXAPIURL != "http://mediamtx:9997" {
		t.Fatalf("MediaMTX API URL = %q", cfg.MediaMTXAPIURL)
	}
}

func TestLoadAPI_LiveEnabledRequiresSecret(t *testing.T) {
	setRequiredAPIEnv(t)
	t.Setenv("LIVE_CHAT_ENABLED", "")
	t.Setenv("LIVE_ENABLED", "true")
	t.Setenv("LIVE_AUTH_SECRET", "")

	_, err := LoadAPI()
	if err == nil || !strings.Contains(err.Error(), "LIVE_AUTH_SECRET") {
		t.Fatalf("LoadAPI() error = %v, want LIVE_AUTH_SECRET requirement", err)
	}
}

func TestLoadAPI_LiveRejectsInvalidConfig(t *testing.T) {
	tests := []struct {
		name  string
		key   string
		value string
	}{
		{name: "flag", key: "LIVE_ENABLED", value: "sometimes"},
		{name: "port", key: "LIVE_RTMP_PORT", value: "0"},
		{name: "ttl", key: "LIVE_TOKEN_TTL", value: "not-a-duration"},
		{name: "zero ttl", key: "LIVE_TOKEN_TTL", value: "0s"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			setRequiredAPIEnv(t)
			t.Setenv("LIVE_CHAT_ENABLED", "")
			t.Setenv("LIVE_ENABLED", "true")
			t.Setenv("LIVE_AUTH_SECRET", "test-secret")
			t.Setenv(tc.key, tc.value)
			if _, err := LoadAPI(); err == nil {
				t.Fatalf("LoadAPI() must reject %s=%q", tc.key, tc.value)
			}
		})
	}
}
