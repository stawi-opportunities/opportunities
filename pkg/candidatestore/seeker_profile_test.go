package candidatestore_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/candidatestore"
	"github.com/stawi-opportunities/opportunities/pkg/matching"
)

func TestSeekerProfileFromFields_ReadsTheCV(t *testing.T) {
	pf := &candidatestore.ProfileFields{
		CurrentTitle:    "Senior Accountant",
		TargetJobTitle:  "Finance Manager",
		Seniority:       "Senior",
		YearsExperience: 7,
		PreferredRoles:  []string{"Financial Controller", "finance manager", "fully remote roles (contract or permanent)", "leadership positions"},
		StrongSkills:    []string{"IFRS", "Audit"},
		Skills:          []string{"Excel", "audit"},
		Industries:      []string{"Finance"},
		Languages:       []string{"English (fluent)", "Yoruba - native", "French (basic)"},
		Locations:       []string{"Ikeja, Lagos, Nigeria", "Accra"},
		RemotePref:      "flexible",
		WorkHistory:     []map[string]any{{"title": "Senior Accountant"}, {"title": "Accounts Officer"}},
	}
	p := candidatestore.SeekerProfileFromFields(pf)
	require.Equal(t, []string{"Finance Manager", "Senior Accountant", "Financial Controller", "Accounts Officer"}, p.Titles)
	require.Equal(t, matching.BandSenior, p.Band)
	require.Equal(t, "NG", p.HomeCountry)
	require.Equal(t, []string{"NG", "GH"}, p.AcceptCountries)
	require.False(t, p.RemoteOnly, "flexible is not remote-only")
	require.ElementsMatch(t, []string{"en", "yo", "fr"}, p.Languages)
	require.Equal(t, []string{"IFRS", "Audit", "Excel"}, p.Skills)
	require.True(t, p.Known())
	require.Nil(t, candidatestore.SeekerProfileFromFields(nil))
}

func TestSeniorityBand(t *testing.T) {
	cases := []struct {
		level string
		years int
		want  int
	}{
		{"Senior", 0, matching.BandSenior},
		{"mid-level", 0, matching.BandMid},
		{"Entry level", 0, matching.BandEntry},
		{"Graduate", 0, matching.BandEntry},
		{"Executive", 0, matching.BandExec},
		{"Team Lead", 0, matching.BandLead},
		{"", 1, matching.BandEntry},
		{"", 3, matching.BandMid},
		{"", 7, matching.BandSenior},
		{"", 15, matching.BandLead},
		{"", 0, matching.BandUnknown},
	}
	for _, tc := range cases {
		require.Equal(t, tc.want, candidatestore.SeniorityBand(tc.level, tc.years), "%q %d", tc.level, tc.years)
	}
}

func TestLanguageCodes(t *testing.T) {
	require.Equal(t, []string{"en"}, candidatestore.LanguageCodes(nil))
	require.ElementsMatch(t, []string{"en", "sw"}, candidatestore.LanguageCodes([]string{"English", "Kiswahili (native)"}))
	require.ElementsMatch(t, []string{"fr", "en"}, candidatestore.LanguageCodes([]string{"fr"}), "English is always workable")
	require.ElementsMatch(t, []string{"sw", "en"}, candidatestore.LanguageCodes([]string{"Kiswahili"}))
}

func TestSeekerProfileFromFields_RemoteOnly(t *testing.T) {
	cases := []struct {
		name string
		pf   candidatestore.ProfileFields
		want bool
	}{
		{"remote preference", candidatestore.ProfileFields{RemotePref: "remote"}, true},
		{"flexible", candidatestore.ProfileFields{RemotePref: "flexible"}, false},
		{"summary says remote only", candidatestore.ProfileFields{Bio: "I am only open to remote work."}, true},
		{"hybrid", candidatestore.ProfileFields{RemotePref: "hybrid"}, false},
		{"nothing said", candidatestore.ProfileFields{}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tc.pf.CurrentTitle = "Engineer"
			require.Equal(t, tc.want, candidatestore.SeekerProfileFromFields(&tc.pf).RemoteOnly)
		})
	}
}

