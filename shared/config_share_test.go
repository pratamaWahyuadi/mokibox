package shared

import "testing"

// Issue #120: share links must come from config, never from
// the request Host header. PUBLIC_WEB_URL defaults to
// API_BASE_URL and both are trimmed of trailing slashes so
// buildShareURL can concatenate "/v/<id>" safely.
func TestLoadAPI_PublicWebURLDefaultsToAPIBaseURL(t *testing.T) {
	setRequiredAPIEnv(t)
	t.Setenv("API_BASE_URL", "https://api.example.test/")
	t.Setenv("PUBLIC_WEB_URL", "")
	t.Setenv("PUBLIC_APP_URL", "")

	cfg, err := LoadAPI()
	if err != nil {
		t.Fatalf("LoadAPI() error = %v", err)
	}
	if cfg.APIBaseURL != "https://api.example.test" {
		t.Errorf("APIBaseURL = %q, want trailing slash trimmed", cfg.APIBaseURL)
	}
	if cfg.PublicWebURL != cfg.APIBaseURL {
		t.Errorf("PublicWebURL = %q, want %q", cfg.PublicWebURL, cfg.APIBaseURL)
	}
	if cfg.PublicAppURL != "" {
		t.Errorf("PublicAppURL = %q, want empty by default", cfg.PublicAppURL)
	}
}

func TestLoadAPI_PublicWebURLOverrideIsTrimmed(t *testing.T) {
	setRequiredAPIEnv(t)
	t.Setenv("API_BASE_URL", "https://api.example.test")
	t.Setenv("PUBLIC_WEB_URL", " https://share.example.test/ ")
	t.Setenv("PUBLIC_APP_URL", " https://app.example.test/ ")

	cfg, err := LoadAPI()
	if err != nil {
		t.Fatalf("LoadAPI() error = %v", err)
	}
	if cfg.PublicWebURL != "https://share.example.test" {
		t.Errorf("PublicWebURL = %q", cfg.PublicWebURL)
	}
	if cfg.PublicAppURL != "https://app.example.test" {
		t.Errorf("PublicAppURL = %q", cfg.PublicAppURL)
	}
}
