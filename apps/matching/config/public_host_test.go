package config

import (
	"os"
	"testing"

	fconfig "github.com/pitabwire/frame/v3/config"
)

// The public site host has one source per service: PUBLIC_SITE_URL, defaulting to the
// stawicv.com apex. An env value replaces it.
func TestPublicHost_DefaultAndOverride(t *testing.T) {
	t.Setenv("PUBLIC_SITE_URL", "restored-after-test")
	if err := os.Unsetenv("PUBLIC_SITE_URL"); err != nil {
		t.Fatal(err)
	}
	cfg, err := fconfig.FromEnv[CandidatesConfig]()
	if err != nil {
		t.Fatalf("FromEnv: %v", err)
	}
	if got, want := cfg.PublicSiteURL, "https://stawicv.com"; got != want {
		t.Fatalf("PUBLIC_SITE_URL default = %q, want %q", got, want)
	}

	t.Setenv("PUBLIC_SITE_URL", "override.test")
	cfg, err = fconfig.FromEnv[CandidatesConfig]()
	if err != nil {
		t.Fatalf("FromEnv: %v", err)
	}
	if cfg.PublicSiteURL != "override.test" {
		t.Fatalf("PUBLIC_SITE_URL override = %q, want override.test", cfg.PublicSiteURL)
	}
}
