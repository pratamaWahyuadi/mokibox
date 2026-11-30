package shared

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// ErrLiveTokenInvalid is returned when a live publish token is
// malformed, has a bad HMAC, has expired, or is bound to a
// different MediaMTX path. All cases collapse to one sentinel so
// callers cannot distinguish "almost valid" from "wrong path".
var ErrLiveTokenInvalid = errors.New("live publish token invalid")

// NewLivePublishToken returns a token bound to a MediaMTX path.
// The token lets the holder publish to exactly that path until
// now()+ttl; it does not grant read access (reads are public).
func NewLivePublishToken(path, secret string, ttl time.Duration) (string, time.Time, error) {
	if path == "" {
		return "", time.Time{}, fmt.Errorf("%w: empty path", ErrLiveTokenInvalid)
	}
	if secret == "" {
		return "", time.Time{}, fmt.Errorf("%w: empty secret", ErrLiveTokenInvalid)
	}
	if ttl <= 0 {
		return "", time.Time{}, fmt.Errorf("%w: ttl must be > 0", ErrLiveTokenInvalid)
	}
	expiry := time.Now().Add(ttl)
	token, err := SignLivePublishToken(path, secret, expiry)
	return token, expiry, err
}

// SignLivePublishToken computes a token for a fixed expiry. Exposed
// for deterministic tests.
func SignLivePublishToken(path, secret string, expiry time.Time) (string, error) {
	expiryUnix := strconv.FormatInt(expiry.Unix(), 10)
	payload := "live_path:" + path + ":" + expiryUnix
	mac := hmac.New(sha256.New, []byte(secret))
	if _, err := mac.Write([]byte(payload)); err != nil {
		return "", fmt.Errorf("sign live token: %w", err)
	}
	raw := expiryUnix + "." + hex.EncodeToString(mac.Sum(nil))
	return base64.RawURLEncoding.EncodeToString([]byte(raw)), nil
}

// VerifyLivePublishToken validates the token against the expected
// MediaMTX path and secret. A nil error means the publish may be
// allowed.
func VerifyLivePublishToken(token, path, secret string) error {
	if token == "" {
		return fmt.Errorf("%w: empty token", ErrLiveTokenInvalid)
	}
	if path == "" {
		return fmt.Errorf("%w: empty path", ErrLiveTokenInvalid)
	}
	if secret == "" {
		return fmt.Errorf("%w: empty secret", ErrLiveTokenInvalid)
	}
	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrLiveTokenInvalid, err)
	}
	parts := strings.SplitN(string(raw), ".", 2)
	if len(parts) != 2 {
		return fmt.Errorf("%w: bad format", ErrLiveTokenInvalid)
	}
	expiryUnix, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil {
		return fmt.Errorf("%w: bad expiry: %v", ErrLiveTokenInvalid, err)
	}
	if time.Now().Unix() > expiryUnix {
		return fmt.Errorf("%w: expired", ErrLiveTokenInvalid)
	}
	expectedPayload := "live_path:" + path + ":" + parts[0]
	mac := hmac.New(sha256.New, []byte(secret))
	if _, err := mac.Write([]byte(expectedPayload)); err != nil {
		return fmt.Errorf("verify live token: %w", err)
	}
	got, err := hex.DecodeString(parts[1])
	if err != nil {
		return fmt.Errorf("%w: bad signature encoding: %v", ErrLiveTokenInvalid, err)
	}
	if !hmac.Equal(mac.Sum(nil), got) {
		return fmt.Errorf("%w: signature mismatch", ErrLiveTokenInvalid)
	}
	return nil
}
