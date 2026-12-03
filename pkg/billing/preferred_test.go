package billing_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/billing"
)

// A preferred currency is the default of a checkout that names none, only
// where the payer's country is offered it; an explicit currency wins and
// is still validated.
func TestChoosePrice(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, country, requested, preferred string
		wantCurrency                        string
		wantPreferred                       bool
		wantErr                             error
	}{
		{"Kenyan prefers USD", "KE", "", "USD", "USD", true, nil},
		{"Kenyan prefers KES", "KE", "", "kes", "KES", true, nil},
		{"Kenyan, no preference", "KE", "", "", "KES", false, nil},
		{"US visitor prefers KES: not offered, USD default", "US", "", "KES", "USD", false, nil},
		{"Nigerian prefers USD: not offered (card in NGN)", "NG", "", "USD", "NGN", false, nil},
		{"Kenyan prefers USD, asks for KES", "KE", "KES", "USD", "KES", false, nil},
		{"Kenyan asks for USD", "KE", "usd", "", "USD", false, nil},
		{"explicit currency not offered", "ZA", "USD", "ZAR", "", false, billing.ErrCurrencyNotOffered},
		{"unknown preference", "KE", "", "EUR", "KES", false, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := billing.ChoosePrice(starterPlan(t), tc.country, tc.requested, tc.preferred)
			if tc.wantErr != nil {
				require.ErrorIs(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.wantCurrency, got.Currency)
			require.Equal(t, tc.wantPreferred, got.Preferred)
			require.Positive(t, got.AmountMinor)
		})
	}
}

func TestOfferedCurrencies(t *testing.T) {
	t.Parallel()
	cases := []struct {
		country string
		want    []string
	}{
		{"KE", []string{"KES", "USD"}},
		{"GH", []string{"GHS", "USD"}},
		{"NG", []string{"NGN"}},
		{"ZA", []string{"ZAR"}},
		{"US", []string{"USD"}},
		{"", []string{"USD"}},
	}
	for _, tc := range cases {
		var got []string
		for _, p := range billing.OfferedCurrencies(tc.country) {
			got = append(got, p.Currency)
		}
		require.Equal(t, tc.want, got, tc.country)
		for _, c := range tc.want {
			require.True(t, billing.CurrencyOffered(tc.country, c))
		}
	}
	require.False(t, billing.CurrencyOffered("US", "KES"))
	require.True(t, billing.CurrencyOffered("ke", " usd "))
}
