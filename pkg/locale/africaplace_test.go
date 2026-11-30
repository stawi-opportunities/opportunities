package locale

import "testing"

func TestNamesAfricanPlace(t *testing.T) {
	cases := []struct {
		in   string
		want bool
	}{
		{"/global/en/job/front-office-supervisor-in-fairmont-the-norfolk-nairobi-kenya-jid-113082", true},
		{"/job/Dar-es-Salaam-Relationship-Manager/1234/", true},
		{"/job/Kampala-Teller-UG/5678/", true},
		{"/job/Johannesburg-Analyst/42/", true},
		{"/jobs/sales-lead-cote-d-ivoire", true},
		{"/jobs/engineer-democratic-republic-of-the-congo", true},
		{"/job/south_africa_finance_manager", true},
		{"/jobs/country-director-south-sudan", true},
		{"/job/Accra-Ops/9/", true},
		{"/global/en/job/chef-de-partie-in-sofitel-london-united-kingdom-jid-1", false},
		{"/job/Singapore-Analyst/77/", false},
		{"/job/Kentucky-Driver/1/", false},         // not "kenya"
		{"/job/Marketing-Manager-Paris/2/", false}, // "mar" is no country here
		{"", false},
	}
	for _, tc := range cases {
		if got := NamesAfricanPlace(tc.in); got != tc.want {
			t.Errorf("NamesAfricanPlace(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

func TestAfricanCountryIn(t *testing.T) {
	for in, want := range map[string]string{
		"National Project Coordinator ProAgro Youth -  NOA Zambia (DC)": "ZM",
		"Fairmont The Norfolk, Nairobi, Kenya":                          "KE",
		"/job/Dar-es-Salaam-Relationship-Manager/1/":                    "TZ",
		"Country Director, South Sudan":                                 "SS",
		"Geneva Director":                                               "",
	} {
		if got := AfricanCountryIn(in); got != want {
			t.Errorf("AfricanCountryIn(%q) = %q, want %q", in, got, want)
		}
	}
}
