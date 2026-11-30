package matching_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/matching"
)

func TestParsePlace_ResolvesCountriesRegionsAndRemote(t *testing.T) {
	cases := []struct {
		text      string
		countries []string
		regions   []string
		worldwide bool
		remote    bool
	}{
		{text: "Nairobi, Kenya", countries: []string{"KE"}},
		{text: "Nigeria, NG", countries: []string{"NG"}},
		{text: "London Office", countries: []string{"GB"}},
		{text: "Berlin, Berlin, Deutschland", countries: []string{"DE"}},
		{text: "US Only", countries: []string{"US"}},
		{text: "Remote (UK)", countries: []string{"GB"}, remote: true},
		{text: "Europe,  Israel", countries: []string{"IL"}, regions: []string{matching.RegionEurope}},
		{text: "EMEA", regions: []string{matching.RegionEMEA}},
		{text: "Remote", remote: true},
		{text: "Worldwide", worldwide: true},
		{text: "Homeoffice", remote: true},
		{text: "Darmstadt, DE", countries: []string{"DE"}},
		{text: "Sandton, Gauteng", countries: []string{"ZA"}},
		{text: ""},
	}
	for _, tc := range cases {
		t.Run(tc.text, func(t *testing.T) {
			p := matching.ParsePlace(tc.text)
			require.ElementsMatch(t, tc.countries, p.Countries, "countries of %q", tc.text)
			require.ElementsMatch(t, tc.regions, p.Regions, "regions of %q", tc.text)
			require.Equal(t, tc.worldwide, p.Worldwide, "worldwide of %q", tc.text)
			require.Equal(t, tc.remote, p.RemoteWord, "remote cue of %q", tc.text)
		})
	}
}

func TestCountryCode_NormalisesStoredValues(t *testing.T) {
	for in, want := range map[string]string{"KE": "KE", "ke": "KE", "SOUTH AFRICA": "ZA", "Kenya": "KE", "UK": "GB", "": "", "Atlantis": ""} {
		require.Equal(t, want, matching.CountryCode(in), in)
	}
}

func nairobiNurse() *matching.SeekerProfile {
	return &matching.SeekerProfile{
		Titles: []string{"ICU Nurse"}, Band: matching.BandSenior, HomeCountry: "KE",
		AcceptCountries: []string{"KE"}, Languages: []string{"en", "sw"},
	}
}

func TestLocationFit(t *testing.T) {
	remoteOnly := &matching.SeekerProfile{Titles: []string{"DevOps Engineer"}, HomeCountry: "NG", RemoteOnly: true}
	cases := []struct {
		name string
		p    *matching.SeekerProfile
		job  matching.JobFacts
		want string
	}{
		{"on-site in home country", nairobiNurse(), matching.JobFacts{LocationText: "Nairobi, Kenya"}, matching.LocationMatch},
		{"country column only", nairobiNurse(), matching.JobFacts{Country: "KE"}, matching.LocationMatch},
		{"on-site abroad", nairobiNurse(), matching.JobFacts{LocationText: "London"}, matching.LocationBlocked},
		{"on-site, no location", nairobiNurse(), matching.JobFacts{}, matching.LocationBlocked},
		{"on-site, unplaceable location", nairobiNurse(), matching.JobFacts{LocationText: "Headquarter"}, matching.LocationBlocked},
		{"seeker location unknown", &matching.SeekerProfile{Titles: []string{"x"}}, matching.JobFacts{LocationText: "London"}, matching.LocationUnknown},
		{"remote anywhere", nairobiNurse(), matching.JobFacts{Remote: true}, matching.LocationMatch},
		{"remote US only", nairobiNurse(), matching.JobFacts{Remote: true, LocationText: "US Only"}, matching.LocationBlocked},
		{"remote EMEA includes Africa", nairobiNurse(), matching.JobFacts{Remote: true, LocationText: "EMEA"}, matching.LocationMatch},
		{"remote Europe excludes Kenya", nairobiNurse(), matching.JobFacts{Remote: true, LocationText: "Europe"}, matching.LocationBlocked},
		{"remote type attribute", nairobiNurse(), matching.JobFacts{RemoteType: "remote", LocationText: "Kenya"}, matching.LocationMatch},
		{"remote-only seeker, on-site job", remoteOnly, matching.JobFacts{LocationText: "Lagos"}, matching.LocationBlocked},
		{"remote-only seeker, remote job", remoteOnly, matching.JobFacts{Remote: true}, matching.LocationMatch},
		{"relocation softens abroad", &matching.SeekerProfile{Titles: []string{"x"}, HomeCountry: "KE", Relocate: true}, matching.JobFacts{LocationText: "Berlin"}, matching.LocationUnknown},
		{"accepted second country", &matching.SeekerProfile{Titles: []string{"x"}, HomeCountry: "UG", AcceptCountries: []string{"UG", "KE"}}, matching.JobFacts{LocationText: "Mombasa"}, matching.LocationMatch},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, matching.LocationFit(tc.p, tc.job))
		})
	}
}

func TestTitleBand(t *testing.T) {
	for title, want := range map[string]int{
		"Software Engineering Intern":       matching.BandIntern,
		"Graduate Trainee - Finance":        matching.BandIntern,
		"Werkstudent Marketing":             matching.BandIntern,
		"Junior Accountant":                 matching.BandEntry,
		"Accountant":                        matching.BandUnknown,
		"Senior Backend Engineer":           matching.BandSenior,
		"Head of Engineering":               matching.BandLead,
		"Finance Director":                  matching.BandExec,
		"Account Manager":                   matching.BandUnknown,
		"Sales Manager":                     matching.BandLead,
		"Finance Manager":                   matching.BandLead,
		"Project Manager - Civils":          matching.BandUnknown,
		"Assistant Sales Manager":           matching.BandEntry,
		"Lead Data Analyst":                 matching.BandLead,
		"Chief Financial Officer":           matching.BandExec,
		"Customer Service Assistant":        matching.BandEntry,
		"Senior Manager, Internal Controls": matching.BandLead,
	} {
		require.Equal(t, want, matching.TitleBand(title), title)
	}
}

