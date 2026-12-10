package domain_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
)

func TestListingTitle_DropsEmployerMentionAndFiller(t *testing.T) {
	cases := []struct {
		name, title, company, want string
	}{
		{"plain", "Fleet Team Lead", "Victory Farms", "fleet team lead"},
		{"at employer", "Fleet Team Lead at Victory Farms", "Victory Farms", "fleet team lead"},
		{"job employer", "Fleet Team Lead Job Victory Farms", "Victory Farms", "fleet team lead"},
		{"dash employer", "Driver - Coinbox Limited", "Coinbox", "driver"},
		{"trailing job", "Driver Job", "Coinbox", "driver"},
		{"reference number", "Senior Electrician Ref: 4418", "NDC Personnel", "senior electrician"},
		{"gender marker", "Koch (m/w/d)", "Hotel X", "koch"},
		{"at a place is kept", "Teacher at Home", "Bright Kids", "teacher at home"},
		{"employer-only title stays", "Victory Farms", "Victory Farms", "victory farms"},
		{"empty", "", "Acme", ""},
		{"one-word employer needs a connector", "Customer Care", "Care", "customer care"},
		{"one-word employer after at", "Cook at Serena", "Serena", "cook"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, domain.ListingTitle(tc.title, tc.company))
		})
	}
}

func TestSameEmployer(t *testing.T) {
	cases := []struct {
		a, b string
		want bool
	}{
		{"Mikano Internation", "Mikano International", true},
		{"Danish Refugee Council", "Danish Refugee Council (DRC)", true},
		{"NDC Personnel", "NDC Personnel & Contractors CC", true},
		{"Coinbox", "Coinbox Limited", true},
		{"Victory Farms", "victory farms ltd", true},
		{"Kenya", "Kenya Power", false},
		{"Kenya Power", "Kenya Airways", false},
		{"Acme", "Acme Holdings", false},
		{"", "Acme", false},
		{"Confidential", "Confidential", false},
	}
	for _, tc := range cases {
		t.Run(tc.a+"|"+tc.b, func(t *testing.T) {
			require.Equal(t, tc.want, domain.SameEmployer(tc.a, tc.b))
			require.Equal(t, tc.want, domain.SameEmployer(tc.b, tc.a), "symmetric")
		})
	}
}

func TestListingKey_IgnoresLocationAndFormatting(t *testing.T) {
	base := domain.ListingKey("job", "Fleet Team Lead", "Victory Farms", "KE")
	require.NotEmpty(t, base)
	require.Equal(t, base, domain.ListingKey("job", "Fleet Team Lead Job Victory Farms", "Victory Farms", "ke"))
	require.Equal(t, base, domain.ListingKey("job", "Fleet Team Lead at Victory Farms", "VICTORY FARMS LTD", "KE"))
	require.Equal(t, domain.ListingKey("job", "Mechanical Operator", "Mikano Internation", "NG"),
		domain.ListingKey("job", "Mechanical Operator", "Mikano International", "NG"))

	for name, key := range map[string]string{
		"other country":  domain.ListingKey("job", "Fleet Team Lead", "Victory Farms", "UG"),
		"other title":    domain.ListingKey("job", "Logistics Team Lead", "Victory Farms", "KE"),
		"other kind":     domain.ListingKey("tender", "Fleet Team Lead", "Victory Farms", "KE"),
		"other employer": domain.ListingKey("job", "Fleet Team Lead", "Twiga Foods", "KE"),
	} {
		require.NotEqual(t, base, key, name)
	}
	for name, key := range map[string]string{
		"no country":           domain.ListingKey("job", "Driver", "Coinbox", ""),
		"no employer":          domain.ListingKey("job", "Driver", "", "NG"),
		"placeholder employer": domain.ListingKey("job", "Driver", "Confidential", "NG"),
		"one-letter employer":  domain.ListingKey("job", "Driver", "X", "NG"),
		"no title":             domain.ListingKey("job", "", "Coinbox", "NG"),
	} {
		require.Empty(t, key, name)
	}
}

func TestSameListing(t *testing.T) {
	cook := domain.ListingFacts{Kind: "job", Title: "Medical Officer", Company: "Southrift Hospital", Country: "KE", Place: "nairobi"}
	cases := []struct {
		name string
		b    domain.ListingFacts
		want bool
	}{
		{"country-only copy", domain.ListingFacts{Kind: "job", Title: "Medical Officer", Company: "Southrift Hospital", Country: "KE"}, true},
		{"same place", domain.ListingFacts{Kind: "job", Title: "Medical Officer", Company: "Southrift Hospital", Country: "KE", Place: "nairobi"}, true},
		{"other town", domain.ListingFacts{Kind: "job", Title: "Medical Officer", Company: "Southrift Hospital", Country: "KE", Place: "mombasa"}, false},
		{"other country", domain.ListingFacts{Kind: "job", Title: "Medical Officer", Company: "Southrift Hospital", Country: "UG"}, false},
		{"other employer", domain.ListingFacts{Kind: "job", Title: "Medical Officer", Company: "Southrift Clinic", Country: "KE"}, false},
		{"title variant", domain.ListingFacts{Kind: "job", Title: "Medical Officer at Southrift Hospital", Company: "Southrift Hospital", Country: "KE"}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, domain.SameListing(cook, tc.b))
			require.Equal(t, tc.want, domain.SameListing(tc.b, cook), "symmetric")
		})
	}
}
