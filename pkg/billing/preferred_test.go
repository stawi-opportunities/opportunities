package billing_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/billing"
)

func TestOfferedCurrencies(t *testing.T) {
	t.Parallel()
	cases := []struct {
		country string
		want    []string
	}{
		{"KE", []string{"KES", "USD"}},
		{"GH", []string{"GHS", "USD"}},
		{"NG", []string{"NGN", "USD"}},
		{"ZA", []string{"USD"}},
		{"US", []string{"USD"}},
		{"", []string{"USD"}},
	}
	for _, tc := range cases {
		require.Equal(t, tc.want, billing.OfferedCurrencies(tc.country), tc.country)
		for _, c := range tc.want {
			require.True(t, billing.CurrencyOffered(tc.country, c))
		}
	}
	require.False(t, billing.CurrencyOffered("US", "KES"))
	require.True(t, billing.CurrencyOffered("ke", " usd "))
}
