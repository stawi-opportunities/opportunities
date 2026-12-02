package crawlaccept_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/crawlaccept"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
)

// Informal ads (a cook, a watchman, a house help) name no employer, run to
// one line and give a phone number, not an apply link. Each is a complete
// job: it is accepted, keeps its board page as the apply URL, gets a
// category, and its pay reads as the figure written.
func TestAccept_InformalJobsWithoutEmployer(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name         string
		opp          domain.ExternalOpportunity
		wantCategory string
		wantMin      float64
		wantCurrency string
	}{
		{
			name: "swahili cook ad, phone only, pay in shillings",
			opp: domain.ExternalOpportunity{
				Kind: "job", Title: "Mpishi anahitajika",
				Description:    "Tunatafuta mpishi Nairobi, mshahara 15,000, piga 0712345678",
				SourceURL:      "https://board.example.com/ads/mpishi-1",
				LocationText:   "Nairobi",
				AmountMin:      15000,
				Currency:       "Ksh",
				AnchorLocation: &domain.Location{City: "Nairobi", Country: "KE"},
			},
			wantCategory: "hospitality",
			wantMin:      15000,
			wantCurrency: "KES",
		},
		{
			name: "one-line english watchman ad",
			opp: domain.ExternalOpportunity{
				Kind: "job", Title: "Watchman",
				Description:    "Watchman needed, night shift, Kisumu",
				SourceURL:      "https://board.example.com/ads/watchman-7",
				AnchorLocation: &domain.Location{City: "Kisumu", Country: "KE"},
			},
			wantCategory: "security",
		},
		{
			name: "house help ad",
			opp: domain.ExternalOpportunity{
				Kind: "job", Title: "House help needed",
				Description: "House help needed in Kileleshwa, live in, call 0722000111",
				SourceURL:   "https://board.example.com/ads/house-help-3",
			},
			wantCategory: "domestic-work",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			res := crawlaccept.Accept(crawlaccept.Input{Opp: tc.opp, Source: testSource(), Kinds: jobRegistry(t)})
			require.Nil(t, res.Rejected, "rejected: %+v", res.Rejected)
			require.NotNil(t, res.Accepted)
			require.Empty(t, res.Accepted.IssuingEntity)
			require.Equal(t, tc.opp.SourceURL, res.Accepted.ApplyURL, "the board page is the apply link")
			require.Equal(t, []string{tc.wantCategory}, res.Accepted.Attributes["categories"])
			require.NotEmpty(t, res.Accepted.HardKey)
			require.InDelta(t, tc.wantMin, res.Accepted.AmountMin, 1e-9)
			require.Equal(t, tc.wantCurrency, res.Accepted.Currency)
		})
	}
}

// Two house-help ads from different towns stay two listings.
func TestAccept_SameInformalTitleInTwoTownsKeepsTwoKeys(t *testing.T) {
	t.Parallel()
	key := func(town, url string) string {
		res := crawlaccept.Accept(crawlaccept.Input{Opp: domain.ExternalOpportunity{
			Kind: "job", Title: "House help needed", Description: "House help needed, live in, good pay. Call 0722000111",
			SourceURL: url, AnchorLocation: &domain.Location{City: town, Country: "KE"},
		}, Source: testSource(), Kinds: jobRegistry(t)})
		require.Nil(t, res.Rejected)
		return res.Accepted.HardKey
	}
	require.NotEqual(t, key("Nakuru", "https://board.example.com/ads/1"), key("Eldoret", "https://board.example.com/ads/2"))
}

// Very short texts are still not jobs.
func TestAccept_RejectsDescriptionBelowOneLine(t *testing.T) {
	t.Parallel()
	res := crawlaccept.Accept(crawlaccept.Input{Opp: domain.ExternalOpportunity{
		Kind: "job", Title: "Cook", Description: "Cook needed", SourceURL: "https://board.example.com/ads/c",
	}, Source: testSource(), Kinds: jobRegistry(t)})
	require.NotNil(t, res.Rejected)
	require.Equal(t, "missing_description", res.Rejected.Reason)
}