func TestFit_BlocksObviousMismatches(t *testing.T) {
	cal := matching.DefaultFitCalibration()
	grad := &matching.SeekerProfile{Titles: []string{"Accountant"}, Band: matching.BandEntry, HomeCountry: "NG", AcceptCountries: []string{"NG"}}
	cases := []struct {
		name   string
		p      *matching.SeekerProfile
		in     matching.FitInput
		reason string
	}{
		{"internship for a senior", nairobiNurse(), matching.FitInput{Job: matching.JobFacts{Title: "Nursing Intern", Country: "KE"}, Semantic: 0.8}, "seniority"},
		{"director for a graduate", grad, matching.FitInput{Job: matching.JobFacts{Title: "Finance Director", Country: "NG"}, Semantic: 0.8}, "seniority"},
		{"senior role for a graduate", grad, matching.FitInput{Job: matching.JobFacts{Title: "Senior Accountant", Country: "NG"}, Semantic: 0.8}, "seniority"},
		{"German posting", nairobiNurse(), matching.FitInput{Job: matching.JobFacts{Title: "Pflegefachkraft", Remote: true, Language: "de"}, Semantic: 0.8}, "language"},
		{"on-site abroad", nairobiNurse(), matching.FitInput{Job: matching.JobFacts{Title: "ICU Nurse", LocationText: "Manchester"}, Semantic: 0.9}, "location"},
		{"different occupation", nairobiNurse(), matching.FitInput{Job: matching.JobFacts{Title: "Scheduler", Country: "KE"}, Semantic: 0.6, Title: 0.55, HasTitle: true}, "occupation"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := matching.Fit(tc.p, tc.in, cal)
			require.True(t, r.Blocked, "want blocked")
			require.Equal(t, tc.reason, r.Reason)
		})
	}
}

func TestFit_ScoresGoodMatchesAboveTheShortlistFloor(t *testing.T) {
	cal := matching.DefaultFitCalibration()
	r := matching.Fit(nairobiNurse(), matching.FitInput{
		Job:      matching.JobFacts{Title: "Critical Care Nurse", LocationText: "Nairobi"},
		Semantic: 0.72, Title: 0.86, HasTitle: true,
	}, cal)
	require.False(t, r.Blocked)
	require.GreaterOrEqual(t, r.Score, 0.70)

	weak := matching.Fit(nairobiNurse(), matching.FitInput{
		Job:      matching.JobFacts{Title: "Clinical Officer", LocationText: "Nairobi"},
		Semantic: 0.45, Title: 0.74, HasTitle: true,
	}, cal)
	require.False(t, weak.Blocked)
	require.Less(t, weak.Score, r.Score)
	require.Less(t, weak.Score, 0.70, "a weak neighbour stays under the shortlist floor")

	// Unknown location costs a little; an unknown seeker gets no rules.
	nowhere := &matching.SeekerProfile{Titles: []string{"ICU Nurse"}, Band: matching.BandSenior}
	unknown := matching.Fit(nowhere, matching.FitInput{Job: matching.JobFacts{Title: "Critical Care Nurse", LocationText: "Nairobi"}, Semantic: 0.72, Title: 0.86, HasTitle: true}, cal)
	require.False(t, unknown.Blocked)
	require.Less(t, unknown.Score, r.Score)
	none := matching.Fit(&matching.SeekerProfile{Band: matching.BandUnknown}, matching.FitInput{Job: matching.JobFacts{Title: "Intern", LocationText: "London"}, Semantic: 0.9}, cal)
	require.False(t, none.Blocked)
}

func TestSeekerQueryText(t *testing.T) {
	p := &matching.SeekerProfile{Titles: []string{"ICU Nurse", "Registered Nurse"}, Band: matching.BandSenior, Years: 8,
		Industry: "Healthcare", Skills: []string{"critical care", "triage"}}
	q := p.QueryText()
	require.Contains(t, q, matching.SeekerQueryInstruction)
	require.Contains(t, q, "ICU Nurse (senior, 8 years)")
	require.Contains(t, q, "Roles: Registered Nurse")
	require.Contains(t, q, "Skills: critical care, triage")
	require.Empty(t, (&matching.SeekerProfile{}).QueryText())
	var nilP *matching.SeekerProfile
	require.Empty(t, nilP.QueryText())
	require.False(t, nilP.Known())
}

type fakeBatch struct {
	vecs map[string][]float32
	err  error
	n    int
}

func (f *fakeBatch) EmbedBatch(_ context.Context, texts []string) ([][]float32, error) {
	f.n++
	if f.err != nil {
		return nil, f.err
	}
	out := make([][]float32, len(texts))
	for i, t := range texts {
		out[i] = f.vecs[t]
	}
	return out, nil
}

func TestEmbeddingTitleSimilarity_BestSeekerTitlePerListingInOneCall(t *testing.T) {
	fb := &fakeBatch{vecs: map[string][]float32{
		"Nurse": {1, 0}, "Midwife": {0.8, 0.6}, "Registered Nurse": {1, 0}, "Scheduler": {0, 1},
	}}
	got, err := matching.EmbeddingTitleSimilarity{Embedder: fb}.TitleSimilarity(context.Background(),
		[]string{"Nurse", "Midwife"}, []string{"Registered Nurse", "Scheduler", "registered nurse "})
	require.NoError(t, err)
	require.Equal(t, 1, fb.n, "one embedding request")
	require.InDelta(t, 1.0, got[0], 1e-6)
	require.InDelta(t, 0.6, got[1], 1e-6)
	require.InDelta(t, 1.0, got[2], 1e-6, "duplicate titles reuse one vector")

	_, err = matching.EmbeddingTitleSimilarity{Embedder: &fakeBatch{err: errors.New("down")}}.TitleSimilarity(context.Background(), []string{"a"}, []string{"b"})
	require.Error(t, err)
}

func TestLanguageFit_TitleLanguageRequirements(t *testing.T) {
	en := &matching.SeekerProfile{Titles: []string{"Customer Support"}, Languages: []string{"en"}}
	bilingual := &matching.SeekerProfile{Titles: []string{"Customer Support"}, Languages: []string{"en", "fr"}}
	for title, want := range map[string]bool{
		"German-Speaking Customer Support Agent - Full Remote": false,
		"Freelance Customer Support Agent for Korean Speakers": false,
		"Dutch Customer Support Agent (full remote)":           false,
		"French Customer Support Agent":                        false,
		"Customer Support Agent":                               true,
		"Germany Sales Lead":                                   true,
	} {
		require.Equal(t, want, matching.LanguageFit(en, matching.JobFacts{Title: title}), title)
	}
	require.True(t, matching.LanguageFit(bilingual, matching.JobFacts{Title: "French Customer Support Agent"}))
	require.False(t, matching.LanguageFit(en, matching.JobFacts{Title: "Support", Language: "de"}))
}

