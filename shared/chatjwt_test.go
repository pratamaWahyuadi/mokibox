package shared

import (
	"strings"
	"testing"
	"time"
)

func TestChatJWTRoundTrip(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	secret := strings.Repeat("k", 32)
	tok, exp, err := SignChatJWT("ABC123", "iss", "aud", secret, 60*time.Second, now)
	if err != nil {
		t.Fatal(err)
	}
	if !exp.Equal(now.Add(60 * time.Second)) {
		t.Fatalf("exp = %v", exp)
	}
	c, err := VerifyChatJWT(tok, "iss", "aud", secret, now.Add(30*time.Second))
	if err != nil || c.Sub != "ABC123" {
		t.Fatalf("verify: %v %+v", err, c)
	}

	cases := map[string]struct {
		tok, iss, aud, secret string
		at                    time.Time
	}{
		"expired":   {tok, "iss", "aud", secret, now.Add(61 * time.Second)},
		"wrong key": {tok, "iss", "aud", strings.Repeat("x", 32), now},
		"wrong aud": {tok, "iss", "other", secret, now},
		"wrong iss": {tok, "other", "aud", secret, now},
		"tampered":  {tok[:len(tok)-2] + "AA", "iss", "aud", secret, now},
		"malformed": {"a.b", "iss", "aud", secret, now},
	}
	for name, tc := range cases {
		if _, err := VerifyChatJWT(tc.tok, tc.iss, tc.aud, tc.secret, tc.at); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}
}

func TestSignChatJWTRejectsBadInput(t *testing.T) {
	now := time.Now()
	for _, tc := range []struct {
		sub, secret string
		ttl         time.Duration
	}{
		{"", "s", time.Second}, {"u", "", time.Second}, {"u", "s", 0},
	} {
		if _, _, err := SignChatJWT(tc.sub, "i", "a", tc.secret, tc.ttl, now); err == nil {
			t.Errorf("%+v: expected error", tc)
		}
	}
}
