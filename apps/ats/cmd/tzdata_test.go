package main

import (
	"os/exec"
	"slices"
	"strings"
	"testing"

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
