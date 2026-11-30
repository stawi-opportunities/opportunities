package seeds

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTermsForbidCrawling(t *testing.T) {
	cases := []struct {
		url  string
		want bool
	}{
		{"https://www.jobberman.com", true},
		{"https://jobberman.com/jobs", true},
		{"https://www.jobberman.com.gh", true},
		{"https://www.brightermonday.co.ke", true},
		{"https://WWW.BrighterMonday.co.ug/", true},
		{"https://careers.brightermonday.co.ke.", true},
		{"https://notjobberman.com", false},
		{"https://jobberman.com.evil.test", false},
		{"https://www.myjobmag.com", false},
		{"", false},
		{"::not a url", false},
	}
	for _, c := range cases {
		assert.Equal(t, c.want, TermsForbidCrawling(c.url), c.url)
	}
}

// The repo's own seed files mark every terms-forbidden board paused, so the
// files say what the loader enforces.
func TestRepoSeeds_TermsForbiddenBoardsArePaused(t *testing.T) {
	root := filepath.Join("..", "..", "seeds")
	seen := map[string]bool{}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
		require.NoError(t, walkErr)
		if d.IsDir() || !strings.EqualFold(filepath.Ext(path), ".json") {
			return nil
		}
		data, err := os.ReadFile(path)
		require.NoError(t, err)
		var entries []SeedEntry
		require.NoError(t, json.Unmarshal(data, &entries), path)
		for _, e := range entries {
			if !TermsForbidCrawling(e.BaseURL) {
				continue
			}
			seen[e.BaseURL] = true
			assert.Equal(t, "paused", e.Status, "%s: %s (%s) must be paused", path, e.BaseURL, e.SourceType)
		}
		return nil
	})
	require.NoError(t, err)
	assert.Len(t, seen, 7, "all seven boards (Jobberman, BrighterMonday, LinkedIn, Indeed, Ethiojobs) are still in the seeds: %v", seen)
}