func TestLocationFit_ReadsPlacesFromTitlesAndQualifiedAnywhere(t *testing.T) {
	za := &matching.SeekerProfile{Titles: []string{"Finance Manager"}, HomeCountry: "ZA", AcceptCountries: []string{"ZA"}}
	require.Equal(t, matching.LocationBlocked, matching.LocationFit(za, matching.JobFacts{Title: "Finance Controller", Remote: true, LocationText: "Anywhere in the Netherlands"}))
	require.Equal(t, matching.LocationBlocked, matching.LocationFit(za, matching.JobFacts{Title: "Junior Data Engineer – London, Glasgow"}))
	require.Equal(t, matching.LocationBlocked, matching.LocationFit(za, matching.JobFacts{Title: "Support Agent (full remote) - Bulgaria", Remote: true}))
	require.Equal(t, matching.LocationMatch, matching.LocationFit(za, matching.JobFacts{Title: "Support Agent", Remote: true, LocationText: "Anywhere"}))
}

func TestLocationFit_RemoteResidencyLimitsInTheDescription(t *testing.T) {
	ng := &matching.SeekerProfile{Titles: []string{"Backend Engineer"}, HomeCountry: "NG", RemoteOnly: true}
	for desc, want := range map[string]string{
		"<p>Fully remote. You <b>must be based in the UK</b> and have the right to work here.</p>": matching.LocationBlocked,
		"Applicants must be authorized to work in the United States.":                              matching.LocationBlocked,
		"US citizens only, due to contract requirements.":                                          matching.LocationBlocked,
		"Candidates located in Nigeria or Kenya are welcome.":                                      matching.LocationMatch,
		"Remote within EMEA; you must be based in EMEA.":                                           matching.LocationMatch,
		"We hire everywhere. Async-first team.":                                                    matching.LocationMatch,
	} {
		got := matching.LocationFit(ng, matching.JobFacts{Title: "Backend Engineer", Remote: true, Description: desc})
		require.Equal(t, want, got, desc)
	}
}

func TestFit_ExperienceRequirementsInTheDescription(t *testing.T) {
	cal := matching.DefaultFitCalibration()
	grad := &matching.SeekerProfile{Titles: []string{"Accountant"}, Band: matching.BandEntry, Years: 1, HomeCountry: "NG", AcceptCountries: []string{"NG"}}
	lead := &matching.SeekerProfile{Titles: []string{"Contact Centre Team Lead"}, Band: matching.BandLead, Years: 8, HomeCountry: "NG", AcceptCountries: []string{"NG"}}
	mid := &matching.SeekerProfile{Titles: []string{"Accountant"}, Band: matching.BandMid, Years: 5, HomeCountry: "NG", AcceptCountries: []string{"NG"}}
	job := func(title, desc string) matching.FitInput {
		return matching.FitInput{Job: matching.JobFacts{Title: title, Country: "NG", Description: desc}, Semantic: 0.6, Title: 0.9, HasTitle: true}
	}
	cases := []struct {
		name    string
		p       *matching.SeekerProfile
		in      matching.FitInput
		blocked bool
		gap     int
	}{
		{"graduate, 3-5 years asked", grad, job("Accountant", "<li>Minimum of 3-5 years' experience in accounting</li>"), true, 2},
		{"graduate, 2 years asked (near miss, ranked down)", grad, job("Accountant", "Requires 2 years of relevant experience."), false, 1},
		{"graduate, 1-2 years asked", grad, job("Accountant", "1–2 years professional experience"), false, 1},
		{"graduate, entry role", grad, job("Accountant", "0-1 years experience. Fresh graduates welcome."), false, 0},
		{"lead, 1-2 years asked", lead, job("Customer Service Representative", "1-2 years experience in customer service"), true, -2},
		{"mid, 3+ years asked", mid, job("Accountant", "At least 3+ years experience"), false, 0},
		{"mid, 10 years asked", mid, job("Accountant", "10+ years of progressive experience"), true, 2},
		{"no requirement stated", mid, job("Accountant", "Great team, Lagos office."), false, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := matching.Fit(tc.p, tc.in, cal)
			require.Equal(t, tc.blocked, r.Blocked)
			require.Equal(t, tc.gap, r.Gap)
		})
	}
}

// Regressions from review: each case once misclassified a common listing.
func TestReviewRegressions_TitlesAndPlaces(t *testing.T) {
	for title, want := range map[string]int{
		"Staff Nurse":                    matching.BandUnknown,
		"Staff Accountant":               matching.BandUnknown,
		"Staff Software Engineer":        matching.BandLead,
		"Lead Generation Specialist":     matching.BandUnknown,
		"Executive Assistant to the CEO": matching.BandEntry,
		"Personal Assistant to the COO":  matching.BandEntry,
	} {
		require.Equal(t, want, matching.TitleBand(title), title)
	}

	ke := nairobiNurse()
	// "(IT)" in a title is a department, not Italy.
	require.Equal(t, matching.LocationMatch, matching.LocationFit(ke, matching.JobFacts{Title: "Systems Administrator (IT)", Country: "KE"}))
	// A remote listing's country column is the employer's office, not a limit.
	require.Equal(t, matching.LocationMatch, matching.LocationFit(ke, matching.JobFacts{Title: "Nurse Reviewer", Remote: true, Country: "US", LocationText: "Remote"}))
	// Towns local boards use on their own.
	for _, town := range []string{"Nyeri", "Naivasha", "Westlands, Nairobi", "Kisii"} {
		require.Equal(t, matching.LocationMatch, matching.LocationFit(ke, matching.JobFacts{Title: "Nurse", LocationText: town}), town)
	}
	// An on-site region that contains the seeker's country is not blocked.
	require.Equal(t, matching.LocationUnknown, matching.LocationFit(ke, matching.JobFacts{Title: "Nurse", LocationText: "East Africa"}))
	// Country order follows the text, so the home country is stable.
	require.Equal(t, []string{"KE", "GB"}, matching.ParsePlace("Nairobi / London").Countries)
	require.Equal(t, []string{"GB", "KE"}, matching.ParsePlace("London or Nairobi").Countries)
	// A residency capture stops at the sentence end.
	ng := &matching.SeekerProfile{Titles: []string{"Engineer"}, HomeCountry: "NG", RemoteOnly: true}
	require.Equal(t, matching.LocationBlocked, matching.LocationFit(ng, matching.JobFacts{Title: "Engineer", Remote: true,
		Description: "You must be based in Kenya. Our HQ is in Nigeria."}))
	// English is always workable, even when the CV lists only other languages.
	require.True(t, matching.LanguageFit(&matching.SeekerProfile{Languages: []string{"sw"}}, matching.JobFacts{Title: "Nurse", Language: "en"}))
}

