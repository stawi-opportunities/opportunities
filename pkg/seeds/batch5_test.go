package seeds

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// Batch 5 (2026-12-02): Mabumbe is a general board whose posts are mostly
// salaried professional roles, KEMRI and MSF are employers' own portals,
// and Recruitee is an ATS: none is a classified-style informal board. The
// informal candidate of the batch, The Ugandan Jobline, is not seeded
// (its terms forbid reuse).
func TestBatch5SeedsAreFormalBoards(t *testing.T) {
	seen := 0
	for _, s := range loadRepoSeeds(t) {
		if !strings.Contains(s.file, "batch5") && !strings.HasSuffix(s.file, "recruitee-africa.json") {
			continue
		}
		seen++
		require.Falsef(t, s.Informal, "%s: informal", s.BaseURL)
		require.NotContains(t, s.BaseURL, "theugandanjobline")
	}
	require.Equal(t, 4, seen)
}