func TestRemoteOnlyStated(t *testing.T) {
	for text, want := range map[string]bool{
		"Senior Backend Engineer (Go / Python) — seeking fully remote roles only": true,
		"Senior DevOps / Platform Engineer — REMOTE ONLY":                         true,
		"Content Writer & Editor | Remote only":                                   true,
		"Seeking remote-only roles in customer support":                           true,
		"I am only open to remote work":                                           true,
		"Remote is great, Kumasi or Accra hybrid fine.":                           false,
		"Comfortable working remotely or hybrid":                                  false,
	} {
		require.Equal(t, want, candidatestore.RemoteOnlyStated(text), text)
	}
}

func TestSeekerProfileFromFields_ManagersAndGenericTitles(t *testing.T) {
	p := candidatestore.SeekerProfileFromFields(&candidatestore.ProfileFields{
		CurrentTitle: "Regional Sales Manager", Seniority: "Senior", YearsExperience: 13,
		PreferredRoles: []string{"Associate", "Volunteer", "Head of Sales"},
	})
	require.True(t, p.Manages)
	require.Equal(t, matching.BandLead, p.Band, "a manager is at least lead level")
	require.Equal(t, []string{"Regional Sales Manager", "Head of Sales"}, p.Titles, "generic titles are dropped")
	require.Equal(t, []string{"Regional Sales Manager"}, p.CurrentTitles, "current titles: target and current only")

	ic := candidatestore.SeekerProfileFromFields(&candidatestore.ProfileFields{CurrentTitle: "M&E Specialist", YearsExperience: 10})
	require.False(t, ic.Manages)

	// A supervisor leads a shift, not a function: not a manager, and the
	// title does not lift them to lead level.
	sup := candidatestore.SeekerProfileFromFields(&candidatestore.ProfileFields{CurrentTitle: "Warehouse Supervisor", YearsExperience: 7})
	require.False(t, sup.Manages)
	require.True(t, sup.Supervises, "a supervisor still steps down mildly to frontline titles")
	require.Equal(t, matching.BandSenior, sup.Band)
	require.False(t, p.Supervises)
}

func TestAvoidableCountries_StatedPreferencesWin(t *testing.T) {
	p := &matching.SeekerProfile{HomeCountry: "KE", AcceptCountries: []string{"KE", "GB"}}
	require.Equal(t, []string{"DE", "FR"}, candidatestore.AvoidableCountries(p, []string{"de", "GB", "KE", " ", "DE", "FR"}))
	require.Nil(t, candidatestore.AvoidableCountries(p, nil))
}

// A seeker without a CV is matched on what onboarding stored: the target
// title and the occupations picked, never the employment types the chat
// keeps in the same list.
func TestSeekerProfileFromFields_CVLessOccupations(t *testing.T) {
	p := candidatestore.SeekerProfileFromFields(&candidatestore.ProfileFields{
		TargetJobTitle: "House help",
		PreferredRoles: []string{"House help", "Cook", "Full-time", "part time"},
		Countries:      []string{"KE"},
		Languages:      []string{"en", "sw"},
	})
	require.Equal(t, []string{"House help", "Cook"}, p.Titles[:2], "stated occupations first")
	require.NotContains(t, p.Titles, "Full-time")
	require.NotContains(t, p.Titles, "part time")
	require.Equal(t, "KE", p.HomeCountry)
	require.Contains(t, p.Languages, "sw")
}

func TestSeekerProfile_LanguagesUnstated(t *testing.T) {
	t.Parallel()
	require.True(t, candidatestore.SeekerProfileFromFields(&candidatestore.ProfileFields{}).LanguagesUnstated)
	p := candidatestore.SeekerProfileFromFields(&candidatestore.ProfileFields{Languages: []string{"Tagalog", "Kinyarwanda", "Dholuo"}})
	require.False(t, p.LanguagesUnstated)
	require.Equal(t, []string{"tl", "rw", "en"}, p.Languages)
}
