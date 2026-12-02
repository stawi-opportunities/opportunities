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
		// Scams: the seeker is told to pay, a pyramid, a bare number.
		{"registration fee with amount", "House help needed", "Good pay. Registration fee of Ksh 500 payable on interview.", crawlaccept.HoldFee},
		{"registration fee amount after colon", "Cleaners", "Cleaners for hotels in Dubai. Processing fee: 3,000.", crawlaccept.HoldFee},
		{"pay amount to apply", "Drivers wanted", "Pay Ksh 1,000 to apply and secure your slot.", crawlaccept.HoldFee},
		{"send amount via mpesa", "Watchman", "Night shift watchman. Send Ksh 300 via Mpesa to 0712345678.", crawlaccept.HoldFee},
		{"applicants will pay", "Shop attendants", "Applicants will be required to pay a small fee before the interview.", crawlaccept.HoldFee},
		{"you pay", "Farm hands", "Farm hands wanted in Nyeri. You will pay a registration fee on arrival.", crawlaccept.HoldFee},
		{"lipa ada swahili", "Mpishi anahitajika", "Tunatafuta mpishi Nairobi. Lipa ada kabla ya usaili.", crawlaccept.HoldFee},
		{"ada ya usajili with amount", "Kazi ya shamba", "Kazi ya shamba Nyeri, ada ya usajili ni Ksh 500.", crawlaccept.HoldFee},
		{"fee amount beside a warning", "House help", "Registration fee 1000 payable on reporting. Beware of fake agents.", crawlaccept.HoldFee},
		{"send amount to a number", "Watchman", "Send 500 to 0712345678 to book your interview.", crawlaccept.HoldFee},
		{"tuma pesa", "Mpishi", "Tuma 300 kwa M-Pesa kupata nafasi.", crawlaccept.HoldFee},
		{"pay for uniform", "Security guard", "You will pay 500 for uniform before starting.", crawlaccept.HoldFee},
		{"tuma upate kazi", "Kazi ya ndani", "Tuma 200 upate kazi leo.", crawlaccept.HoldFee},
		{"send to secure", "Driver", "Send 1000 to secure your interview slot.", crawlaccept.HoldFee},
		{"uniform payable", "Watchman", "Uniform costs 500, payable before starting.", crawlaccept.HoldFee},
		{"bring for uniform", "Guard", "Bring 1000 for uniform on reporting day.", crawlaccept.HoldFee},
		{"kuja na ya fomu", "Kazi", "Kuja na 500 ya fomu siku ya usaili.", crawlaccept.HoldFee},
		{"refundable deposit", "House help", "A refundable deposit of 2,000 is required.", crawlaccept.HoldFee},
		{"mlm", "Sales agents", "Join our network marketing team and be your own boss.", crawlaccept.HoldMLM},
		{"only a phone number", "Job", "Call 0712345678 now for details", crawlaccept.HoldPhoneOnly},
		{"only a phone, swahili", "Kazi", "Piga simu 0722 123 456 sasa", crawlaccept.HoldPhoneOnly},

		// Fees a job handles or an employer pays, and warnings about fees.
		{"loan processing fees", "Credit Officer", "Compute and collect loan processing fees from borrowers.", ""},
		{"placement fees commission", "Recruitment Consultant", "Earn commission on placement fees from clients.", ""},
		{"booking fees", "Front Office", "Handle booking fees and guest deposits.", ""},
		{"clearance fees", "Clearing Agent", "Process customs clearance fees for importers.", ""},
		{"tuition and registration fees", "Accounts Clerk", "Reconcile tuition, registration fees and other student charges.", ""},
		{"school fees", "Bursar", "Collect school fees and registration fees each term.", ""},
		{"employer pays training", "Graduate Trainee", "The employer will pay for your training fees.", ""},
		{"warning in previous sentence", "Security Guards", "Kindly note we don't ask candidates to pay any money. Registration fee scams are common.", ""},
		{"warning, then requirements", "Askari", "Askari wanahitajika Mombasa.\n\nHakuna ada ya usajili.", ""},
		{"pay attention", "Data Clerk", "Pay attention to detail to be considered for the role.", ""},
		{"mpesa statements", "Loan Officer", "Send M-Pesa statements for the last 6 months with your application.", ""},
		{"employer states the pay", "Cook", "We pay 15,000 per month plus lunch.", ""},
		{"salary line", "Shop attendant", "Salary: pay 12,000 per month", ""},
		{"salary cue without period", "Shop attendant", "Salary: pay Ksh 12,000", ""},
		{"pay cue without period", "Cook", "Pay: Ksh 12,000", ""},
		{"pay cue then pay verb", "Cook", "Pay: pay ksh 12,000 on time", ""},
		{"mshahara cue", "Mpishi", "Mshahara: lipa 12,000", ""},
		{"employer will pay", "Cleaner", "We will pay 12,000 at month end.", ""},
		{"will pay without subject", "Watchman", "Night watchman needed. Will pay 12k.", ""},
		{"per delivery", "Rider", "Pay 500 per delivery.", ""},
		{"for each delivery", "Rider", "Pay 500 for each delivery made.", ""},
		{"commission percent", "Sales agent", "We pay 10% commission for every sale; you pay nothing.", ""},
		{"commission percent no subject", "Sales agent", "Pay 10% commission for every sale.", ""},
		{"daily pay", "Casual", "Daily pay 700.", ""},
		{"bring photos", "Guard", "Bring 2 passport photos for registration.", ""},
		{"salary payable", "Cook", "Salary 15,000 payable monthly.", ""},
		{"good pay with currency", "House help", "House help needed, good pay Ksh 15,000 per month, live in.", ""},
		{"tuma picha", "Mlinzi", "Tuma 2 picha za passport", ""},
		{"send references", "Driver", "Applicants should send 3 references and copies of certificates.", ""},
		{"send reports", "Cashier", "Cashier: count cash and you will send 2 daily reports", ""},
		{"pay attention", "Cleaner", "Candidates must pay attention to hygiene.", ""},
		{"applicants send mpesa statements", "Loan Officer", "Applicants should send M-Pesa statements for 6 months.", ""},
		{"passive income portfolios", "Investment Analyst", "Manage passive income portfolios for clients.", ""},
		{"ad with a phone and the work", "Cook", "Tunatafuta mpishi Nairobi, mshahara 15,000, piga 0712345678", ""},
		{"one-line ad", "Watchman", "Watchman needed, night shift, Kisumu", ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, crawlaccept.HoldReason(tc.title, tc.description))
		})
	}
}

