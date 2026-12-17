package shared

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestCentrifugoPublish_SendsAPIKeyAndPayload(t *testing.T) {
	var gotPath, gotKey, gotContentType string
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotKey = r.Header.Get("X-API-Key")
		gotContentType = r.Header.Get("Content-Type")
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &gotBody)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"result":{}}`))
	}))
	defer srv.Close()

	c := NewCentrifugoClient(srv.URL+"/", "secret-key")
	c.HTTP = srv.Client()
	if err := c.Publish(context.Background(), "live:abc", map[string]any{"type": "message"}); err != nil {
		t.Fatalf("Publish: %v", err)
	}
	if gotPath != "/api/publish" {
		t.Errorf("path = %q", gotPath)
	}
	if gotKey != "secret-key" {
		t.Errorf("X-API-Key = %q", gotKey)
	}
	if gotContentType != "application/json" {
		t.Errorf("Content-Type = %q", gotContentType)
	}
	if gotBody["channel"] != "live:abc" {
		t.Errorf("channel = %v", gotBody["channel"])
	}
}

func TestCentrifugoPublish_PropagatesAPIError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"error":{"code":107,"message":"unknown channel"}}`))
	}))
	defer srv.Close()

	c := NewCentrifugoClient(srv.URL, "secret-key")
	c.HTTP = srv.Client()
	err := c.Publish(context.Background(), "live:abc", map[string]any{})
	if err == nil || !strings.Contains(err.Error(), "unknown channel") {
		t.Fatalf("Publish error = %v, want API error", err)
	}
}

func TestCentrifugoPublish_PropagatesHTTPFailure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer srv.Close()

	c := NewCentrifugoClient(srv.URL, "secret-key")
	c.HTTP = srv.Client()
	if err := c.Publish(context.Background(), "live:abc", map[string]any{}); err == nil {
		t.Fatal("Publish must fail on HTTP 500")
	}
}

