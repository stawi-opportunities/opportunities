package config

import (
	"os"
	"testing"

	fconfig "github.com/pitabwire/frame/v3/config"
)

// The crawler names the public site in its user agent (USER_AGENT), so site
// owners can see who is fetching; the default names the stawicv.com apex.
func TestUserAgent_NamesPublicSite(t *testing.T) {
	t.Setenv("USER_AGENT", "restored-after-test")
	if err := os.Unsetenv("USER_AGENT"); err != nil {
		t.Fatal(err)
	}
	cfg, err := fconfig.FromEnv[CrawlerConfig]()
	if err != nil {
		t.Fatalf("FromEnv: %v", err)
	}
	if got, want := cfg.UserAgent, "opportunities-bot/2.0 (+https://stawicv.com)"; got != want {
		t.Fatalf("USER_AGENT default = %q, want %q", got, want)
	}

	t.Setenv("USER_AGENT", "override.test")
	cfg, err = fconfig.FromEnv[CrawlerConfig]()
	if err != nil {
		t.Fatalf("FromEnv: %v", err)
	}
	if cfg.UserAgent != "override.test" {
		t.Fatalf("USER_AGENT override = %q, want override.test", cfg.UserAgent)
	}
}
