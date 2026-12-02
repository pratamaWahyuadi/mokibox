package shared

import "testing"

func TestLoadAPI_HashtagsDefaultsDisabled(t *testing.T) {
	setRequiredAPIEnv(t)
	t.Setenv("HASHTAGS_ENABLED", "")

	cfg, err := LoadAPI()
	if err != nil {
		t.Fatalf("LoadAPI() error = %v", err)
	}
	if cfg.HashtagsEnabled {
		t.Fatal("hashtags must default disabled")
	}
}

func TestLoadAPI_HashtagsCanBeEnabled(t *testing.T) {
	setRequiredAPIEnv(t)
	t.Setenv("HASHTAGS_ENABLED", "true")

	cfg, err := LoadAPI()
	if err != nil {
		t.Fatalf("LoadAPI() error = %v", err)
	}
	if !cfg.HashtagsEnabled {
		t.Fatal("HASHTAGS_ENABLED=true must enable the read surface")
	}
}

func TestLoadAPI_HashtagsRejectsInvalidFlag(t *testing.T) {
	setRequiredAPIEnv(t)
	t.Setenv("HASHTAGS_ENABLED", "sometimes")

	if _, err := LoadAPI(); err == nil {
		t.Fatal("LoadAPI() must reject invalid HASHTAGS_ENABLED")
	}
}