func TestReviewRegressions_ExperienceRequirements(t *testing.T) {
	cal := matching.DefaultFitCalibration()
	senior := &matching.SeekerProfile{Titles: []string{"Engineer"}, Band: matching.BandSenior, Years: 10, HomeCountry: "NG", AcceptCountries: []string{"NG"}}
	bandOnly := &matching.SeekerProfile{Titles: []string{"Engineer"}, Band: matching.BandSenior, HomeCountry: "NG", AcceptCountries: []string{"NG"}}
	in := func(desc string) matching.FitInput {
		return matching.FitInput{Job: matching.JobFacts{Title: "Engineer", Country: "NG", Description: desc}, Semantic: 0.6, Title: 0.9, HasTitle: true}
	}
	cases := []struct {
		name string
		p    *matching.SeekerProfile
		desc string
		gap  int
	}{
		{"5+ years is a minimum, not a cap", senior, "5+ years of experience", 0},
		{"2+ years is a minimum, not a cap", senior, "2+ years experience", 0},
		{"an explicit low range is over-qualified", senior, "1-2 years experience", -2},
		{"company copy does not set the bar", senior, "With 20 years of experience in the market, we hire. You have 3+ years of experience.", 0},
		{"age is not experience", senior, "Must be 18 years old with experience in sales.", 0},
		{"band without years: senior vs 3+ years", bandOnly, "3+ years of experience", 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := matching.Fit(tc.p, in(tc.desc), cal)
			require.Equal(t, tc.gap, r.Gap)
		})
	}
}

func TestGapFill_SameTitleWithoutEmployerIsNotARepost(t *testing.T) {
	now := time.Now()
	store := &fakeStore{}
	_, err := matching.GapFill(context.Background(), matching.GapFillInput{
		CandidateID: "u", Embedding: unitVec(1024, 0), Since: now.Add(-time.Hour), MinScore: 0.45, Seeker: nairobiNurse(),
	}, matching.GapFillDeps{
		KNN: &fakeRevKNN{hits: []matching.OppHit{
			{OpportunityID: "a", Title: "Registered Nurse", Country: "KE", Distance: 0.3, FirstSeenAt: now},
			{OpportunityID: "b", Title: "Registered Nurse", Country: "KE", Distance: 0.3, FirstSeenAt: now},
		}},
		Store: store, EventLog: &fakeEventLog{}, Reranker: matching.NoopReranker{}, Weights: matching.DefaultWeights(),
		Titles: fixedTitles{sims: map[string]float64{"Registered Nurse": 0.9}},
	})
	require.NoError(t, err)
	require.Len(t, store.ms, 2)
}

