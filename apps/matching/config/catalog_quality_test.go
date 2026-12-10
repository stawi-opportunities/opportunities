package config

import (
	"os"
	"testing"

	fconfig "github.com/pitabwire/frame/v3/config"
)

// The setup Job's catalog quality backfill runs unless turned off.
func TestCatalogQualityBackfill_DefaultOnAndCanBeTurnedOff(t *testing.T) {
	t.Setenv("CATALOG_QUALITY_BACKFILL_ENABLED", "restored-after-test")
	if err := os.Unsetenv("CATALOG_QUALITY_BACKFILL_ENABLED"); err != nil {
		t.Fatal(err)
	}
	cfg, err := fconfig.FromEnv[CandidatesConfig]()
	if err != nil {
		t.Fatalf("FromEnv: %v", err)
	}
	if !cfg.CatalogQualityBackfillEnabled {
		t.Fatal("CATALOG_QUALITY_BACKFILL_ENABLED defaults off, want on")
	}

	t.Setenv("CATALOG_QUALITY_BACKFILL_ENABLED", "false")
	cfg, err = fconfig.FromEnv[CandidatesConfig]()
	if err != nil {
		t.Fatalf("FromEnv: %v", err)
	}
	if cfg.CatalogQualityBackfillEnabled {
		t.Fatal("CATALOG_QUALITY_BACKFILL_ENABLED=false left it on")
	}
}