// Only ads without an employer, or any ad from an informal board, are
// screened: a named company's job is not held.
func TestAccept_HoldsOnlyEmployerlessOrInformalBoardAds(t *testing.T) {
	t.Parallel()
	scam := "House help needed in Kileleshwa. Registration fee of Ksh 500."
	accept := func(src *domain.Source, company string) string {
		res := crawlaccept.Accept(crawlaccept.Input{Opp: domain.ExternalOpportunity{
			Kind: "job", Title: "House help needed", IssuingEntity: company, Description: scam,
			SourceURL: "https://board.example.com/ads/" + company,
		}, Source: src, Kinds: jobRegistry(t)})
		require.Nil(t, res.Rejected)
		_, public := res.Accepted.Attributes["hold_reason"]
		require.False(t, public, "the hold reason is not a public attribute")
		return res.Accepted.HoldReason
	}
	informal := testSource()
	informal.Informal = true

	require.Equal(t, crawlaccept.HoldFee, accept(testSource(), ""), "no employer: screened")
	require.Equal(t, crawlaccept.HoldFee, accept(testSource(), "Confidential"), "a placeholder employer is none")
	require.Empty(t, accept(testSource(), "Acme Bank"), "a named employer on a regular board: not screened")
	require.Equal(t, crawlaccept.HoldFee, accept(informal, "Acme Agency"), "an informal board: every ad screened")
}
