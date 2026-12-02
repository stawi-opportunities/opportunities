package v1

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func f64(v float64) *float64 { return &v }

func TestGroundOpportunityFields(t *testing.T) {
	t.Parallel()
	listing := onboardingChatFields{
		TargetJobTitle: "Senior Accountant", ExperienceLevel: "senior", Country: "KE",
		PreferredCountries: []string{"KE"}, SalaryMin: f64(150000), Currency: "KES",
		JobTypes: []string{"Full-time"}, WorkModes: []string{"onsite"}, PreferredLanguages: []string{"English"},
	}
	cases := []struct {
		name      string
		said      string
		confirmed []string
		want      onboardingChatFields
	}{
		{name: "question about the job", said: "am I a fit?", want: onboardingChatFields{}},
		{name: "lower-case us is not a country", said: "help us apply", want: onboardingChatFields{}},
		{name: "named country", said: "I only want jobs in Kenya", want: onboardingChatFields{Country: "KE", PreferredCountries: []string{"KE"}}},
		{name: "city names its country", said: "I want to stay in Nairobi", want: onboardingChatFields{Country: "KE", PreferredCountries: []string{"KE"}}},
		{name: "country code in capitals", said: "KE only please", want: onboardingChatFields{Country: "KE", PreferredCountries: []string{"KE"}}},
		{name: "title and level in their words", said: "I'm a senior accountant", want: onboardingChatFields{TargetJobTitle: "Senior Accountant", ExperienceLevel: "senior"}},
		{name: "salary number with k", said: "I need at least 150k KES", want: onboardingChatFields{SalaryMin: f64(150000), Currency: "KES"}},
		{name: "salary number in words", said: "I need 150 thousand a month", want: onboardingChatFields{SalaryMin: f64(150000), Currency: "KES"}},
		{name: "salary words without a number", said: "what's the salary?", want: onboardingChatFields{}},
		{name: "work mode and type", said: "full time onsite is fine", want: onboardingChatFields{JobTypes: []string{"Full-time"}, WorkModes: []string{"onsite"}}},
		{name: "confirmed field", said: "yes", confirmed: []string{"country"}, want: onboardingChatFields{Country: "KE"}},
		{name: "confirmed salary group", said: "yes", confirmed: []string{"salary_min"}, want: onboardingChatFields{SalaryMin: f64(150000), Currency: "KES"}},
		{name: "question clause beside a statement", said: "Is this onsite? I want full time work", want: onboardingChatFields{JobTypes: []string{"Full-time"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := groundOpportunityFields(onboardingChatFields{}, listing, newSeekerText(tc.said), confirmedSet(tc.confirmed))
			require.Equal(t, tc.want, got)
		})
	}
}

// Every example from review: questions about the listing save nothing,
// stated preferences save, near-miss phrasings behave.
func TestGroundOpportunityFields_ReviewExamples(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		said string
		next onboardingChatFields
		want onboardingChatFields
	}{
		{name: "accounting roles states Accountant", said: "I want accounting roles",
			next: onboardingChatFields{TargetJobTitle: "Accountant"}, want: onboardingChatFields{TargetJobTitle: "Accountant"}},
		{name: "software engineering jobs states Software Engineer", said: "looking for software engineering jobs",
			next: onboardingChatFields{TargetJobTitle: "Software Engineer"}, want: onboardingChatFields{TargetJobTitle: "Software Engineer"}},
		{name: "Lagos is Nigeria", said: "I am based in Lagos", next: onboardingChatFields{Country: "NG"}, want: onboardingChatFields{Country: "NG"}},
		{name: "Accra is Ghana", said: "Accra please", next: onboardingChatFields{Country: "GH"}, want: onboardingChatFields{Country: "GH"}},
		{name: "Kampala is Uganda", said: "I live in Kampala", next: onboardingChatFields{Country: "UG"}, want: onboardingChatFields{Country: "UG"}},
		{name: "Johannesburg is South Africa", said: "Johannesburg or Cape Town", next: onboardingChatFields{PreferredCountries: []string{"ZA"}}, want: onboardingChatFields{PreferredCountries: []string{"ZA"}}},
		{name: "Dubai is the UAE", said: "open to Dubai", next: onboardingChatFields{PreferredCountries: []string{"AE"}}, want: onboardingChatFields{PreferredCountries: []string{"AE"}}},
		{name: "full ISO name", said: "jobs in Côte d'Ivoire or Mozambique", next: onboardingChatFields{PreferredCountries: []string{"MZ"}}, want: onboardingChatFields{PreferredCountries: []string{"MZ"}}},
		{name: "1.2m salary", said: "my floor is 1.2m", next: onboardingChatFields{SalaryMin: f64(1_200_000)}, want: onboardingChatFields{SalaryMin: f64(1_200_000)}},
		{name: "question about level and title", said: "Is this a senior data analyst role?",
			next: onboardingChatFields{TargetJobTitle: "Senior Data Analyst", ExperienceLevel: "senior"}, want: onboardingChatFields{}},
		{name: "question about country", said: "Is this US based?", next: onboardingChatFields{Country: "US"}, want: onboardingChatFields{}},
		{name: "question about pay", said: "Does it pay 120000?", next: onboardingChatFields{SalaryMin: f64(120000), Currency: "USD"}, want: onboardingChatFields{}},
		{name: "question without a question mark", said: "what does it pay 120000", next: onboardingChatFields{SalaryMin: f64(120000)}, want: onboardingChatFields{}},
		{name: "lead generation is not a lead role", said: "I do lead generation jobs", next: onboardingChatFields{ExperienceLevel: "lead"}, want: onboardingChatFields{}},
		{name: "lead engineer is a lead role", said: "I want a lead engineer job", next: onboardingChatFields{ExperienceLevel: "lead"}, want: onboardingChatFields{ExperienceLevel: "lead"}},
		{name: "years of experience state a level", said: "senior with 8 years of experience", next: onboardingChatFields{ExperienceLevel: "senior"}, want: onboardingChatFields{ExperienceLevel: "senior"}},
		{name: "a nice role is not France", said: "a nice role", next: onboardingChatFields{Country: "FR"}, want: onboardingChatFields{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := groundOpportunityFields(onboardingChatFields{}, tc.next, newSeekerText(tc.said), nil)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestGroundOpportunityFields_KeepsPriorValues(t *testing.T) {
	t.Parallel()
	prior := onboardingChatFields{TargetJobTitle: "Data Analyst", PreferredCountries: []string{"UG"}, ExtraInfo: "cv"}
	next := onboardingChatFields{TargetJobTitle: "Senior Accountant", PreferredCountries: []string{"UG", "KE"}, ExtraInfo: "cv"}
	got := groundOpportunityFields(prior, next, newSeekerText("tell me more"), nil)
	require.Equal(t, prior, got)

	got = groundOpportunityFields(prior, next, newSeekerText("Kenya too"), nil)
	require.Equal(t, []string{"UG", "KE"}, got.PreferredCountries)
	require.Equal(t, "Data Analyst", got.TargetJobTitle)
}

func TestGroundOpportunityFields_CVTextGrounds(t *testing.T) {
	t.Parallel()
	got := groundOpportunityFields(onboardingChatFields{},
		onboardingChatFields{TargetJobTitle: "Software Engineer"},
		newSeekerText("here is my cv", "CURRICULUM VITAE\nSoftware Engineer at Acme 2019-2024"), nil)
	require.Equal(t, "Software Engineer", got.TargetJobTitle)
}

func TestStatedClauses(t *testing.T) {
	t.Parallel()
	require.Equal(t, []string{"I want remote roles"}, statedClauses("Is it remote? I want remote roles."))
	require.Equal(t, []string{"what about benefits"}, statedClauses("Does it pay well? what about benefits"),
		"a question about the listing is not a statement; \"what about …\" asks for something else")
	require.Empty(t, statedClauses("Does it pay well? 150k?"))
	require.Equal(t, []string{"Can you find me accounting roles in Kenya"},
		statedClauses("Can you find me accounting roles in Kenya? Is this remote?"))
}

func TestNumbersIn(t *testing.T) {
	t.Parallel()
	require.Equal(t, []float64{150000, 150000, 1_200_000, 1_200_000, 80000}, numbersIn("150k, 150 thousand, 1.2m, 1.2 million, 80,000"))
}

func TestGroundOpportunityFields_IgnoresTheJobReferenceTag(t *testing.T) {
	t.Parallel()
	next := onboardingChatFields{TargetJobTitle: "Senior Accountant", ExperienceLevel: "senior"}
	for _, said := range []string{
		"[Re job opp_1 | Senior Accountant | Acme] Tell me more",
		"[Viewing opportunity: Senior Accountant at Acme] Tell me more",
	} {
		got := groundOpportunityFields(onboardingChatFields{}, next, newSeekerText(said), nil)
		require.Equal(t, onboardingChatFields{}, got, said)
	}
}

// Requests addressed to the assistant state what the seeker wants; questions
// about the listing in view do not.
func TestGroundOpportunityFields_QuestionsAndRequests(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		said string
		next onboardingChatFields
		want onboardingChatFields
	}{
		{name: "find me accounting roles in Kenya", said: "Can you find me accounting roles in Kenya?",
			next: onboardingChatFields{TargetJobTitle: "Accountant", Country: "KE"},
			want: onboardingChatFields{TargetJobTitle: "Accountant", Country: "KE"}},
		{name: "do you have remote jobs", said: "Do you have remote jobs?",
			next: onboardingChatFields{WorkModes: []string{"remote"}}, want: onboardingChatFields{WorkModes: []string{"remote"}}},
		{name: "data analyst jobs in Nairobi", said: "Are there any data analyst jobs in Nairobi?",
			next: onboardingChatFields{TargetJobTitle: "Data Analyst", Country: "KE"},
			want: onboardingChatFields{TargetJobTitle: "Data Analyst", Country: "KE"}},
		{name: "full-time jobs in Lagos", said: "Could you show me full-time jobs in Lagos",
			next: onboardingChatFields{JobTypes: []string{"Full-time"}, Country: "NG"},
			want: onboardingChatFields{JobTypes: []string{"Full-time"}, Country: "NG"}},
		{name: "is this remote", said: "Is this remote?", next: onboardingChatFields{WorkModes: []string{"remote"}}, want: onboardingChatFields{}},
		{name: "is it in Kenya", said: "is it in Kenya?", next: onboardingChatFields{Country: "KE"}, want: onboardingChatFields{}},
		{name: "does this role pay 120k", said: "Does this role pay 120k?", next: onboardingChatFields{SalaryMin: f64(120000)}, want: onboardingChatFields{}},
		{name: "will this job be full time", said: "Will this job be full time?", next: onboardingChatFields{JobTypes: []string{"Full-time"}}, want: onboardingChatFields{}},
		{name: "what is the salary here", said: "What is the salary here? 150k?", next: onboardingChatFields{SalaryMin: f64(150000)}, want: onboardingChatFields{}},
		{name: "am I a fit for a senior role", said: "Am I a fit as a senior accountant?",
			next: onboardingChatFields{TargetJobTitle: "Senior Accountant", ExperienceLevel: "senior"}, want: onboardingChatFields{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tc.want, groundOpportunityFields(onboardingChatFields{}, tc.next, newSeekerText(tc.said), nil))
		})
	}
}

func TestGroundOpportunityFields_NegationsAndDemonyms(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		said string
		next onboardingChatFields
		want onboardingChatFields
	}{
		{name: "anywhere but Kenya", said: "I'll work anywhere but Kenya",
			next: onboardingChatFields{Country: "KE", PreferredCountries: []string{"KE"}}, want: onboardingChatFields{}},
		{name: "don't want remote", said: "I don't want remote", next: onboardingChatFields{WorkModes: []string{"remote"}}, want: onboardingChatFields{}},
		{name: "not remote but hybrid", said: "not remote but hybrid is fine",
			next: onboardingChatFields{WorkModes: []string{"remote", "hybrid"}}, want: onboardingChatFields{WorkModes: []string{"hybrid"}}},
		{name: "other than Nigeria", said: "any country other than Nigeria", next: onboardingChatFields{Country: "NG"}, want: onboardingChatFields{}},
		{name: "except contract", said: "full time, except contract work",
			next: onboardingChatFields{JobTypes: []string{"Full-time", "Contract"}}, want: onboardingChatFields{JobTypes: []string{"Full-time"}}},
		{name: "no less than a number is negated", said: "no 50000 offers", next: onboardingChatFields{SalaryMin: f64(50000)}, want: onboardingChatFields{}},
		{name: "Kenyan", said: "Kenyan roles only", next: onboardingChatFields{Country: "KE"}, want: onboardingChatFields{Country: "KE"}},
		{name: "Nigerian", said: "I'm Nigerian", next: onboardingChatFields{Country: "NG"}, want: onboardingChatFields{Country: "NG"}},
		{name: "Ghanaian", said: "Ghanaian companies please", next: onboardingChatFields{Country: "GH"}, want: onboardingChatFields{Country: "GH"}},
		{name: "Ugandan", said: "Ugandan NGOs", next: onboardingChatFields{Country: "UG"}, want: onboardingChatFields{Country: "UG"}},
		{name: "South African", said: "South African firms", next: onboardingChatFields{Country: "ZA"}, want: onboardingChatFields{Country: "ZA"}},
		{name: "not Kenyan", said: "not Kenyan employers", next: onboardingChatFields{Country: "KE"}, want: onboardingChatFields{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tc.want, groundOpportunityFields(onboardingChatFields{}, tc.next, newSeekerText(tc.said), nil))
		})
	}
}

