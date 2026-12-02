package crawlaccept_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/crawlaccept"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
)

func TestHoldReason(t *testing.T) {
	tests := []struct {
		name, title, description, want string
	}{
		{"registration fee", "House help needed", "Good pay. Registration fee Ksh 500 payable on interview.", crawlaccept.HoldFee},
		{"pay to apply", "Drivers wanted", "Pay Ksh 1,000 to apply and secure your slot.", crawlaccept.HoldFee},
		{"send mpesa", "Watchman", "Night shift watchman. Send Ksh 300 via Mpesa to 0712345678.", crawlaccept.HoldFee},
		{"lipa ada swahili", "Mpishi anahitajika", "Tunatafuta mpishi Nairobi. Lipa ada ya usajili 500.", crawlaccept.HoldFee},
		{"ada ya usajili", "Kazi ya shamba", "Kazi ya shamba Nyeri, ada ya usajili inahitajika.", crawlaccept.HoldFee},
		{"processing fee", "Cleaners", "Cleaners for hotels in Dubai, processing fee required.", crawlaccept.HoldFee},
		{"mlm", "Sales agents", "Join our network marketing team and be your own boss.", crawlaccept.HoldMLM},
		{"only a phone number", "Job", "Call 0712345678 now for details", crawlaccept.HoldPhoneOnly},
		{"only a phone, swahili", "Kazi", "Piga simu 0722 123 456 sasa", crawlaccept.HoldPhoneOnly},

		{"denied fee", "Security Guards", "Security guards needed in Kisumu. NB: We do not charge any registration fee.", ""},
		{"no fee swahili", "Askari", "Askari wanahitajika Mombasa. Hakuna ada ya usajili.", ""},
		{"ad with a phone and the work", "Cook", "Tunatafuta mpishi Nairobi, mshahara 15,000, piga 0712345678", ""},
		{"one-line ad", "Watchman", "Watchman needed, night shift, Kisumu", ""},
		{"professional job", "Accountant", "Prepare monthly accounts; medical cover and pension.", ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, crawlaccept.HoldReason(tc.title, tc.description))
		})
	}
}

// Accept keeps a suspected scam (it is held, not rejected) and marks it;
// other kinds' fees (a tender's document fee) are not scams.
func TestAccept_MarksSuspectedScamsForHolding(t *testing.T) {
	t.Parallel()
	res := crawlaccept.Accept(crawlaccept.Input{Opp: domain.ExternalOpportunity{
		Kind: "job", Title: "House help needed",
		Description: "House help needed in Kileleshwa. Registration fee Ksh 500.",
		SourceURL:   "https://board.example.com/ads/scam-1",
	}, Source: testSource(), Kinds: jobRegistry(t)})
	require.Nil(t, res.Rejected)
	require.Equal(t, crawlaccept.HoldFee, res.Accepted.HoldReason)
	_, public := res.Accepted.Attributes["hold_reason"]
	require.False(t, public, "the hold reason is not a public attribute")

	ok := crawlaccept.Accept(crawlaccept.Input{Opp: domain.ExternalOpportunity{
		Kind: "job", Title: "Watchman", Description: "Watchman needed, night shift, Kisumu",
		SourceURL: "https://board.example.com/ads/w",
	}, Source: testSource(), Kinds: jobRegistry(t)})
	require.Empty(t, ok.Accepted.HoldReason)
}
