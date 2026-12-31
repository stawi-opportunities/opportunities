package config

import (
	"os"
	"testing"

	fconfig "github.com/pitabwire/frame/v3/config"
)

func TestActiveJobLimitMax_DefaultAndEnv(t *testing.T) {
	t.Setenv("ACTIVE_JOB_LIMIT_MAX", "restored-after-test")
	if err := os.Unsetenv("ACTIVE_JOB_LIMIT_MAX"); err != nil {
		t.Fatal(err)
	}
	cfg, err := fconfig.FromEnv[CandidatesConfig]()
	if err != nil {
		t.Fatalf("FromEnv: %v", err)
	}
	if cfg.ActiveJobLimitMax != 5 {
		t.Fatalf("ACTIVE_JOB_LIMIT_MAX default = %d, want 5", cfg.ActiveJobLimitMax)
	}

	t.Setenv("ACTIVE_JOB_LIMIT_MAX", "7")
	cfg, err = fconfig.FromEnv[CandidatesConfig]()
	if err != nil {
		t.Fatalf("FromEnv: %v", err)
	}
	if cfg.ActiveJobLimitMax != 7 {
		t.Fatalf("ACTIVE_JOB_LIMIT_MAX = %d, want 7", cfg.ActiveJobLimitMax)
	}
}