// Round-three review examples: negation scopes, requests that point at the
// listing, compound place names.
func TestGroundOpportunityFields_NegationScopes(t *testing.T) {
	t.Parallel()
	remoteHybrid := onboardingChatFields{WorkModes: []string{"remote", "hybrid"}}
	cases := []struct {
		name string
		said string
		next onboardingChatFields
		want onboardingChatFields
	}{
		{name: "not just remote", said: "Not just remote, hybrid too", next: remoteHybrid, want: remoteHybrid},
		{name: "not only remote but also hybrid", said: "not only remote but also hybrid", next: remoteHybrid, want: remoteHybrid},
		{name: "No, I want remote", said: "No, I want remote",
			next: onboardingChatFields{WorkModes: []string{"remote"}}, want: onboardingChatFields{WorkModes: []string{"remote"}}},
		{name: "No problem, Kenya is fine", said: "No problem, Kenya is fine",
			next: onboardingChatFields{Country: "KE"}, want: onboardingChatFields{Country: "KE"}},
		{name: "I don't mind remote", said: "I don't mind remote",
			next: onboardingChatFields{WorkModes: []string{"remote"}}, want: onboardingChatFields{WorkModes: []string{"remote"}}},
		{name: "anything but remote, onsite please", said: "anything but remote, onsite please",
			next: onboardingChatFields{WorkModes: []string{"remote", "onsite"}}, want: onboardingChatFields{WorkModes: []string{"onsite"}}},
		{name: "no less than 150k", said: "no less than 150k",
			next: onboardingChatFields{SalaryMin: f64(150000)}, want: onboardingChatFields{SalaryMin: f64(150000)}},
		{name: "not looking for anything in Kenya", said: "I'm not looking for anything in Kenya",
			next: onboardingChatFields{Country: "KE"}, want: onboardingChatFields{}},
		{name: "won't do remote", said: "I won't do remote", next: onboardingChatFields{WorkModes: []string{"remote"}}, want: onboardingChatFields{}},
		{name: "can't relocate to Nigeria", said: "I can't relocate to Nigeria", next: onboardingChatFields{Country: "NG"}, want: onboardingChatFields{}},
		{name: "can find me jobs is not negation", said: "can you find me jobs in Kenya",
			next: onboardingChatFields{Country: "KE"}, want: onboardingChatFields{Country: "KE"}},
		{name: "don't want remote, hybrid works", said: "I don't want remote, hybrid works", next: remoteHybrid,
			want: onboardingChatFields{WorkModes: []string{"hybrid"}}},
		{name: "find me more jobs like this in Nairobi", said: "Can you find me more jobs like this in Nairobi?",
			next: onboardingChatFields{Country: "KE"}, want: onboardingChatFields{Country: "KE"}},
		{name: "what about Kenya", said: "What about Kenya?", next: onboardingChatFields{Country: "KE"}, want: onboardingChatFields{Country: "KE"}},
		{name: "is remote ok for me", said: "Is remote ok for me?",
			next: onboardingChatFields{WorkModes: []string{"remote"}}, want: onboardingChatFields{WorkModes: []string{"remote"}}},
		{name: "is this remote stays a listing question", said: "Is this remote?",
			next: onboardingChatFields{WorkModes: []string{"remote"}}, want: onboardingChatFields{}},
		{name: "Latin American is not the US", said: "Latin American markets", next: onboardingChatFields{Country: "US"}, want: onboardingChatFields{}},
		{name: "British Columbia is not the UK", said: "jobs in British Columbia", next: onboardingChatFields{Country: "GB"}, want: onboardingChatFields{}},
		{name: "Somali is a language", said: "I speak Somali", next: onboardingChatFields{Country: "SO"}, want: onboardingChatFields{}},
		{name: "Filipino is a language", said: "I speak Filipino", next: onboardingChatFields{Country: "PH"}, want: onboardingChatFields{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tc.want, groundOpportunityFields(onboardingChatFields{}, tc.next, newSeekerText(tc.said), nil))
		})
	}
}

