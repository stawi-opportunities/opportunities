package business

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/billing"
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

// A posting checkout is priced as the seeker products are once the mobile
// money capability is known: local only for a poster mobile money can
// charge, else card in USD (one tap for an email-only poster); without the
// capability, the country's local price as before.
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
		{"no capability: the local price", nil, emailOnly, "KE", "", "KES", 465000},
		{"Kenyan phone mobile money serves: KES", keMoMo, kePhone, "KE", "", "KES", 465000},
		{"Kenyan with email only: card in USD", keMoMo, emailOnly, "KE", "", "USD", 3600},
		{"mobile money down: card in USD", fixedMobileMoney{}, kePhone, "KE", "", "USD", 3600},
		{"Nigeria before pawaPay lists it: card in USD", keMoMo, VerifiedContacts{Phones: []string{"+2348031234567"}}, "NG", "", "USD", 3600},
		{"asked for USD", keMoMo, kePhone, "KE", "USD", "USD", 3600},
		{"elsewhere: USD", keMoMo, kePhone, "FR", "", "USD", 3600},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := &Service{Deps: Deps{MobileMoney: tc.mm, Emails: fixedContacts{v: tc.contacts}}}
			got, err := s.postPrice(context.Background(), "prof_1", product.Plan, tc.country, tc.ask)
			require.NoError(t, err)
			require.Equal(t, tc.wantCurrency, got.Currency)
			require.Equal(t, tc.wantMinor, got.AmountMinor, "3 jobs × 1 month, one payment")
		})
	}

	s := &Service{Deps: Deps{MobileMoney: keMoMo, Emails: fixedContacts{err: errors.New("profile down")}}}
	_, err := s.postPrice(context.Background(), "prof_1", product.Plan, "KE", "")
	require.Error(t, err, "an unknown reach is not guessed")
	s = &Service{Deps: Deps{MobileMoney: keMoMo, Emails: fixedContacts{v: kePhone}}}
	_, err = s.postPrice(context.Background(), "prof_1", product.Plan, "KE", "UGX")
	require.ErrorIs(t, err, billing.ErrCurrencyNotOffered)
}
