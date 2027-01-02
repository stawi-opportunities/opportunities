package trustagedefs_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestShippedMatchingSweepDefinitions(t *testing.T) {
	defs := []struct {
		file string
		path string
		cron string
	}{
		{"matches-alert-outbox-sweep.json", "/_admin/matches/alerts/sweep", "* * * * *"},
		{"candidates-placement-reembed-sweep.json", "/_admin/candidates/placement-reembed/sweep", "* * * * *"},
		{"candidates-cv-structure-reaper.json", "/_admin/cv/structure/reap", "*/5 * * * *"},
		{"candidates-reembed-sweep.json", "/_admin/candidates/reembed/sweep", "* * * * *"},
	}
	for _, tc := range defs {
		t.Run(tc.file, func(t *testing.T) {
			raw, err := os.ReadFile(filepath.Join("..", "..", "definitions", "trustage", tc.file))
			require.NoError(t, err)
			var def struct {
				Steps []struct {
					Call struct {
						Input struct {
							URL    string `json:"url"`
							Method string `json:"method"`
						} `json:"input"`
					} `json:"call"`
				} `json:"steps"`
				Schedules []struct {
					CronExpr string `json:"cron_expr"`
					Timezone string `json:"timezone"`
				} `json:"schedules"`
			}
			require.NoError(t, json.Unmarshal(raw, &def))
			require.Len(t, def.Steps, 1)
			require.Equal(t, "POST", def.Steps[0].Call.Input.Method)
			require.Contains(t, def.Steps[0].Call.Input.URL, tc.path)
			require.Len(t, def.Schedules, 1)
			require.Equal(t, tc.cron, def.Schedules[0].CronExpr)
			require.Equal(t, "UTC", def.Schedules[0].Timezone)
		})
	}
}
