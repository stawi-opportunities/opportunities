package main

import (
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// TestMainImportsTZData guards the blank time/tzdata import in main.go: the
// runtime image may ship no zoneinfo. It checks direct imports so a
// dependency that happens to pull tzdata in cannot mask its removal.
func TestMainImportsTZData(t *testing.T) {
	out, err := exec.CommandContext(t.Context(), "go", "list", "-f", `{{join .Imports "\n"}}`, ".").Output()
	require.NoError(t, err, "go list")
	require.True(t, slices.Contains(strings.Fields(string(out)), "time/tzdata"),
		"main.go must import time/tzdata so time.LoadLocation works without system zoneinfo")
}

// TestLoadLocation_AfricanZonesWithoutZONEINFO resolves the zones pdf_adverts
// profiles use. It is decisive on hosts without system zoneinfo (e.g. the test
// binary run inside cgr.dev/chainguard/static); elsewhere system data may satisfy it.
func TestLoadLocation_AfricanZonesWithoutZONEINFO(t *testing.T) {
	t.Setenv("ZONEINFO", "") // registers restore of the original value
	require.NoError(t, os.Unsetenv("ZONEINFO"))

	for _, name := range []string{"Africa/Johannesburg", "Africa/Nairobi", "Africa/Lagos"} {
		t.Run(name, func(t *testing.T) {
			loc, err := time.LoadLocation(name)
			require.NoError(t, err)
			require.Equal(t, name, loc.String())
		})
	}
}
