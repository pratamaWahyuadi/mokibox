// Tests for the bounded retry budget of HandleCleanupVideo.
//
// The handler talks to Postgres, R2 and Redis, so the test
// suite deliberately exercises the pure decision function
// and the payload contract instead of standing up three
// external services. This is enough to prove the retry
// count and backoff are bounded and survive serialization.
package main

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/pratamaWahyuadi/mokibox/shared"
)

func TestCleanupRetryBackoffIsBounded(t *testing.T) {
	tests := []struct {
		attempt int
		want    time.Duration
		wantOK  bool
	}{
		{attempt: -1, want: 0, wantOK: false},
		{attempt: 0, want: 30 * time.Second, wantOK: true},
		{attempt: 1, want: 60 * time.Second, wantOK: true},
		{attempt: 2, want: 90 * time.Second, wantOK: true},
		{attempt: 3, want: 0, wantOK: false},
		{attempt: 99, want: 0, wantOK: false},
	}
	for _, tc := range tests {
		got, ok := cleanupRetryBackoff(tc.attempt)
		if got != tc.want || ok != tc.wantOK {
			t.Errorf("cleanupRetryBackoff(%d) = (%v, %t), want (%v, %t)",
				tc.attempt, got, ok, tc.want, tc.wantOK)
		}
	}
}

func TestCleanupRetryBackoffHasNoUnboundedGrowth(t *testing.T) {
	// Every allowed delay is <= 3 * 30s; anything beyond
	// cleanupMaxAttempts must be refused rather than
	// scaled further.
	for attempt := 0; attempt < cleanupMaxAttempts; attempt++ {
		delay, ok := cleanupRetryBackoff(attempt)
		if !ok || delay > time.Duration(cleanupMaxAttempts)*30*time.Second {
			t.Fatalf("attempt %d: delay %v, ok %t", attempt, delay, ok)
		}
	}
	if _, ok := cleanupRetryBackoff(cleanupMaxAttempts); ok {
		t.Fatalf("attempt %d should exhaust the budget", cleanupMaxAttempts)
	}
}

func TestCleanupVideoAttemptSurvivesTaskSerialization(t *testing.T) {
	payload := shared.CleanupVideoPayload{
		VideoID: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
		Attempt: 2,
	}
	task, err := shared.NewCleanupVideoTask(payload)
	if err != nil {
		t.Fatalf("NewCleanupVideoTask: %v", err)
	}
	var got shared.CleanupVideoPayload
	if err := json.Unmarshal(task.Payload(), &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if got.VideoID != payload.VideoID || got.Attempt != payload.Attempt {
		t.Fatalf("round trip = %+v, want %+v", got, payload)
	}
}

func TestCleanupVideoInitialPayloadOmitsAttempt(t *testing.T) {
	task, err := shared.NewCleanupVideoTask(shared.CleanupVideoPayload{
		VideoID: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
	})
	if err != nil {
		t.Fatalf("NewCleanupVideoTask: %v", err)
	}
	if strings.Contains(string(task.Payload()), "attempt") {
		t.Fatalf("initial payload should omit attempt: %s", task.Payload())
	}
}
