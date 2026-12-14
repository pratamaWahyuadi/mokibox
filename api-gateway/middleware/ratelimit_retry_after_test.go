package middleware

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/labstack/echo/v4"
	"golang.org/x/time/rate"
)

func TestRateLimit_429CarriesRetryAfter(t *testing.T) {
	// 20 per hour: one token every 180s.
	mw, err := NewRateLimitAuthWithKey(RateLimitConfig{
		Rate: rate.Limit(20.0 / 3600), Burst: 1, TTL: time.Minute, SweepInterval: time.Second,
	}, func(echo.Context) (string, error) { return "k", nil })
	if err != nil {
		t.Fatal(err)
	}
	e := echo.New()
	e.GET("/x", func(c echo.Context) error { return c.NoContent(http.StatusOK) }, mw)

	get := func() *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/x", nil))
		return rec
	}
	if first := get(); first.Code != http.StatusOK || first.Header().Get("Retry-After") != "" {
		t.Fatalf("first: status=%d Retry-After=%q", first.Code, first.Header().Get("Retry-After"))
	}
	second := get()
	if second.Code != http.StatusTooManyRequests {
		t.Fatalf("second status = %d, want 429", second.Code)
	}
	seconds, err := strconv.Atoi(second.Header().Get("Retry-After"))
	if err != nil || seconds < 178 || seconds > 180 {
		t.Fatalf("Retry-After = %q, want about 180", second.Header().Get("Retry-After"))
	}
}
