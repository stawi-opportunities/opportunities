package billing_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/billing"
	"github.com/stawi-opportunities/opportunities/ui"
)

// The posting prices come from ui/data/plans.json; the owner's starting
// prices (2026-12-03) are what it holds.
func TestPostingCatalog_IsPlansJSON(t *testing.T) {
	t.Parallel()
	c, err := billing.ParsePostingCatalog(ui.PlansJSON)
	require.NoError(t, err)
	require.Equal(t, c, billing.Posting())
	require.Equal(t, 7, c.FreePostDays)
	require.Equal(t, []int{7, 14, 30}, c.PostDays())
}

func TestPostingCatalog_PackPrice(t *testing.T) {
	t.Parallel()
	c := billing.Posting()
	cases := []struct {
		days, posts, cents int
	}{
		{7, 1, 500}, {14, 1, 800}, {30, 1, 1200},
		// 5 posts at 15% off.
		{7, 5, 2125}, {14, 5, 3400}, {30, 5, 5100},
		// 10 posts at 25% off.
		{7, 10, 3750}, {14, 10, 6000}, {30, 10, 9000},
	}
	for _, tc := range cases {
		got, ok := c.PackPrice(tc.days, tc.posts)
		require.True(t, ok, "%d×%dd", tc.posts, tc.days)
		require.Equal(t, tc.cents, got, "%d×%dd", tc.posts, tc.days)
		p, ok := billing.PostingProductByID(billing.PostingProductID(tc.days, tc.posts))
		require.True(t, ok)
		require.Equal(t, tc.cents, p.USDCents)
		require.Equal(t, tc.days, p.Days)
		require.Equal(t, tc.posts, p.Posts)
		require.Equal(t, "once", p.Interval)
	}
	for _, bad := range [][2]int{{21, 1}, {7, 3}, {0, 1}, {7, 0}} {
		_, ok := c.PackPrice(bad[0], bad[1])
		require.False(t, ok, "%v is not on sale", bad)
	}
}

// Every pack is cheaper per post than buying the posts one at a time.
func TestPostingCatalog_PacksAreCheaper(t *testing.T) {
	t.Parallel()
	for _, p := range billing.Posting().Products() {
		if p.Posts == 1 {
			continue
		}
		single, _ := billing.Posting().PackPrice(p.Days, 1)
		require.Less(t, p.USDCents, single*p.Posts, p.ID)
	}
}

func TestPostingProducts_AreOneTime(t *testing.T) {
	t.Parallel()
	products := billing.Posting().Products()
	require.Len(t, products, 9)
	for _, p := range products {
		require.True(t, billing.IsOneTimeProduct(p.ID), p.ID)
		require.True(t, billing.IsPostingProduct(p.ID), p.ID)
		got, ok := billing.ProductByID(p.ID)
		require.True(t, ok, p.ID)
		require.Equal(t, p.USDCents, got.USDCents)
		_, sub := billing.PlanByID(p.ID)
		require.False(t, sub, "%s is not a subscription plan", p.ID)
	}
	require.Equal(t, billing.ProductATSReport, billing.ATSReportProduct().ID)
	require.False(t, billing.IsPostingProduct(billing.ProductATSReport))
	require.False(t, billing.IsPostingProduct("post_21d"))
}

func TestParsePostingCatalog_Rejects(t *testing.T) {
	t.Parallel()
	for name, doc := range map[string]string{
		"missing":       `{}`,
		"no free days":  `{"posting":{"freePostDays":0,"durations":[{"days":7,"usdCents":500}]}}`,
		"no durations":  `{"posting":{"freePostDays":7,"durations":[]}}`,
		"zero price":    `{"posting":{"freePostDays":7,"durations":[{"days":7,"usdCents":0}]}}`,
		"dup duration":  `{"posting":{"freePostDays":7,"durations":[{"days":7,"usdCents":500},{"days":7,"usdCents":600}]}}`,
		"pack of one":   `{"posting":{"freePostDays":7,"durations":[{"days":7,"usdCents":500}],"packs":[{"posts":1,"discountPercent":10}]}}`,
		"free pack":     `{"posting":{"freePostDays":7,"durations":[{"days":7,"usdCents":500}],"packs":[{"posts":5,"discountPercent":100}]}}`,
		"not json":      `{`,
		"free not sold": `{"posting":{"freePostDays":5,"durations":[{"days":7,"usdCents":500}]}}`,
		"negative disc": `{"posting":{"freePostDays":7,"durations":[{"days":7,"usdCents":500}],"packs":[{"posts":5,"discountPercent":-1}]}}`,
	} {
		_, err := billing.ParsePostingCatalog([]byte(doc))
		require.Error(t, err, name)
	}
}
