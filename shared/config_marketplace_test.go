package shared

import (
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestLoadAPI_MarketplaceDefaultsDisabledWithOneMinuteSweep(t *testing.T) {
	setRequiredAPIEnv(t)
	t.Setenv("MARKETPLACE_ENABLED", "")
	t.Setenv("MARKETPLACE_SWEEP_INTERVAL", "")
	t.Setenv("MARKETPLACE_SWEEP_BATCH", "")

	cfg, err := LoadAPI()
	if err != nil {
		t.Fatalf("LoadAPI() error = %v", err)
	}
	if cfg.MarketplaceEnabled {
		t.Fatal("marketplace must default disabled")
	}
	if cfg.MarketplaceSweepInterval != time.Minute {
		t.Fatalf("sweep interval = %s, want 1m", cfg.MarketplaceSweepInterval)
	}
	if cfg.MarketplaceSweepBatch != 100 {
		t.Fatalf("sweep batch = %d, want 100", cfg.MarketplaceSweepBatch)
	}
}

func TestLoadAPI_MarketplaceCanBeDisabledAndTuned(t *testing.T) {
	setRequiredAPIEnv(t)
	t.Setenv("MARKETPLACE_ENABLED", "false")
	t.Setenv("MARKETPLACE_SWEEP_INTERVAL", "15s")
	t.Setenv("MARKETPLACE_SWEEP_BATCH", "25")
	moderatorID := uuid.New().String()
	t.Setenv("MARKETPLACE_MODERATOR_USER_IDS", moderatorID+", "+uuid.NewString())

	cfg, err := LoadAPI()
	if err != nil {
		t.Fatalf("LoadAPI() error = %v", err)
	}
	if cfg.MarketplaceEnabled {
		t.Fatal("MARKETPLACE_ENABLED=false must disable marketplace")
	}
	if cfg.MarketplaceSweepInterval != 15*time.Second || cfg.MarketplaceSweepBatch != 25 {
		t.Fatalf("sweep config = %s/%d", cfg.MarketplaceSweepInterval, cfg.MarketplaceSweepBatch)
	}
	if len(cfg.MarketplaceModeratorIDs) != 2 || cfg.MarketplaceModeratorIDs[0].String() != moderatorID {
		t.Fatalf("moderator ids = %v", cfg.MarketplaceModeratorIDs)
	}
}

func TestLoadAPI_MarketplaceRejectsInvalidConfig(t *testing.T) {
	t.Run("flag", func(t *testing.T) {
		setRequiredAPIEnv(t)
		t.Setenv("MARKETPLACE_ENABLED", "sometimes")
		if _, err := LoadAPI(); err == nil {
			t.Fatal("LoadAPI() must reject invalid MARKETPLACE_ENABLED")
		}
	})
	t.Run("interval", func(t *testing.T) {
		setRequiredAPIEnv(t)
		t.Setenv("MARKETPLACE_SWEEP_INTERVAL", "nope")
		if _, err := LoadAPI(); err == nil {
			t.Fatal("LoadAPI() must reject invalid MARKETPLACE_SWEEP_INTERVAL")
		}
	})
	t.Run("batch", func(t *testing.T) {
		setRequiredAPIEnv(t)
		t.Setenv("MARKETPLACE_SWEEP_BATCH", "nope")
		if _, err := LoadAPI(); err == nil {
			t.Fatal("LoadAPI() must reject invalid MARKETPLACE_SWEEP_BATCH")
		}
	})
	t.Run("zero interval panics ticker", func(t *testing.T) {
		setRequiredAPIEnv(t)
		t.Setenv("MARKETPLACE_ENABLED", "true")
		t.Setenv("MARKETPLACE_SWEEP_INTERVAL", "0s")
		if _, err := LoadAPI(); err == nil {
			t.Fatal("LoadAPI() must reject MARKETPLACE_SWEEP_INTERVAL=0s")
		}
	})
	t.Run("batch overflows int32", func(t *testing.T) {
		setRequiredAPIEnv(t)
		t.Setenv("MARKETPLACE_ENABLED", "true")
		t.Setenv("MARKETPLACE_SWEEP_BATCH", "2147483648")
		if _, err := LoadAPI(); err == nil {
			t.Fatal("LoadAPI() must reject MARKETPLACE_SWEEP_BATCH above int32")
		}
	})
	t.Run("moderators", func(t *testing.T) {
		setRequiredAPIEnv(t)
		t.Setenv("MARKETPLACE_MODERATOR_USER_IDS", "not-a-uuid")
		if _, err := LoadAPI(); err == nil {
			t.Fatal("LoadAPI() must reject invalid MARKETPLACE_MODERATOR_USER_IDS")
		}
	})
}
