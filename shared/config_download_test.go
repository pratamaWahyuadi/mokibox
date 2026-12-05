package shared

import (
	"testing"
	"time"
)

// Issue #121: download TTL and the per-user hourly budget
// are lenient like the other optional tuning knobs - a bad
// value must not stop the gateway from booting, but a valid
// one must be honoured.
func TestLoadAPI_DownloadDefaults(t *testing.T) {
	setRequiredAPIEnv(t)
	t.Setenv("DOWNLOAD_URL_TTL", "")
	t.Setenv("DOWNLOAD_RATE_LIMIT_PER_HOUR", "")

	cfg, err := LoadAPI()
	if err != nil {
		t.Fatalf("LoadAPI() error = %v", err)
	}
	if cfg.DownloadURLTTL != 5*time.Minute {
		t.Errorf("DownloadURLTTL = %s, want 5m", cfg.DownloadURLTTL)
	}
	if cfg.DownloadRateLimitPerHour != 20 {
		t.Errorf("DownloadRateLimitPerHour = %d, want 20", cfg.DownloadRateLimitPerHour)
	}
}

func TestLoadAPI_DownloadOverridesAndLenientFallback(t *testing.T) {
	setRequiredAPIEnv(t)
	t.Setenv("DOWNLOAD_URL_TTL", "90s")
	t.Setenv("DOWNLOAD_RATE_LIMIT_PER_HOUR", "7")

	cfg, err := LoadAPI()
	if err != nil {
		t.Fatalf("LoadAPI() error = %v", err)
	}
	if cfg.DownloadURLTTL != 90*time.Second {
		t.Errorf("DownloadURLTTL = %s, want 90s", cfg.DownloadURLTTL)
	}
	if cfg.DownloadRateLimitPerHour != 7 {
		t.Errorf("DownloadRateLimitPerHour = %d, want 7", cfg.DownloadRateLimitPerHour)
	}

	// Invalid values fall back without failing startup.
	t.Setenv("DOWNLOAD_URL_TTL", "not-a-duration")
	t.Setenv("DOWNLOAD_RATE_LIMIT_PER_HOUR", "0")
	cfg, err = LoadAPI()
	if err != nil {
		t.Fatalf("LoadAPI() with bad download env = %v", err)
	}
	if cfg.DownloadURLTTL != 5*time.Minute {
		t.Errorf("invalid TTL fallback = %s, want 5m", cfg.DownloadURLTTL)
	}
	if cfg.DownloadRateLimitPerHour != 20 {
		t.Errorf("invalid rate fallback = %d, want 20", cfg.DownloadRateLimitPerHour)
	}
}