// Round-four review edges.
func TestGroundOpportunityFields_RoundFourEdges(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		said string
		next onboardingChatFields
		want onboardingChatFields
	}{
		{name: "does it pay more than 100k", said: "Does it pay more than 100k?",
			next: onboardingChatFields{SalaryMin: f64(100000)}, want: onboardingChatFields{}},
		{name: "is this like a senior role", said: "Is this like a senior role?",
			next: onboardingChatFields{ExperienceLevel: "senior"}, want: onboardingChatFields{}},
		{name: "is it similar to remote work", said: "Is it similar to remote work?",
			next: onboardingChatFields{WorkModes: []string{"remote"}}, want: onboardingChatFields{}},
		{name: "more jobs like this in Nairobi still grounds", said: "Any more jobs like this in Nairobi?",
			next: onboardingChatFields{Country: "KE"}, want: onboardingChatFields{Country: "KE"}},
		{name: "won't take less than 100k", said: "I won't take less than 100k",
			next: onboardingChatFields{SalaryMin: f64(100000)}, want: onboardingChatFields{SalaryMin: f64(100000)}},
		{name: "wouldn't accept less than 100k", said: "I wouldn't accept less than 100k",
			next: onboardingChatFields{SalaryMin: f64(100000)}, want: onboardingChatFields{SalaryMin: f64(100000)}},
		{name: "onsite isn't for me", said: "I want remote. Onsite isn't for me",
			next: onboardingChatFields{WorkModes: []string{"remote", "onsite"}}, want: onboardingChatFields{WorkModes: []string{"remote"}}},
		{name: "onsite is not for me", said: "Onsite is not for me",
			next: onboardingChatFields{WorkModes: []string{"onsite"}}, want: onboardingChatFields{}},
		{name: "contract doesn't work for me", said: "Contract doesn't work for me, full time please",
			next: onboardingChatFields{JobTypes: []string{"Contract", "Full-time"}}, want: onboardingChatFields{JobTypes: []string{"Full-time"}}},
		{name: "Kenya does not work for me", said: "Kenya does not work for me",
			next: onboardingChatFields{Country: "KE"}, want: onboardingChatFields{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tc.want, groundOpportunityFields(onboardingChatFields{}, tc.next, newSeekerText(tc.said), nil))
		})
	}
}
