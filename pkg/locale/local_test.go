package locale

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCurrency(t *testing.T) {
	for code, want := range map[string]string{
		"DE": "EUR", "US": "USD", "IN": "INR", "BR": "BRL", "KE": "KES", "gb": "GBP", "PH": "PHP", "MX": "MXN",
		"HR": "EUR", "BG": "EUR", "ZW": "USD", "VE": "VES", "XX": "", "": "",
	} {
		require.Equal(t, want, Currency(code), code)
	}
}

func TestZone(t *testing.T) {
	for code, want := range map[string]string{
		"DE": "Europe/Berlin", "US": "America/New_York", "IN": "Asia/Kolkata", "BR": "America/Sao_Paulo",
		"AU": "Australia/Sydney", "KE": "Africa/Nairobi",
	} {
		require.NotNil(t, Zone(code), code)
		require.Equal(t, want, Zone(code).String())
	}
	require.Nil(t, Zone("XX"))
}

// Every country has a currency and a zone, so nobody falls back to another
// country's.
func TestEveryCountryHasACurrencyAndAZone(t *testing.T) {
	for code := range regionByCountry {
		require.Len(t, Currency(code), 3, code)
		require.NotNil(t, Zone(code), code)
	}
}
