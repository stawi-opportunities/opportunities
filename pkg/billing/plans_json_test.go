package billing_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/billing"
	"github.com/stawi-opportunities/opportunities/ui"
)

// publicProduct is one product as ui/data/plans.json shows it.
type publicProduct struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Price    int      `json:"price"`
	USDCents int      `json:"usdCents"`
	Interval string   `json:"interval"`
	Features []string `json:"features"`
}

// The public pages (pricing cards, Product JSON-LD, FAQ) read their prices
// from ui/data/plans.json; checkout charges pkg/billing's catalog. A price
// shown to the visitor must be the price charged.
func TestPlansJSON_MatchesCatalog(t *testing.T) {
	t.Parallel()
	var doc struct {
		Currency  string          `json:"currency"`
		Plans     []publicProduct `json:"plans"`
		ATSReport publicProduct   `json:"atsReport"`
	}
	require.NoError(t, json.Unmarshal(ui.PlansJSON, &doc))
	require.Equal(t, "USD", doc.Currency)

	catalog := billing.Catalog()
	require.Len(t, doc.Plans, len(catalog), "plans.json lists exactly the sellable plans")

	check := func(t *testing.T, got publicProduct, want billing.Plan) {
		t.Helper()
		require.Equal(t, string(want.ID), got.ID)
		require.Equal(t, want.Name, got.Name, "%s: name", want.ID)
		require.Equal(t, want.Amount, got.Price, "%s: price", want.ID)
		require.Equal(t, want.USDCents, got.USDCents, "%s: usd cents", want.ID)
		require.Equal(t, want.Currency, doc.Currency, "%s: currency", want.ID)
		require.Equal(t, want.Interval, got.Interval, "%s: interval", want.ID)
		require.NotEmpty(t, got.Features, "%s: features", want.ID)
	}
	for i, want := range catalog {
		t.Run(string(want.ID), func(t *testing.T) { check(t, doc.Plans[i], want) })
	}
	t.Run("ats_report", func(t *testing.T) {
		want := billing.ATSReportProduct()
		got := doc.ATSReport
		require.Equal(t, string(want.ID), got.ID)
		require.Equal(t, want.Amount, got.Price)
		require.Equal(t, want.USDCents, got.USDCents)
		require.Equal(t, want.Interval, got.Interval)
	})
}
