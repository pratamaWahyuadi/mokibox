package shared

import (
	"testing"
	"time"
)

func mustTime(t *testing.T, raw string) time.Time {
	t.Helper()
	ts, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		t.Fatalf("parse time %q: %v", raw, err)
	}
	return ts
}

func TestForYouCursorRoundTrip(t *testing.T) {
	in := ForYouCursor{
		Offset: 40,
		Seed:   0xdeadbeefcafebabe,
		AsOf:   mustTime(t, "2026-12-04T10:11:12.123456789Z"),
	}
	raw := EncodeForYouCursor(in)
	if raw == "" {
		t.Fatal("non-zero cursor encoded to empty string")
	}
	out, err := DecodeForYouCursor(raw)
	if err != nil {
		t.Fatalf("DecodeForYouCursor() error = %v", err)
	}
	if out.Offset != in.Offset || out.Seed != in.Seed || !out.AsOf.Equal(in.AsOf) {
		t.Fatalf("round trip = %+v, want %+v", out, in)
	}
}

func TestForYouCursorEmptyIsFirstPage(t *testing.T) {
	out, err := DecodeForYouCursor("")
	if err != nil {
		t.Fatalf("empty cursor must not error: %v", err)
	}
	if out.Offset != 0 || out.Seed != 0 || !out.AsOf.IsZero() {
		t.Fatalf("empty cursor = %+v, want zero value", out)
	}
	if EncodeForYouCursor(ForYouCursor{}) != "" {
		t.Error("zero cursor must encode to empty string")
	}
}

func TestForYouCursorRejectsMalformed(t *testing.T) {
	cases := []string{
		"not-base64!!",
		"YWJj",                                     // "abc": too few fields
		"LTF8YWJjfDIwMjYtMDEtMDE=",                 // negative offset
		"MHx6enp8MjAyNi0wMS0wMVQwMDowMDowMFo=",     // bad seed
		"MHwwMDAwMDAwMDAwMDAwMDAwfG5vdC1hLXRpbWU=", // bad as_of
	}
	for _, raw := range cases {
		if _, err := DecodeForYouCursor(raw); err == nil {
			t.Errorf("DecodeForYouCursor(%q) succeeded, want error", raw)
		}
	}
}
