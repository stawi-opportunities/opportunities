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

// The runtime image may ship no zoneinfo, so this binary must embed the tz
// database through its blank time/tzdata import.

func TestBinaryLinksEmbeddedTZData(t *testing.T) {
	out, err := exec.CommandContext(t.Context(), "go", "list", "-deps", ".").Output()
	require.NoError(t, err, "go list -deps")
	require.True(t, slices.Contains(strings.Fields(string(out)), "time/tzdata"),
		"binary must import time/tzdata so time.LoadLocation works without system zoneinfo")
}

func TestLoadLocation_AfricanZonesWithoutZONEINFO(t *testing.T) {
	t.Setenv("ZONEINFO", "")
	require.NoError(t, os.Unsetenv("ZONEINFO"))

	for _, name := range []string{"Africa/Johannesburg", "Africa/Nairobi", "Africa/Lagos"} {
		t.Run(name, func(t *testing.T) {
			loc, err := time.LoadLocation(name)
			require.NoError(t, err)
			require.Equal(t, name, loc.String())
		})
	}
}
