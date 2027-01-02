package trustagedefs_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestShippedTransparencySnapshotDefinition(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "definitions", "trustage", "transparency-snapshot.json"))
	require.NoError(t, err)
	var def struct {
		Name  string `json:"name"`
		Steps []struct {
			Call struct {
				Input struct {
					URL    string         `json:"url"`
					Method string         `json:"method"`
					Auth   map[string]any `json:"auth"`
				} `json:"input"`
			} `json:"call"`
		} `json:"steps"`
		Schedules []struct {
			CronExpr string `json:"cron_expr"`
			Timezone string `json:"timezone"`
		} `json:"schedules"`
	}
	require.NoError(t, json.Unmarshal(raw, &def))
	require.Equal(t, "opportunities.transparency.snapshot", def.Name)
	require.Len(t, def.Steps, 1)
	require.Equal(t, "POST", def.Steps[0].Call.Input.Method)
	require.Equal(t, "http://opportunities-matching.${NAMESPACE}.svc/_admin/transparency/snapshot", def.Steps[0].Call.Input.URL)
	require.Equal(t, "service", def.Steps[0].Call.Input.Auth["mode"])
	require.Len(t, def.Schedules, 1)
	require.Equal(t, "0 3 * * *", def.Schedules[0].CronExpr)
	require.Equal(t, "UTC", def.Schedules[0].Timezone)
}
