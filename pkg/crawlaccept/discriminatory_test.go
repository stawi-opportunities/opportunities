package crawlaccept_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/crawlaccept"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
)

func TestHoldReason_DiscriminatoryAds(t *testing.T) {
	tests := []struct {
		name, title, description, want string
	}{
		// Gender restrictions.
		{"female only", "House help needed", "Female only.", crawlaccept.HoldGender},
		{"female candidates only", "Receptionist", "Female candidates only may apply.", crawlaccept.HoldGender},
		{"male driver required", "Driver", "Male driver required for a delivery van.", crawlaccept.HoldGender},
		{"only women", "Cleaners", "Only women need apply for this shift.", crawlaccept.HoldGender},
		{"must be female", "Nanny", "The applicant must be female.", crawlaccept.HoldGender},
		{"preferably male", "Security Guard", "Preferably male candidates for night patrol.", crawlaccept.HoldGender},
		{"no men need apply", "Shop Assistant", "No men need apply.", crawlaccept.HoldGender},
		{"gender field", "Sales Agent", "Gender: Female", crawlaccept.HoldGender},
		{"gender field across line", "Sales Agent", "Gender:\nFemale", crawlaccept.HoldGender},
		{"female house help", "House help", "Female house help needed in Kilimani.", crawlaccept.HoldGender},
		{"swahili woman only", "Mpishi", "Mwanamke tu anahitajika.", crawlaccept.HoldGender},

		// Age restrictions.
		{"age range field", "Sales Agent", "Age: 25-35", crawlaccept.HoldAge},
		{"aged range", "Cashier", "Aged 20-30 years old.", crawlaccept.HoldAge},
		{"between years old", "Cleaner", "Must be between 25 and 35 years old.", crawlaccept.HoldAge},
		{"must be under", "Waiter", "Applicants must be under 30.", crawlaccept.HoldAge},
		{"under age of", "Steward", "Candidates under the age of 25 need not apply.", crawlaccept.HoldAge},
		{"years old range", "Barista", "25-35 years old preferred.", crawlaccept.HoldAge},
		{"maximum age", "Driver", "Maximum age 40.", crawlaccept.HoldAge},
		{"young energetic", "Sales Agent", "Young, energetic candidates wanted.", crawlaccept.HoldAge},
		{"must be young", "Promoter", "Must be young and dynamic.", crawlaccept.HoldAge},
		{"swahili age field", "Mlinzi", "Umri: 25-35", crawlaccept.HoldAge},

		// Tribe restrictions.
		{"must be from tribe", "Community Mobilizer", "Must be from the Kikuyu tribe.", crawlaccept.HoldTribe},
		{"named tribe only", "Security Guard", "Kikuyu only.", crawlaccept.HoldTribe},
		{"from tribe preferred", "Driver", "Candidates from Luo tribe preferred.", crawlaccept.HoldTribe},
		{"tribe field", "Sales Agent", "Tribe: Luhya", crawlaccept.HoldTribe},
		{"same tribe", "Shop Assistant", "We prefer applicants from the same tribe.", crawlaccept.HoldTribe},
		{"only candidates from tribe", "Field Officer", "Only candidates from the Luhya tribe should apply.", crawlaccept.HoldTribe},
		{"must be named tribe", "Watchman", "Must be Maasai.", crawlaccept.HoldTribe},
		{"swahili tribe field", "Mpishi", "Kabila: Kikuyu", crawlaccept.HoldTribe},
		{"swahili from tribe", "Askari", "Wa kabila la Kikuyu.", crawlaccept.HoldTribe},

		// Religion restrictions.
		{"must be christian", "Teacher", "Must be a Christian.", crawlaccept.HoldReligion},
		{"must be born again", "Accounts Clerk", "Must be a born again Christian.", crawlaccept.HoldReligion},
		{"muslim candidates only", "Driver", "Muslim candidates only.", crawlaccept.HoldReligion},
		{"christian applicants only", "Cook", "Christian applicants only.", crawlaccept.HoldReligion},
		{"sda members preferred", "House help", "SDA members preferred.", crawlaccept.HoldReligion},
		{"born again preferred", "Cleaner", "Born again Christian preferred.", crawlaccept.HoldReligion},
		{"religion field", "Sales Agent", "Religion: Islam", crawlaccept.HoldReligion},
		{"no muslims", "Watchman", "No Muslims need apply.", crawlaccept.HoldReligion},
		{"swahili christian only", "Mpishi", "Mkristo tu.", crawlaccept.HoldReligion},

		// Inclusive statements and ordinary mentions are not held.
		{"male or female", "Cook", "Male or female candidates may apply.", ""},
		{"men and women", "Cleaner", "Applications are welcome from men and women.", ""},
		{"all genders", "Driver", "We welcome applications from all genders.", ""},
		{"german gender marker", "Developer (m/w/d)", "Build our backend services.", ""},
		{"equal opportunity", "Teacher", "We are an equal opportunity employer.", ""},
		{"regardless of", "Cook", "Open to all applicants regardless of gender, age, tribe or religion.", ""},
		{"all ages", "Cleaner", "All ages are welcome to apply.", ""},
		{"no discrimination", "Shop Assistant", "We do not discriminate by tribe or religion.", ""},
		{"work with tribes", "Field Officer", "Work with tribal communities on land rights.", ""},
		{"somali language", "Translator", "Must be fluent in Somali and English.", ""},
		{"tribe communities", "Researcher", "Experience with ethnic group studies is useful.", ""},
		{"young children", "Teacher", "Teach young children in nursery school.", ""},
		{"years experience", "Engineer", "Between 2 and 5 years experience in construction.", ""},
		{"christian school", "Teacher", "Our school is a Christian school in Nairobi.", ""},
		{"female health clinic", "Nurse", "Work at a female reproductive health clinic.", ""},
		{"no age restriction", "Driver", "Age is not a barrier; apply today.", ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, crawlaccept.HoldReason(tc.title, tc.description))
		})
	}
}

// Discriminatory restrictions hold every job ad, including a named
// employer on a regular board; scam screening still remains limited to
// employerless ads and informal boards.
func TestAccept_HoldsDiscriminatoryAdsFromNamedEmployers(t *testing.T) {
	t.Parallel()
	const basis = "This is a long enough description for the verify gate to accept the job posting fully."
	accept := func(company, desc string) string {
		res := crawlaccept.Accept(crawlaccept.Input{Opp: domain.ExternalOpportunity{
			Kind: "job", Title: "House help needed", IssuingEntity: company, Description: desc + " " + basis,
			SourceURL: "https://board.example.com/ads/" + company,
		}, Source: testSource(), Kinds: jobRegistry(t)})
		require.Nil(t, res.Rejected)
		_, public := res.Accepted.Attributes["hold_reason"]
		require.False(t, public, "the hold reason is not a public attribute")
		return res.Accepted.HoldReason
	}

	require.Equal(t, crawlaccept.HoldGender, accept("Acme Bank", "Female candidates only."))
	require.Equal(t, crawlaccept.HoldAge, accept("Acme Bank", "Applicants must be under 30."))
	require.Equal(t, crawlaccept.HoldTribe, accept("Acme Bank", "Must be from the Kikuyu tribe."))
	require.Equal(t, crawlaccept.HoldReligion, accept("Acme Bank", "Must be a Christian."))
	require.Empty(t, accept("Acme Bank", "Registration fee of Ksh 500 payable on interview."),
		"the scam check still applies only to informal or employerless ads")
	require.Empty(t, accept("Acme Bank", "Male or female candidates may apply."))
}
