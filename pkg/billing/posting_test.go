package billing_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/billing"
	"github.com/stawi-opportunities/opportunities/ui"
)

// The posting prices come from ui/data/plans.json: the owner's price list
// of 2026-12-19 (USD 13 a post-month, USD 7 for 14 days, no volume
// discount, a free 7-day first post).
func TestPostingCatalog_IsPlansJSON(t *testing.T) {
	t.Parallel()
	c, err := billing.ParsePostingCatalog(ui.PlansJSON)
	require.NoError(t, err)
	require.Equal(t, c, billing.Posting())
	require.Equal(t, 7, c.FreePostDays)
	require.Equal(t, 10, c.MaxPosts)
	require.Equal(t, []int{14, 30, 60, 90}, c.PostDays())
}

// One purchase is posts × periods × the unit price, paid once: the cart
// math the checkout charges.
func TestPostingCatalog_PostPrice(t *testing.T) {
	t.Parallel()
	c := billing.Posting()
	cases := []struct {
		name               string
		days, posts, cents int
		periods            int
	}{
		{"1 job × 1 month", 30, 1, 1300, 1},
		{"1 job × 3 months", 90, 1, 3900, 3},
		{"3 jobs × 1 month", 30, 3, 3900, 1},
		{"3 jobs × 3 months", 90, 3, 11700, 3},
		{"2 jobs × 2 months", 60, 2, 5200, 2},
		{"1 job × 14 days", 14, 1, 700, 1},
		{"4 jobs × 14 days", 14, 4, 2800, 1},
		{"10 jobs × 14 days", 14, 10, 7000, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, ok := c.PostPrice(tc.days, tc.posts)
			require.True(t, ok)
			require.Equal(t, tc.cents, got)
			p, ok := billing.PostingProductByID(billing.PostingProductID(tc.days, tc.posts))
			require.True(t, ok)
			require.Equal(t, tc.cents, p.USDCents)
			require.Equal(t, tc.days, p.Days)
			require.Equal(t, tc.posts, p.Posts)
			require.Equal(t, tc.periods, p.Periods)
			require.Equal(t, tc.posts*tc.periods, p.Units())
			require.Equal(t, "once", p.Interval)
			require.Equal(t, billing.RecurrenceOneTime, p.Recurrence)
		})
	}
	for _, bad := range [][2]int{{7, 1}, {21, 1}, {28, 1}, {120, 1}, {0, 1}, {30, 0}, {30, 11}, {-30, 1}} {
		_, ok := c.PostPrice(bad[0], bad[1])
		require.False(t, ok, "%v is not on sale", bad)
		if bad[1] >= 1 {
			_, ok = billing.PostingProductByID(billing.PostingProductID(bad[0], bad[1]))
			require.False(t, ok, "%v is not on sale", bad)
		}
	}
}

// What a product id grants is read from the id, on sale or not, so a
// purchase from the earlier price list (a 7-day post, a pack of 5) is still
// granted and refunded; nonsense ids grant nothing.
func TestParsePostingProductID(t *testing.T) {
	t.Parallel()
	cases := []struct {
		id          billing.PlanID
		days, posts int
		ok          bool
	}{
		{"post_30d", 30, 1, true},
		{"post_90d", 90, 1, true},
		{"post_30d_x3", 30, 3, true},
		{" POST_14d_x4 ", 14, 4, true},
		{"post_7d", 7, 1, true},
		{"post_7d_x5", 7, 5, true},
		{"post_14d_x10", 14, 10, true},
		{"post_0d", 0, 0, false},
		{"post_30d_x0", 0, 0, false},
		{"post_30d_x1", 30, 1, true},
		{"post_400d", 0, 0, false},
		{"post_30d_x99", 0, 0, false},
		{"post_030d", 0, 0, false},
		{"post_30", 0, 0, false},
		{"post_30d_x3_x2", 0, 0, false},
		{"ats_report", 0, 0, false},
		{"starter", 0, 0, false},
	}
	for _, tc := range cases {
		days, posts, ok := billing.ParsePostingProductID(tc.id)
		require.Equal(t, tc.ok, ok, tc.id)
		require.Equal(t, tc.days, days, tc.id)
		require.Equal(t, tc.posts, posts, tc.id)
		require.Equal(t, tc.ok, billing.IsPostingProduct(tc.id), tc.id)
		if tc.ok {
			require.True(t, billing.IsOneTimeProduct(tc.id), "%s: a posting product is one-time", tc.id)
		}
	}
}

// The listed products are the one-post price of every length on sale.
func TestPostingProducts_AreOnePostPerLength(t *testing.T) {
	t.Parallel()
	products := billing.Posting().Products()
	require.Len(t, products, 4)
	want := map[billing.PlanID]int{"post_14d": 700, "post_30d": 1300, "post_60d": 2600, "post_90d": 3900}
	for _, p := range products {
		require.Equal(t, 1, p.Posts)
		require.Equal(t, want[p.ID], p.USDCents, p.ID)
		got, ok := billing.ProductByID(p.ID)
		require.True(t, ok, p.ID)
		require.Equal(t, p.USDCents, got.USDCents)
		_, sub := billing.PlanByID(p.ID)
		require.False(t, sub, "%s is not a subscription plan", p.ID)
	}
	require.Equal(t, "Job post, 3 months", products[3].Name)
	several, ok := billing.ProductByID("post_30d_x3")
	require.True(t, ok)
	require.Equal(t, "3 job posts, 1 month each", several.Name)
	require.Equal(t, billing.ProductATSReport, billing.ATSReportProduct().ID)
	require.False(t, billing.IsPostingProduct(billing.ProductATSReport))
	_, legacyOnSale := billing.ProductByID("post_7d_x5")
	require.False(t, legacyOnSale, "the earlier packs are not sold")
}

func TestParsePostingCatalog_Rejects(t *testing.T) {
	t.Parallel()
	for name, doc := range map[string]string{
		"missing":         `{}`,
		"no free days":    `{"posting":{"freePostDays":0,"maxPosts":10,"durations":[{"days":14,"usdCents":800,"maxPeriods":1}]}}`,
		"no max posts":    `{"posting":{"freePostDays":7,"durations":[{"days":14,"usdCents":800,"maxPeriods":1}]}}`,
		"huge max posts":  `{"posting":{"freePostDays":7,"maxPosts":51,"durations":[{"days":14,"usdCents":800,"maxPeriods":1}]}}`,
		"no durations":    `{"posting":{"freePostDays":7,"maxPosts":10,"durations":[]}}`,
		"zero price":      `{"posting":{"freePostDays":7,"maxPosts":10,"durations":[{"days":14,"usdCents":0,"maxPeriods":1}]}}`,
		"no periods":      `{"posting":{"freePostDays":7,"maxPosts":10,"durations":[{"days":14,"usdCents":800}]}}`,
		"too long":        `{"posting":{"freePostDays":7,"maxPosts":10,"durations":[{"days":30,"usdCents":1200,"maxPeriods":13}]}}`,
		"dup duration":    `{"posting":{"freePostDays":7,"maxPosts":10,"durations":[{"days":14,"usdCents":800,"maxPeriods":1},{"days":14,"usdCents":900,"maxPeriods":1}]}}`,
		"overlap lengths": `{"posting":{"freePostDays":7,"maxPosts":10,"durations":[{"days":15,"usdCents":800,"maxPeriods":2},{"days":30,"usdCents":1200,"maxPeriods":1}]}}`,
		"not json":        `{`,
	} {
		_, err := billing.ParsePostingCatalog([]byte(doc))
		require.Error(t, err, name)
	}
}
