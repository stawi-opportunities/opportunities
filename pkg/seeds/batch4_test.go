package seeds

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// Batch 4: the classified-style boards (Opportunities for Young Kenyans and
// the Corporate Staffing driver, security, hotel and technician categories)
// are informal; the government portals, NGO and professional boards are not.
func TestBatch4InformalBoards(t *testing.T) {
	informal := map[string]bool{
		"https://opportunitiesforyoungkenyans.co.ke":                             true,
		"https://www.corporatestaffing.co.ke/category/driver-jobs-in-kenya/":     true,
		"https://www.corporatestaffing.co.ke/category/security-jobs-in-kenya/":   true,
		"https://www.corporatestaffing.co.ke/category/hotel-jobs-in-kenya/":      true,
		"https://www.corporatestaffing.co.ke/category/technician-jobs-in-kenya/": true,
	}
	seen := 0
	for _, s := range loadRepoSeeds(t) {
		if !strings.Contains(s.file, "batch4") {
			continue
		}
		seen++
		require.Equalf(t, informal[s.BaseURL], s.Informal, "%s: informal", s.BaseURL)
	}
	require.Greater(t, seen, len(informal))
}
