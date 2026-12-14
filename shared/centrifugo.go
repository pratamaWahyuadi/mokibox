package shared

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// CentrifugoClient is the server-side HTTP API client. The API key is only
// used inside the private Docker network; Centrifugo's public port serves the
// WebSocket endpoint and returns 404 for /api/*.
type CentrifugoClient struct {
	baseURL string
	apiKey  string
	HTTP    *http.Client
}

// NewCentrifugoClient builds a client. Callers should validate the URL/key
// before accepting traffic (LiveChatHandler does this in its constructor).
func NewCentrifugoClient(baseURL, apiKey string) *CentrifugoClient {
	return &CentrifugoClient{
		baseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		apiKey:  apiKey,
		HTTP:    &http.Client{Timeout: 3 * time.Second},
	}
}

type centrifugoAPIError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type centrifugoResponse struct {
	Result json.RawMessage     `json:"result"`
	Error  *centrifugoAPIError `json:"error"`
}

func (c *CentrifugoClient) do(ctx context.Context, path string, payload any, out any) error {
	if c == nil || c.baseURL == "" || c.apiKey == "" {
		return errors.New("centrifugo: client is not configured")
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("centrifugo: encode request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+path, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("centrifugo: build request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-API-Key", c.apiKey)
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return fmt.Errorf("centrifugo: request: %w", err)
	}
	defer resp.Body.Close()
	limited := io.LimitReader(resp.Body, 1<<20)
	var envelope centrifugoResponse
	if err := json.NewDecoder(limited).Decode(&envelope); err != nil && err != io.EOF {
		return fmt.Errorf("centrifugo: decode response (HTTP %d): %w", resp.StatusCode, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 || envelope.Error != nil {
		msg := resp.Status
		if envelope.Error != nil && envelope.Error.Message != "" {
			msg = fmt.Sprintf("%s: %s", msg, envelope.Error.Message)
		}
		return fmt.Errorf("centrifugo: %s", msg)
	}
	if out != nil && len(envelope.Result) > 0 {
		if err := json.Unmarshal(envelope.Result, out); err != nil {
			return fmt.Errorf("centrifugo: decode result: %w", err)
		}
	}
	return nil
}

// Publish sends one JSON publication to a channel. Centrifugo responds 200
// even when no clients are connected; PostgreSQL remains the source of truth.
func (c *CentrifugoClient) Publish(ctx context.Context, channel string, data any) error {
	if channel == "" {
		return errors.New("centrifugo: empty channel")
	}
	return c.do(ctx, "/api/publish", map[string]any{
		"channel": channel,
		"data":    data,
	}, nil)
}

// PresenceStats returns the number of connected clients and unique users.
// It is only called by the gateway; clients have presence disabled.
func (c *CentrifugoClient) PresenceStats(ctx context.Context, channel string) (clients, users int, err error) {
	if channel == "" {
		return 0, 0, errors.New("centrifugo: empty channel")
	}
	var result struct {
		NumClients int `json:"num_clients"`
		NumUsers   int `json:"num_users"`
	}
	if err := c.do(ctx, "/api/presence_stats", map[string]any{"channel": channel}, &result); err != nil {
		return 0, 0, err
	}
	return result.NumClients, result.NumUsers, nil
}

// Disconnect closes every live Centrifugo connection for one user
// subject. The gateway uses the local user UUID as the token subject,
// so a banned account loses all open chat sockets immediately instead
// of keeping a read/write stream until the token expires. It is safe
// when the user has no connections: Centrifugo returns closed=false.
func (c *CentrifugoClient) Disconnect(ctx context.Context, userID string) error {
	if strings.TrimSpace(userID) == "" {
		return errors.New("centrifugo: empty user")
	}
	return c.do(ctx, "/api/disconnect", map[string]any{"user": userID}, nil)
}

// CentrifugoTokenClaims is the subset of the JWT used by both the gateway
// and the smoke tools. Channels is a server-side subscription list: the
// browser never calls subscribe() for a channel it was not issued.
type CentrifugoTokenClaims struct {
	Sub      string         `json:"sub"`
	Iat      int64          `json:"iat"`
	Exp      int64          `json:"exp"`
	Channels []string       `json:"channels,omitempty"`
	Info     map[string]any `json:"info,omitempty"`
}

// NewCentrifugoToken mints an HS256 connection JWT. The secret is shared
// with Centrifugo via CENTRIFUGO_CLIENT_TOKEN_HMAC_SECRET_KEY.
func NewCentrifugoToken(secret, subject string, ttl time.Duration, channel string, info map[string]any) (string, time.Time, error) {
	if secret == "" {
		return "", time.Time{}, errors.New("centrifugo: empty token secret")
	}
	if subject == "" {
		return "", time.Time{}, errors.New("centrifugo: empty subject")
	}
	if ttl <= 0 {
		return "", time.Time{}, errors.New("centrifugo: token ttl must be > 0")
	}
	if channel == "" {
		return "", time.Time{}, errors.New("centrifugo: empty channel")
	}
	now := time.Now().UTC()
	expires := now.Add(ttl)
	claims := CentrifugoTokenClaims{
		Sub:      subject,
		Iat:      now.Unix(),
		Exp:      expires.Unix(),
		Channels: []string{channel},
		Info:     info,
	}
	header, err := json.Marshal(map[string]string{"alg": "HS256", "typ": "JWT"})
	if err != nil {
		return "", time.Time{}, err
	}
	payload, err := json.Marshal(claims)
	if err != nil {
		return "", time.Time{}, err
	}
	enc := base64.RawURLEncoding
	unsigned := enc.EncodeToString(header) + "." + enc.EncodeToString(payload)
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(unsigned))
	signature := enc.EncodeToString(mac.Sum(nil))
	return unsigned + "." + signature, expires, nil
}

// VerifyCentrifugoToken validates the signature and expiry. It is used by
// tests and the smoke tooling; production verification is done by Centrifugo.
func VerifyCentrifugoToken(token, secret string) (CentrifugoTokenClaims, error) {
	var claims CentrifugoTokenClaims
	if secret == "" {
		return claims, errors.New("centrifugo: empty token secret")
	}
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return claims, errors.New("centrifugo: malformed token")
	}
	enc := base64.RawURLEncoding
	headerJSON, err := enc.DecodeString(parts[0])
	if err != nil {
		return claims, errors.New("centrifugo: malformed header")
	}
	var header struct {
		Alg string `json:"alg"`
		Typ string `json:"typ"`
	}
	if err := json.Unmarshal(headerJSON, &header); err != nil || header.Alg != "HS256" {
		return claims, errors.New("centrifugo: unsupported token algorithm")
	}
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(parts[0] + "." + parts[1]))
	want := mac.Sum(nil)
	got, err := enc.DecodeString(parts[2])
	if err != nil || !hmac.Equal(got, want) {
		return claims, errors.New("centrifugo: invalid token signature")
	}
	payload, err := enc.DecodeString(parts[1])
	if err != nil || json.Unmarshal(payload, &claims) != nil {
		return claims, errors.New("centrifugo: malformed claims")
	}
	if claims.Exp <= time.Now().Unix() {
		return claims, errors.New("centrifugo: token expired")
	}
	return claims, nil
}

// ValidateCentrifugoHTTPURL accepts the private HTTP API URL.
func ValidateCentrifugoHTTPURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return errors.New("must be an absolute http(s) URL")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return errors.New("must use http or https")
	}
	return nil
}

// ValidateCentrifugoWSURL accepts the public WebSocket URL returned to clients.
func ValidateCentrifugoWSURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return errors.New("must be an absolute ws(s) URL")
	}
	if u.Scheme != "ws" && u.Scheme != "wss" {
		return errors.New("must use ws or wss")
	}
	return nil
}