// Calibration on the supplemented (African sources) catalogue: the adjacent
// roles that slipped in once supply grew.
func TestFit_AdjacentRolesFromHigherSupply(t *testing.T) {
	cal := matching.DefaultFitCalibration()
	in := func(title, seekerTitle, desc string) matching.FitInput {
		return matching.FitInput{Job: matching.JobFacts{Title: title, Country: "KE", Description: desc},
			Semantic: 0.6, Title: 0.9, HasTitle: true, SeekerTitle: seekerTitle}
	}
	ke := func(title string, band, years int, manages bool) *matching.SeekerProfile {
		return &matching.SeekerProfile{Titles: []string{title}, Band: band, Years: years, Manages: manages,
			HomeCountry: "KE", AcceptCountries: []string{"KE"}}
	}
	trucker := ke("Long Haul Truck Driver", matching.BandMid, 9, false)
	frontOffice := ke("Front Office Manager", matching.BandLead, 7, true)
	paralegal := &matching.SeekerProfile{Titles: []string{"Paralegal", "Legal Clerk"}, Band: matching.BandEntry, Years: 2, HomeCountry: "KE", AcceptCountries: []string{"KE"}}
	grad := ke("Registered Nurse", matching.BandEntry, 1, false)
	senior := ke("M&E Specialist", matching.BandLead, 10, false)
	receptionist := ke("Receptionist", matching.BandSenior, 6, false)
	cashier := ke("Cashier", matching.BandSenior, 6, false)
	salesManager := ke("Sales Manager", matching.BandLead, 7, true)
	dataEngineer := ke("Data Engineer", matching.BandMid, 4, false)
	backend := ke("Backend Developer", matching.BandMid, 4, false)
	procurement := ke("Procurement Officer", matching.BandMid, 4, false)
	teacher := ke("Teacher", matching.BandMid, 4, false)
	civil := ke("Civil Engineer", matching.BandSenior, 8, false)
	deputy := ke("Deputy Headteacher", matching.BandLead, 12, true)
	accountant := ke("Accountant", matching.BandMid, 4, false)
	supervisor := ke("Front Office Supervisor", matching.BandLead, 7, false)
	supervisor.Supervises = true
	supervisorOnceReceptionist := ke("Front Office Supervisor", matching.BandLead, 7, false)
	supervisorOnceReceptionist.Titles = append(supervisorOnceReceptionist.Titles, "Guest Relations Officer", "Receptionist")
	supervisorOnceReceptionist.Supervises = true
	supervisorOnceReceptionist.CurrentTitles = []string{"Front Office Supervisor"}
	farmSup := ke("Farm Supervisor", matching.BandSenior, 7, false)
	farmSup.Supervises = true
	financeMgr := ke("Finance Manager", matching.BandLead, 14, true)
	financeDirector := ke("Finance Director", matching.BandExec, 15, true)
	fo12 := ke("Front Office Supervisor", matching.BandLead, 12, false)
	fo12.Supervises = true
	hrMgr := ke("HR Manager", matching.BandLead, 10, true)
	ceo := ke("Chief Executive Officer", matching.BandExec, 20, true)
	gm := ke("General Manager", matching.BandExec, 15, true)
	countryDirector := ke("Country Director", matching.BandExec, 15, true)
	o1 := ke("Accountant", matching.BandSenior, 6, false)
	o1.Titles = []string{"Accountant", "Accounts Clerk", "Cashier", "Receptionist"}
	o1.CurrentTitles = []string{"Accountant", "Accounts Clerk"}
	o3 := ke("Office Administrator", matching.BandSenior, 6, false)
	o3.Titles = []string{"Office Administrator", "Admin Assistant", "Receptionist"}
	o3.CurrentTitles = []string{"Office Administrator"}
	o5 := ke("Administrative Officer", matching.BandSenior, 6, false)
	o5.Titles = []string{"Administrative Officer", "Office Assistant", "Receptionist"}
	o5.CurrentTitles = []string{"Administrative Officer"}
	driver := ke("Driver", matching.BandSenior, 6, false)
	accountant5 := ke("Accountant", matching.BandMid, 5, false)
	juniorAcc := ke("Junior Accountant", matching.BandEntry, 4, false)
	clerkOfWorks := ke("Clerk of Works", matching.BandLead, 10, false)
	cases := []struct {
		name    string
		p       *matching.SeekerProfile
		in      matching.FitInput
		blocked bool
		penal   bool // allowed, ranked down (a one-level gap)
	}{
		// Intended blocks.
		{"school bus driver for a truck driver", trucker, in("School Bus Driver", "Long Haul Truck Driver", ""), true, false},

		{"accounts clerk for a paralegal", paralegal, in("Accounts Clerk", "Legal Clerk", ""), true, false},
		{"legal counsel for a paralegal", paralegal, in("Legal Counsel II", "Paralegal", ""), true, false},
		{"key account manager for an accountant", accountant, in("Key Account Manager", "Accountant", ""), true, false},
		{"cashier for a receptionist", receptionist, in("Cashier", "Receptionist", ""), true, false},
		{"three years for a graduate", grad, in("Registered Nurse", "Registered Nurse", "Minimum three (3) years of clinical experience."), true, false},
		{"health caregiver for a teacher", teacher, in("Caregiver", "Teacher", ""), true, false},
		{"truck driver for a procurement officer", procurement, in("Truck Driver", "Procurement Officer", ""), true, false},
		// Allowed.
		{"tipper truck driver for a truck driver", trucker, in("Tipper Truck Driver", "Long Haul Truck Driver", ""), false, false},
		{"company driver for a truck driver", trucker, in("Company Driver", "Long Haul Truck Driver", ""), false, false},
		{"front office manager for a manager", frontOffice, in("Front Office Manager", "Front Office Manager", ""), false, false},
		{"litigation clerk for a paralegal", paralegal, in("Litigation Clerk", "Legal Clerk", ""), false, false},
		{"MEAL officer for a senior specialist who does not manage", senior, in("MEAL Officer", "M&E Specialist", ""), false, false},
		{"receptionist for a receptionist of six years", receptionist, in("Receptionist", "Receptionist", ""), false, false},
		{"front desk receptionist for a receptionist", receptionist, in("Front Desk Receptionist", "Receptionist", ""), false, false},
		{"cashier for a cashier of six years", cashier, in("Cashier", "Cashier", ""), false, false},
		// Manager to individual contributor: a step down, ranked lower.
		{"guest relations executive for a front-office manager", frontOffice, in("Guest Relations Executive", "Front Office Manager", ""), false, true},
		{"sales executive for a sales manager", salesManager, in("Sales Executive", "Sales Manager", ""), false, true},
		{"business development executive for a sales manager", salesManager, in("Business Development Executive", "Sales Manager", ""), false, true},
		{"territory sales representative for a sales manager", salesManager, in("Territory Sales Representative", "Sales Manager", ""), false, true},
		{"guest relations executive for a front office supervisor", supervisor, in("Guest Relations Executive", "Front Office Supervisor", ""), false, true},
		{"front office supervisor for a front office supervisor", supervisor, in("Front Office Supervisor", "Front Office Supervisor", ""), false, false},
		// Managers and supervisors stepping down to support titles: a
		// penalty, never a block.
		// A lead-band manager steps down at most two bands: a support title
		// is three, and blocks like the Junior title it equals.
		{"receptionist for a front-office manager", frontOffice, in("Front Desk Receptionist", "Front Office Manager", ""), true, false},
		// B: the outcome does not depend on how the title is worded.
		{"B supervisor of 12 years, receptionist", fo12, in("Receptionist", "Front Office Supervisor", ""), false, true},
		{"B supervisor of 12 years, junior front office agent", fo12, in("Junior Front Office Agent", "Front Office Supervisor", ""), false, true},
		{"B finance manager, accounts clerk", financeMgr, in("Accounts Clerk", "Finance Manager", ""), true, false},
		{"B finance manager, junior accountant", financeMgr, in("Junior Accountant", "Finance Manager", ""), true, false},
		{"B HR manager, HR clerk", hrMgr, in("HR Clerk", "HR Manager", ""), true, false},
		{"B HR manager, HR assistant", hrMgr, in("HR Assistant", "HR Manager", ""), true, false},
		{"B finance director, accountant", financeDirector, in("Accountant", "Finance Director", ""), false, true},
		{"B finance director, senior accountant", financeDirector, in("Senior Accountant", "Finance Director", ""), false, true},
		{"receptionist for a front office supervisor", supervisor, in("Receptionist", "Front Office Supervisor", ""), false, true},
		{"receptionist matching a supervisor's old receptionist title", supervisorOnceReceptionist, in("Receptionist", "Receptionist", ""), false, true},
		{"farm assistant for a farm supervisor", farmSup, in("Farm Assistant", "Farm Supervisor", ""), false, true},
		{"finance intern for a finance manager stays out of reach", financeMgr, in("Finance Intern", "Finance Manager", ""), true, false},
		// M3: executives are not shown entry roles.
		{"M3 junior accountant for a finance director", financeDirector, in("Junior Accountant", "Finance Director", ""), true, false},
		{"M3 office assistant for a CEO", ceo, in("Office Assistant", "Chief Executive Officer", ""), true, false},
		{"M3 receptionist for a general manager", gm, in("Receptionist", "General Manager", ""), true, false},
		{"M3 programme assistant for a country director", countryDirector, in("Programme Assistant", "Country Director", ""), true, false},
		// M1: everyone but managers and supervisors keeps their listed roles
		// and history as their own occupation.
		{"O1 receptionist for an accountant who lists receptionist roles", o1, in("Receptionist", "Receptionist", ""), false, false},
		{"O2 cashier for an accountant who lists cashier roles", o1, in("Cashier", "Cashier", ""), false, false},
		{"O3 receptionist for an office administrator who was one", o3, in("Receptionist", "Receptionist", ""), false, false},
		{"O5 receptionist for a CV-only seeker with it third in history", o5, in("Receptionist", "Receptionist", ""), false, false},
		{"O5 front desk receptionist for the same seeker", o5, in("Front Desk Receptionist", "Receptionist", ""), false, false},
		// The listing names the seeker's own occupation alongside support duties.
		{"driver cum messenger for a driver", driver, in("Driver cum Messenger", "Driver", ""), false, false},
		{"office driver/messenger for a driver", driver, in("Office Driver/Messenger", "Driver", ""), false, false},
		{"messenger for a driver", driver, in("Office Messenger", "Driver", ""), true, false},
		{"assisting accountant for an accountant of five years", accountant5, in("Assisting Accountant", "Accountant", ""), true, false},
		// Experience a junior title already has.
		{"3 years asked of a junior accountant with 4", juniorAcc, in("Accountant", "Junior Accountant", "Minimum 3 years experience in accounting."), false, true},
		// Their own title is no level away.
		{"clerk of works for a clerk of works of ten years", clerkOfWorks, in("Clerk of Works", "Clerk of Works", ""), false, false},
		// Adjacent fields.
		{"backend developer for a data engineer", dataEngineer, in("Backend Developer", "Data Engineer", ""), false, false},
		{"data engineer for a backend developer", backend, in("Data Engineer", "Backend Developer", ""), false, false},
		{"logistics officer for a procurement officer", procurement, in("Logistics Officer", "Procurement Officer", ""), false, false},
		{"ECD caregiver for a teacher", teacher, in("ECD Caregiver", "Teacher", ""), false, false},
		// Senior and lead titles that hold support or head words.
		{"clerk of works for a civil engineer", civil, in("Clerk of Works", "Civil Engineer", ""), false, false},
		{"headteacher for a deputy headteacher", deputy, in("Headteacher", "Deputy Headteacher", ""), false, false},
		// Entry level against "2 years": a near miss.
		{"two (2) years for a graduate", grad, in("Registered Nurse", "Registered Nurse", "At least two (2) years of clinical experience."), false, true},
		{"nurse, minimum two (2) years, for a graduate", grad, in("Nurse", "Registered Nurse", "Nurse – minimum two (2) years of experience in a busy hospital."), false, true},
		{"2 years for a graduate", grad, in("Staff Nurse", "Registered Nurse", "2 years experience required."), false, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := matching.Fit(tc.p, tc.in, cal)
			require.Equal(t, tc.blocked, r.Blocked, "reason=%s gap=%d", r.Reason, r.Gap)
			if !tc.blocked {
				require.Equal(t, tc.penal, r.Gap != 0, "gap=%d", r.Gap)
				if tc.penal {
					full := tc.in
					full.Job.Description = ""
					require.Less(t, r.Score, matching.Fit(&matching.SeekerProfile{Titles: tc.p.Titles, Band: matching.BandUnknown,
						HomeCountry: "KE", AcceptCountries: []string{"KE"}}, full, cal).Score, "ranked down")
				}
			}
		})
	}
	// Ambiguous hospitality titles count as hospitality only when the
	// listing is about accommodation or food service — and only for a
	// seeker whose own work is hotel work.
	hotelSup := ke("Front Office Supervisor", matching.BandMid, 7, false)
	hotelSup.Industry = "Hospitality"
	hotelSup.Languages = []string{"en", "fr", "sw"}
	hotelChef := ke("Hotel Front Office Supervisor", matching.BandMid, 7, false)
	startedAsReceptionist := ke("Front Office Supervisor", matching.BandLead, 7, false)
	startedAsReceptionist.Titles = append(startedAsReceptionist.Titles, "Guest Relations Officer", "Receptionist")
	startedAsReceptionist.Supervises, startedAsReceptionist.Industry = true, "Hospitality"
	travelAgent := ke("Reservations Agent", matching.BandMid, 4, false)
	travelAgent.Industry = "Travel & Tourism"
	fbGRO := ke("Guest Relations Officer", matching.BandMid, 4, false)
	fbGRO.Industry = "Food & Beverage"
	cateringFO := ke("Front Office Assistant", matching.BandMid, 4, false)
	cateringFO.Industry = "Catering"
	tourismGRE := ke("Guest Relations Executive", matching.BandMid, 4, false)
	tourismGRE.Industry = "Tourism"
	hotelAccountant := ke("Administrative Officer", matching.BandMid, 4, false)
	hotelAccountant.Industry = "Hospitality"
	exHotelFO := ke("Front Office Officer", matching.BandMid, 6, false)
	exHotelFO.Titles = []string{"Front Office Officer", "Hotel Receptionist"}
	exHotelFO.CurrentTitles = []string{"Front Office Officer"}
	exHotelFO.Industry = "Banking"
	exHotelCSO := ke("Customer Service Officer", matching.BandMid, 6, false)
	exHotelCSO.Titles = []string{"Customer Service Officer", "Guest Relations Officer"}
	exHotelCSO.CurrentTitles = []string{"Customer Service Officer"}
	exHotelCSO.Industry = "Hospitality"
	exHotelGRO := ke("Guest Relations Officer", matching.BandMid, 6, false)
	exHotelGRO.Titles = []string{"Guest Relations Officer", "Hotel Front Office Agent"}
	exHotelGRO.CurrentTitles = []string{"Guest Relations Officer"}
	exHotelGRO.Industry = "Healthcare"
	bankFO := ke("Front Office Officer", matching.BandMid, 4, false)
	bankFO.Industry = "Banking"
	airline := ke("Reservations Agent", matching.BandMid, 4, false)
	airline.Industry = "Aviation"
	hospitalGRO := ke("Guest Relations Officer", matching.BandMid, 4, false)
	hospitalGRO.Industry = "Healthcare"
	lawFOM := ke("Front Office Manager", matching.BandLead, 8, false)
	lawFOM.Industry = "Legal services"
	long := func(text string) string { // a description long enough to judge
		return text + " " + strings.Repeat("The role holder works closely with the team and reports on progress every week. ", 6)
	}
	consultancy := long("Serve as the first point of contact for visitors to company offices and show houses. Ensure all guests receive a positive experience. Support hospitality arrangements for guests and stakeholders. Experience in guest relations, front office operations or hospitality.")
	job := func(title, seekerTitle, employer, lang, desc string) matching.FitInput {
		return matching.FitInput{Job: matching.JobFacts{Title: title, Country: "KE", Employer: employer, Language: lang, Description: desc},
			Semantic: 0.6, Title: 0.9, HasTitle: true, SeekerTitle: seekerTitle}
	}
	for _, hc := range []struct {
		name    string
		p       *matching.SeekerProfile
		in      matching.FitInput
		blocked bool
	}{
		// Hotel-work seekers: blocked from non-hotel listings named like hotel work.
		{"guest relations at a property consultancy", hotelSup, job("Guest Relations Executive", "Front Office Supervisor", "Accurex Leadership and Management Consultants", "en", consultancy), true},
		{"front office at a dairy", hotelSup, job("Front Office Executive", "Front Office Supervisor", "Jamii Maziwa", "en", long("Answer calls, receive visitors and keep the visitor book.")), true},
		{"hotel-titled seeker, consultancy listing", hotelChef, job("Guest Relations Executive", "Hotel Front Office Supervisor", "Accurex Consultants", "en", consultancy), true},
		{"airline check-in alone does not confirm", hotelSup, job("Reservations Officer", "Front Office Supervisor", "Skyward Travel Desk", "en", long("Handle passenger check-in and ticket changes at the airport.")), true},
		{"hotel loans alone do not confirm", hotelSup, job("Front Office Officer", "Front Office Supervisor", "Equity Group", "en", long("Advise customers on hotel loans and open accounts.")), true},
		{"rooms for admission alone do not confirm", hotelSup, job("Guest Relations Officer", "Front Office Supervisor", "Aga Khan Health Services", "en", long("Guide patients to rooms for admission and answer enquiries.")), true},
		// Confirmed hotel work.
		{"guest relations at a hotel", hotelSup, job("Guest Relations Executive", "Front Office Supervisor", "", "en", long("Welcome guests to the hotel, handle check-in queries and coordinate with housekeeping.")), false},
		{"hotel-only phrases without the word hotel", hotelSup, job("Guest Relations Executive", "Front Office Supervisor", "", "en", long("Welcome in-house guests and coordinate with housekeeping and the night audit.")), false},
		{"brand employer", hotelSup, job("Guest Relations Executive", "Front Office Supervisor", "Sarova", "en", long("Welcome visitors and answer calls.")), false},
		{"venue employer", hotelSup, job("Front Office Executive", "Front Office Supervisor", "Nairobi Transit Hotel", "en", long("Join our team.")), false},
		{"accented venue", hotelSup, job("Réceptionniste Front Office", "Front Office Supervisor", "", "en", long("Accueil des clients de l'hôtel, gestion des réservations et des chambres.")), false},
		{"Swahili venue and guests", hotelSup, job("Guest Relations Officer", "Front Office Supervisor", "", "en", long("Kupokea wageni wa hoteli na kusimamia vyumba.")), false},
		// Too little to judge, or not English: benefit of the doubt.
		{"short description", hotelSup, job("Guest Relations Executive", "Front Office Supervisor", "Accurex Consultants", "en", "Welcome visitors and answer calls."), false},
		{"no description", hotelSup, job("Guest Relations Executive", "Front Office Supervisor", "", "", ""), false},
		{"non-English listing", hotelSup, job("Guest Relations Executive", "Front Office Supervisor", "Accurex", "fr", consultancy), false},
		// L1: brands that are also ordinary names confirm only with a venue word.
		{"L1 Heritage Bank does not confirm", hotelSup, job("Front Office Officer", "Front Office Supervisor", "Heritage Bank", "en", long("Open accounts and serve customers.")), true},
		{"L1 Protea Chemicals does not confirm", hotelSup, job("Front Office Officer", "Front Office Supervisor", "Protea Chemicals", "en", long("Receive visitors and manage the switchboard.")), true},
		{"L1 Heritage Hotels confirms", hotelSup, job("Front Office Officer", "Front Office Supervisor", "Heritage Hotels", "en", long("Receive visitors and manage the switchboard.")), false},
		{"L1 Protea Hotel confirms", hotelSup, job("Front Office Officer", "Front Office Supervisor", "Protea Hotel by Marriott", "en", "Join us."), false},
		// L2: an airline, bank, hospital or insurer is never hotel work, even
		// with a short description.
		{"L2 airline with a short description", hotelSup, job("Reservations Agent", "Front Office Supervisor", "Kenya Airways", "en", "Join our team."), true},
		{"L2 bank with a short description", hotelSup, job("Front Office Officer", "Front Office Supervisor", "KCB Bank", "", "Join our team."), true},
		{"L2 hospital with a short description", hotelSup, job("Guest Relations Officer", "Front Office Supervisor", "Nairobi Hospital", "en", ""), true},
		{"L2 insurer with a short description", hotelSup, job("Front Office Officer", "Front Office Supervisor", "Britam Insurance", "en", "Join our team."), true},
		// L3: no language field, text in French or Swahili: unknown, allowed.
		{"L3 Swahili text without a language", hotelSup, job("Front Office Officer", "Front Office Supervisor", "Jamii Maziwa", "", ("Kazi ya kupokea wateja na kujibu simu katika ofisi ya kampuni kwa wakati na kwa heshima na kuhakikisha kwamba wateja wote wanahudumiwa vizuri kila siku ya kazi na kama inavyotakiwa na kampuni na wasimamizi wa ofisi na idara zote za kampuni ya Jamii kwa ujumla na ni lazima.")), false},
		{"L3 French text without a language", hotelSup, job("Front Office Officer", "Front Office Supervisor", "Groupe Atlas", "", ("Accueil des visiteurs et gestion du standard pour la société. Le poste est basé à Kinshasa et nous recherchons une personne avec une bonne présentation, des qualités de communication et le sens du service pour les clients de la société et de ses partenaires dans la ville et pour la région.")), false},
		// M2: a travel, food-and-beverage or catering industry is not hotel
		// work; nor is a hospitality industry without an ambiguous own title.
		{"I1 travel seeker, airline reservations", travelAgent, job("Reservations Agent", "Reservations Agent", "Kenya Airways", "en", long("Make and change flight bookings and handle passenger check-in.")), false},
		{"I3 food-and-beverage seeker, bank guest relations", fbGRO, job("Guest Relations Officer", "Guest Relations Officer", "Equity Bank", "en", long("Welcome customers to the banking hall and route their queries.")), false},
		{"I4 catering seeker, hospital front office", cateringFO, job("Front Office Assistant", "Front Office Assistant", "Aga Khan Hospital", "en", long("Register patients and manage the front desk queue.")), false},
		{"I6 tourism seeker, events guest relations", tourismGRE, job("Guest Relations Executive", "Guest Relations Executive", "Eventix Events", "en", long("Welcome guests at corporate conferences and product launches, manage registration and seating.")), false},
		{"hospitality-industry administrator, bank front office", hotelAccountant, job("Front Office Officer", "Administrative Officer", "KCB Bank", "en", long("Open accounts and serve customers.")), false},
		{"title names the hotel", hotelSup, job("Hotel Front Office Executive", "Front Office Supervisor", "", "en", long("Answer calls and receive visitors.")), false},
		// A supervisor who started as a receptionist: the listing matches
		// their old title, and is still not hotel work.
		{"dairy front office via an old receptionist title", startedAsReceptionist, job("Front Office/Receptionist", "Receptionist", "Jamii Maziwa", "en", long("Answer calls, receive visitors and keep the visitor book.")), true},
		// H19-H21: a past hotel job does not make a seeker a hotel seeker
		// in their current field.
		{"H19 front office officer, once a hotel receptionist, bank listing", exHotelFO, job("Front Office Officer", "Hotel Receptionist", "Equity Bank", "en", long("Open accounts, process deposits and resolve customer queries at the branch.")), false},
		{"H20 customer service officer, once in a hotel, bank listing", exHotelCSO, job("Front Office Officer", "Guest Relations Officer", "KCB Bank", "en", long("Serve customers in the banking hall.")), false},
		{"H21 hospital guest relations officer, once in a hotel", exHotelGRO, job("Guest Relations Officer", "Guest Relations Officer", "Nairobi Hospital", "en", long("Guide patients and visitors and handle complaints on the wards.")), false},
		// H23 / Low C: a hotel named after a bank is a hotel.
		{"H23 Bank Hotel Nairobi", hotelSup, job("Front Office Officer", "Front Office Supervisor", "Bank Hotel Nairobi", "en", "Join our team."), false},
		// Seekers whose own work is not hotel work keep their matches.
		{"bank front office officer", bankFO, job("Front Office Officer", "Front Office Officer", "First Bank", "en", long("Open accounts, process deposits and resolve customer queries at the branch.")), false},
		{"airline reservations agent", airline, job("Reservations Agent", "Reservations Agent", "Kenya Airways", "en", long("Make and change flight bookings and handle passenger check-in queries.")), false},
		{"hospital guest relations officer", hospitalGRO, job("Guest Relations Officer", "Guest Relations Officer", "Nairobi Hospital", "en", long("Guide patients and visitors and handle complaints on the wards.")), false},
		{"law-firm front office manager", lawFOM, job("Front Office Manager", "Front Office Manager", "Kaplan & Stratton Advocates", "en", long("Run reception, client intake and the records room for the firm.")), false},
	} {
		t.Run(hc.name, func(t *testing.T) {
			r := matching.Fit(hc.p, hc.in, cal)
			require.Equal(t, hc.blocked, r.Blocked, "reason=%s", r.Reason)
			if hc.blocked {
				require.Equal(t, "occupation", r.Reason)
			}
		})
	}

	require.Equal(t, matching.BandLead, matching.TitleBand("Senior HR Manager"))
	require.Equal(t, matching.BandSenior, matching.TitleBand("Legal Counsel"))
	require.Equal(t, matching.BandEntry, matching.TitleBand("Junior Legal Counsel"))
	require.Equal(t, matching.BandSenior, matching.TitleBand("Clerk of Works"))
	require.Equal(t, matching.BandLead, matching.TitleBand("Headteacher"))
	require.Equal(t, matching.BandLead, matching.TitleBand("Head Teacher"))

	// A manager's step down to an individual-contributor role is steeper
	// than a one-level gap: a strong match stays above the show floor, a
	// weak one falls under it.
	strong := matching.FitInput{Job: matching.JobFacts{Title: "Sales Executive", Country: "KE"}, Semantic: 0.62, Title: 0.92, HasTitle: true, SeekerTitle: "Sales Manager"}
	weak := matching.FitInput{Job: matching.JobFacts{Title: "Accountant", Country: "KE"}, Semantic: 0.56, Title: 0.86, HasTitle: true, SeekerTitle: "Finance Manager"}
	financeManager := ke("Finance Manager", matching.BandLead, 14, true)
	require.GreaterOrEqual(t, matching.Fit(salesManager, strong, cal).Score, cal.ShowFloor)
	require.Less(t, matching.Fit(financeManager, weak, cal).Score, cal.ShowFloor)
	require.Less(t, matching.StepDownFactor, matching.OneLevelFactor)

	for title, want := range map[string]bool{
		"Sales Manager": true, "Head of HR": true, "Headteacher": true,
		"Shift Supervisor": false, "Supervisor": false, "Staff Software Engineer": false, "Sales Executive": false,
	} {
		require.Equal(t, want, matching.ManagesPeople(title), title)
	}
}
