package middleware

import (
	"sync"
	"testing"
	"time"
)

func TestRateLimiterConcurrentAllowAndSweep(t *testing.T) {
	s := newRateLimiterStore(1000, 1000, time.Nanosecond)
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 500; j++ {
				s.allow("shared-user")
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for j := 0; j < 500; j++ {
			s.sweep(time.Now())
		}
	}()
	wg.Wait()
}

func TestRateLimiterSweepEvictsColdEntry(t *testing.T) {
	s := newRateLimiterStore(1, 1, time.Minute)
	if !s.allow("cold-user") {
		t.Fatal("first request was unexpectedly throttled")
	}
	s.sweep(time.Now().Add(2 * time.Minute))
	if _, ok := s.m.Load("cold-user"); ok {
		t.Fatal("cold limiter entry was not evicted")
	}
}