func TestCentrifugoPresenceStats_DecodesResult(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/presence_stats" {
			t.Errorf("path = %q", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"result":{"num_clients":7,"num_users":5}}`))
	}))
	defer srv.Close()

	c := NewCentrifugoClient(srv.URL, "secret-key")
	c.HTTP = srv.Client()
	clients, users, err := c.PresenceStats(context.Background(), "live:abc")
	if err != nil {
		t.Fatalf("PresenceStats: %v", err)
	}
	if clients != 7 || users != 5 {
		t.Fatalf("presence = %d clients / %d users", clients, users)
	}
}

func TestCentrifugoClient_RejectsUnconfiguredAndEmptyChannel(t *testing.T) {
	if err := NewCentrifugoClient("", "").Publish(context.Background(), "live:abc", nil); err == nil {
		t.Fatal("unconfigured client must fail")
	}
	c := NewCentrifugoClient("http://centrifugo:8001", "key")
	if err := c.Publish(context.Background(), "", nil); err == nil {
		t.Fatal("empty channel must fail")
	}
	if _, _, err := c.PresenceStats(context.Background(), ""); err == nil {
		t.Fatal("empty channel must fail")
	}
}

func TestCentrifugoToken_RoundTrip(t *testing.T) {
	secret := strings.Repeat("k", 32)
	info := map[string]any{"name": "Rian", "role": "host"}
	token, expires, err := NewCentrifugoToken(secret, "user-1", time.Hour, "live:abc", info)
	if err != nil {
		t.Fatalf("NewCentrifugoToken: %v", err)
	}
	claims, err := VerifyCentrifugoToken(token, secret)
	if err != nil {
		t.Fatalf("VerifyCentrifugoToken: %v", err)
	}
	if claims.Sub != "user-1" {
		t.Errorf("sub = %q", claims.Sub)
	}
	if len(claims.Channels) != 1 || claims.Channels[0] != "live:abc" {
		t.Errorf("channels = %v", claims.Channels)
	}
	if claims.Info["role"] != "host" {
		t.Errorf("info = %v", claims.Info)
	}
	if expires.Before(time.Now().Add(59*time.Minute)) || expires.After(time.Now().Add(61*time.Minute)) {
		t.Errorf("expires = %s", expires)
	}
	if claims.Exp != expires.Unix() {
		t.Errorf("exp claim = %d, expires = %d", claims.Exp, expires.Unix())
	}
}

func TestCentrifugoToken_RejectsInvalidInput(t *testing.T) {
	secret := strings.Repeat("k", 32)
	cases := []struct {
		name    string
		secret  string
		subject string
		ttl     time.Duration
		channel string
	}{
		{"no secret", "", "u", time.Hour, "live:abc"},
		{"no subject", secret, "", time.Hour, "live:abc"},
		{"zero ttl", secret, "u", 0, "live:abc"},
		{"no channel", secret, "u", time.Hour, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, err := NewCentrifugoToken(tc.secret, tc.subject, tc.ttl, tc.channel, nil); err == nil {
				t.Fatal("expected error")
			}
		})
	}
}

func TestVerifyCentrifugoToken_RejectsTamperingAndExpiry(t *testing.T) {
	secret := strings.Repeat("k", 32)
	token, _, err := NewCentrifugoToken(secret, "user-1", time.Hour, "live:abc", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyCentrifugoToken(token, strings.Repeat("x", 32)); err == nil {
		t.Fatal("wrong secret must fail")
	}
	parts := strings.Split(token, ".")
	tampered := parts[0] + "." + parts[1] + "x." + parts[2]
	if _, err := VerifyCentrifugoToken(tampered, secret); err == nil {
		t.Fatal("tampered payload must fail")
	}
	if _, err := VerifyCentrifugoToken("one.two", secret); err == nil {
		t.Fatal("malformed token must fail")
	}
	if _, err := VerifyCentrifugoToken(token, ""); err == nil {
		t.Fatal("empty secret must fail")
	}

	expired := signCentrifugoTestToken(t, secret, CentrifugoTokenClaims{
		Sub:      "user-1",
		Exp:      time.Now().Add(-time.Minute).Unix(),
		Channels: []string{"live:abc"},
	})
	if _, err := VerifyCentrifugoToken(expired, secret); err == nil {
		t.Fatal("expired token must fail")
	}
}

func signCentrifugoTestToken(t *testing.T, secret string, claims CentrifugoTokenClaims) string {
	t.Helper()
	header, _ := json.Marshal(map[string]string{"alg": "HS256", "typ": "JWT"})
	payload, err := json.Marshal(claims)
	if err != nil {
		t.Fatal(err)
	}
	enc := base64.RawURLEncoding
	unsigned := enc.EncodeToString(header) + "." + enc.EncodeToString(payload)
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(unsigned))
	return unsigned + "." + enc.EncodeToString(mac.Sum(nil))
}

func TestValidateCentrifugoURLs(t *testing.T) {
	httpCases := map[string]bool{
		"http://centrifugo:8001": true,
		"https://chat.example/x": true,
		"ftp://centrifugo":       false,
		"/relative":              false,
		"http://":                false,
		"ws://centrifugo:8001":   false,
		"":                       false,
	}
	for raw, ok := range httpCases {
		err := ValidateCentrifugoHTTPURL(raw)
		if ok && err != nil {
			t.Errorf("ValidateCentrifugoHTTPURL(%q) = %v, want nil", raw, err)
		}
		if !ok && err == nil {
			t.Errorf("ValidateCentrifugoHTTPURL(%q) = nil, want error", raw)
		}
	}
	wsCases := map[string]bool{
		"ws://localhost:8000/connection/websocket": true,
		"wss://api.example.test/centrifugo/ws":     true,
		"http://api.example.test/ws":               false,
		"https://api.example.test/ws":              false,
		"wss://":                                   false,
		"":                                         false,
	}
	for raw, ok := range wsCases {
		err := ValidateCentrifugoWSURL(raw)
		if ok && err != nil {
			t.Errorf("ValidateCentrifugoWSURL(%q) = %v, want nil", raw, err)
		}
		if !ok && err == nil {
			t.Errorf("ValidateCentrifugoWSURL(%q) = nil, want error", raw)
		}
	}
}
