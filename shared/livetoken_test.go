package shared

import (
	"errors"
	"testing"
	"time"
)

func TestLivePublishTokenRoundTrip(t *testing.T) {
	expiry := time.Now().Add(time.Hour).Truncate(time.Second)
	token, err := SignLivePublishToken("u1234567_abcdef", "live-secret", expiry)
	if err != nil {
		t.Fatalf("sign: %v", err)
	}
	if err := VerifyLivePublishToken(token, "u1234567_abcdef", "live-secret"); err != nil {
		t.Fatalf("verify same path: %v", err)
	}
	if err := VerifyLivePublishToken(token, "u9999999_abcdef", "live-secret"); !errors.Is(err, ErrLiveTokenInvalid) {
		t.Fatalf("verify other path = %v, want ErrLiveTokenInvalid", err)
	}
	if err := VerifyLivePublishToken(token, "u1234567_abcdef", "wrong-secret"); !errors.Is(err, ErrLiveTokenInvalid) {
		t.Fatalf("verify wrong secret = %v, want ErrLiveTokenInvalid", err)
	}
}

func TestLivePublishTokenExpired(t *testing.T) {
	expiry := time.Now().Add(-time.Second)
	token, err := SignLivePublishToken("u1234567_abcdef", "live-secret", expiry)
	if err != nil {
		t.Fatalf("sign: %v", err)
	}
	if err := VerifyLivePublishToken(token, "u1234567_abcdef", "live-secret"); !errors.Is(err, ErrLiveTokenInvalid) {
		t.Fatalf("verify expired = %v, want ErrLiveTokenInvalid", err)
	}
}

func TestLivePublishTokenTampered(t *testing.T) {
	expiry := time.Now().Add(time.Hour).Truncate(time.Second)
	token, err := SignLivePublishToken("u1234567_abcdef", "live-secret", expiry)
	if err != nil {
		t.Fatalf("sign: %v", err)
	}
	tampered := token[:len(token)-2] + "AA"
	if err := VerifyLivePublishToken(tampered, "u1234567_abcdef", "live-secret"); !errors.Is(err, ErrLiveTokenInvalid) {
		t.Fatalf("verify tampered = %v, want ErrLiveTokenInvalid", err)
	}
}

func TestNewLivePublishTokenValidation(t *testing.T) {
	if _, _, err := NewLivePublishToken("", "secret", time.Minute); !errors.Is(err, ErrLiveTokenInvalid) {
		t.Fatalf("empty path = %v", err)
	}
	if _, _, err := NewLivePublishToken("path", "", time.Minute); !errors.Is(err, ErrLiveTokenInvalid) {
		t.Fatalf("empty secret = %v", err)
	}
	if _, _, err := NewLivePublishToken("path", "secret", 0); !errors.Is(err, ErrLiveTokenInvalid) {
		t.Fatalf("zero ttl = %v", err)
	}
}
