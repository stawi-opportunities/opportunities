package oidcboot_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestAppsVerifyingJWTsLoadConfigWithOIDC guards the regression where apps
// that verify bearer tokens loaded config with config.FromEnv and got their
// JWKS only through a side effect. Each of these files must build its config
// with oidcboot.Load.
func TestAppsVerifyingJWTsLoadConfigWithOIDC(t *testing.T) {
	files := []string{
		"apps/matching/cmd/main.go",
		"apps/ats/cmd/main.go",
		"apps/crawler/cmd/main.go",
		"apps/calendar/cmd/main.go",
		"apps/api/cmd/main.go", // the flag route verifies with the main service's security manager
		"apps/api/cmd/sources_admin.go",
	}
	for _, f := range files {
		t.Run(f, func(t *testing.T) {
			src, err := os.ReadFile(filepath.Join("..", "..", f))
			require.NoError(t, err)
			code := string(src)
			require.False(t, strings.Contains(code, "FromEnv["),
				"%s must not load config with FromEnv; use oidcboot.Load so JWKS is loaded before the service is built", f)
			require.True(t, strings.Contains(code, "oidcboot.Load["),
				"%s must load config with oidcboot.Load", f)
		})
	}
}
