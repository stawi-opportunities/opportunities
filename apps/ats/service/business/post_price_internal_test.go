package business

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/billing"
	"github.com/stawi-opportunities/opportunities/pkg/billing/billingtest"
)

type fixedMobileMoney []billing.MobileMoneyLocality

func (f fixedMobileMoney) Localities(context.Context) []billing.MobileMoneyLocality { return f }

type fixedContacts struct {
	v   VerifiedContacts
	err error
}

func (f fixedContacts) VerifiedContacts(context.Context, string) (VerifiedContacts, error) {
	return f.v, f.err
}

// marketsOf charges mobile money where mm collects, at the rates of
// billingtest.
func marketsOf(mm billing.MobileMoneyCapability) billing.Markets {
	return billing.Markets{Rates: billingtest.Rates(), MobileMoney: mm}
}

func asking(country, currency, rateID string) context.Context {
	return billing.WithPayer(context.Background(), billing.Payer{Country: country, Currency: currency, RateID: rateID})
}

// A posting checkout is priced as the seeker products are: local only for a
// poster mobile money can charge, else card in USD (one tap for an
// email-only poster).
func TestPostPrice_ChargesWhatAMethodCanCollect(t *testing.T) {
	kePhone := VerifiedContacts{Phones: []string{"0712345678"}}
	emailOnly := VerifiedContacts{Emails: []string{"a@b.test"}}
	keMoMo := fixedMobileMoney{{Country: "KE", Prefix: "254", Currencies: []string{"KES"}}}
	product, ok := billing.PostingProductByID("post_30d_x3")
	require.True(t, ok)

	cases := []struct {
		name         string
		mm           billing.MobileMoneyCapability
		contacts     VerifiedContacts
		country, ask string
		wantCurrency string
		wantMinor    int64
	}{
		{"no capability: card in USD", nil, kePhone, "KE", "", "USD", 3900},
		{"Kenyan phone mobile money serves: KES", keMoMo, kePhone, "KE", "", "KES", 507900},
		{"Kenyan with email only: card in USD", keMoMo, emailOnly, "KE", "", "USD", 3900},
		{"mobile money down: card in USD", fixedMobileMoney{}, kePhone, "KE", "", "USD", 3900},
		{"Nigeria before pawaPay lists it: card in USD", keMoMo, VerifiedContacts{Phones: []string{"+2348031234567"}}, "NG", "", "USD", 3900},
		{"asked for USD", keMoMo, kePhone, "KE", "USD", "USD", 3900},
		{"elsewhere: USD", keMoMo, kePhone, "FR", "", "USD", 3900},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := &Service{Deps: Deps{Markets: marketsOf(tc.mm), Emails: fixedContacts{v: tc.contacts}}}
			got, err := s.postPrice(asking(tc.country, tc.ask, ""), "prof_1", product.Plan)
			require.NoError(t, err)
			require.Equal(t, tc.wantCurrency, got.Currency)
			require.Equal(t, tc.wantMinor, got.AmountMinor, "3 jobs × 1 month, one payment")
		})
	}

	s := &Service{Deps: Deps{Markets: marketsOf(keMoMo), Emails: fixedContacts{err: errors.New("profile down")}}}
	_, err := s.postPrice(asking("KE", "", ""), "prof_1", product.Plan)
	require.Error(t, err, "an unknown reach is not guessed")
	s = &Service{Deps: Deps{Markets: marketsOf(keMoMo), Emails: fixedContacts{v: kePhone}}}
	_, err = s.postPrice(asking("KE", "UGX", ""), "prof_1", product.Plan)
	require.ErrorIs(t, err, billing.ErrCurrencyNotOffered)

	// A poster shown an amount that cannot be charged any more gets the new
	// one back with the payment; the page shows it before they pay.
	price, err := s.postPrice(asking("KE", "KES", "r-long-gone"), "prof_1", product.Plan)
	require.NoError(t, err)
	require.Equal(t, int64(507900), price.AmountMinor)
	require.Equal(t, billingtest.RateID, price.Rate.RateID)
	s.Markets.Rates = nil
	price, err = s.postPrice(asking("KE", "KES", billingtest.RateID), "prof_1", product.Plan)
	require.NoError(t, err)
	require.Equal(t, "USD", price.Currency, "no usable rate: card in US dollars, never a guess")
}

// The public price list: local prices with the rate they were worked out at
// where mobile money can charge the poster; else US dollars, with the rate
// that tells roughly what they are worth.
func TestPostingPrices_Rate(t *testing.T) {
	keMoMo := fixedMobileMoney{{Country: "KE", Prefix: "254", Currencies: []string{"KES"}}}
	s := &Service{Deps: Deps{Markets: marketsOf(keMoMo)}}
	for country, want := range map[string]struct {
		price, rate string
	}{"KE": {"KES", "KES"}, "DE": {"USD", "EUR"}, "JP": {"USD", "JPY"}, "US": {"USD", ""}, "": {"USD", ""}, "UG": {"USD", "UGX"}} {
		prices, rate := s.PostingPrices(context.Background(), country)
		require.Equal(t, want.price, prices["post_14d"].Currency, country)
		require.Equal(t, want.rate, rate.Currency, country)
	}
}
