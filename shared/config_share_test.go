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

// validatePublicHTTPURL guards PUBLIC_WEB_URL / PUBLIC_APP_URL:
// empty is allowed (feature optional), but a configured value
// must be an absolute http(s) URL so share links never become
// protocol-relative or non-HTTP garbage.
func TestValidatePublicHTTPURL(t *testing.T) {
	cases := []struct {
		name    string
		value   string
		wantErr bool
	}{
		{"empty", "", false},
		{"https absolute", "https://share.example.test", false},
		{"http absolute", "http://127.0.0.1:8080", false},
		{"missing scheme", "share.example.test", true},
		{"protocol relative", "//share.example.test", true},
		{"ftp scheme", "ftp://share.example.test", true},
		{"javascript scheme", "javascript:alert(1)", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := validatePublicHTTPURL("PUBLIC_WEB_URL", tc.value)
			if tc.wantErr && err == nil {
				t.Fatalf("validatePublicHTTPURL(%q) = nil, want error", tc.value)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("validatePublicHTTPURL(%q) = %v, want nil", tc.value, err)
			}
		})
	}
}
