package placement_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/chatagentclient"
	"github.com/stawi-opportunities/opportunities/pkg/placement"
)

// A seeker's own Markdown CV uses the same headings as generated sections.
var markdownCV = `# Jane Wanjiru
Nairobi, Kenya · jane@example.com

## Summary
Chartered accountant with eight years of experience in audit, IFRS reporting
and treasury for listed companies in East Africa.

## Experience
### Senior Accountant, Acme Holdings (2020–2026)
- Led month-end close for 14 entities; cut close time from 10 to 6 days.
- Owned IFRS 16 lease accounting and the external audit relationship.

### Accountant, Beta Bank (2017–2020)
- Reconciled nostro accounts and prepared regulatory returns for the CBK.

## Qualifications
- CPA (K), ACCA
- BCom Finance, University of Nairobi

## Skills
Excel, SAP FI, Power BI, IFRS, tax compliance
` + strings.Repeat("- Delivered process improvements across the finance function.\n", 30)

func TestIsGeneratedText(t *testing.T) {
	t.Parallel()
	require.Greater(t, len([]rune(markdownCV)), 2000)
	require.False(t, placement.IsGeneratedText(markdownCV), "a CV with a ## Qualifications heading is the seeker's")
	require.True(t, placement.LooksLikeCV(markdownCV))
	require.False(t, placement.IsGeneratedText("## Qualifications\n"+markdownCV), "a placement section holding a real CV")

	for _, generated := range []string{
		"# Matching persona v1\nUnified document…",
		"## Match headline\nAnalyst",
		"## Preferences (what they want)\nTarget role: Analyst",
		"(CV not yet provided)",
		"## Qualifications\n(CV not yet provided)",
		"## Qualifications\n(CV not yet provided)\nLinkedIn: https://linkedin.com/in/jane",
		"## Qualifications\n" + chatagentclient.ListingDocMarker + "\nTitle: X",
		chatagentclient.ListingDocMarker + "\nTitle: X",
	} {
		require.True(t, placement.IsGeneratedText(generated), generated)
	}
}
