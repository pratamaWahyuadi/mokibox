package shared

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// ErrChatJWTInvalid is returned by VerifyChatJWT for every failure
// (malformed, bad signature, wrong claims, expired). Callers cannot tell
// "almost valid" from "wrong key".
var ErrChatJWTInvalid = errors.New("chat jwt invalid")

// ChatJWTClaims are the claims Tuwunel's [global.jwt] block reads:
// the localpart of the Matrix user is the lower-cased `sub`.
type ChatJWTClaims struct {
	Sub string `json:"sub"`
	Iss string `json:"iss"`
	Aud string `json:"aud"`
	Iat int64  `json:"iat"`
	Nbf int64  `json:"nbf"`
	Exp int64  `json:"exp"`
}

var chatJWTHeader = base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"HS256","typ":"JWT"}`))

// SignChatJWT issues a short-lived HS256 JWT that Tuwunel accepts on
// POST /_matrix/client/v3/login (type org.matrix.login.jwt). Tuwunel only
// supports static verification keys (no RS256/JWKS), so the gateway
// re-signs the already-verified Zitadel identity with a shared secret.
func SignChatJWT(sub, issuer, audience, secret string, ttl time.Duration, now time.Time) (string, time.Time, error) {
	switch {
	case sub == "":
		return "", time.Time{}, fmt.Errorf("%w: empty sub", ErrChatJWTInvalid)
	case secret == "":
		return "", time.Time{}, fmt.Errorf("%w: empty secret", ErrChatJWTInvalid)
	case ttl <= 0:
		return "", time.Time{}, fmt.Errorf("%w: ttl must be > 0", ErrChatJWTInvalid)
	}
	exp := now.Add(ttl)
	payload, err := json.Marshal(ChatJWTClaims{
		Sub: sub, Iss: issuer, Aud: audience,
		Iat: now.Unix(), Nbf: now.Unix(), Exp: exp.Unix(),
	})
	if err != nil {
		return "", time.Time{}, fmt.Errorf("marshal chat jwt: %w", err)
	}
	signingInput := chatJWTHeader + "." + base64.RawURLEncoding.EncodeToString(payload)
	return signingInput + "." + chatJWTSignature(signingInput, secret), exp, nil
}

// VerifyChatJWT checks signature, issuer, audience and expiry. Used by tests
// and as a reference for what Tuwunel enforces.
func VerifyChatJWT(token, issuer, audience, secret string, now time.Time) (ChatJWTClaims, error) {
	var claims ChatJWTClaims
	parts := strings.Split(token, ".")
	if len(parts) != 3 || secret == "" || parts[0] != chatJWTHeader {
		return claims, ErrChatJWTInvalid
	}
	want := chatJWTSignature(parts[0]+"."+parts[1], secret)
	if !hmac.Equal([]byte(want), []byte(parts[2])) {
		return claims, ErrChatJWTInvalid
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil || json.Unmarshal(raw, &claims) != nil {
		return ChatJWTClaims{}, ErrChatJWTInvalid
	}
	if claims.Sub == "" || claims.Iss != issuer || claims.Aud != audience ||
		claims.Exp <= now.Unix() || claims.Nbf > now.Unix() {
		return ChatJWTClaims{}, ErrChatJWTInvalid
	}
	return claims, nil
}

func chatJWTSignature(signingInput, secret string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(signingInput))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}
