package domain

import "testing"

func TestDeriveCategory(t *testing.T) {
	cases := []struct {
		title string
		want  JobCategory
	}{
		{"Senior Backend Engineer", CategoryProgramming},
		{"Junior Software Engineer (50k)", CategoryProgramming},
		{"Full-Stack Developer", CategoryProgramming},
		{"Graphic Designer", CategoryDesign},
		{"UX Researcher", CategoryDesign},
		{"Customer Experience Officer", CategoryCustomerSupport},
		{"Call Centre Agent", CategoryCustomerSupport},
		{"Digital Marketing Executive", CategoryMarketing},
		{"Sales Representative", CategorySales},
		{"Clinical Account Executive, Oncology", CategorySales},
		{"Site Reliability Engineer", CategoryDevOps},
		{"DevOps Engineer", CategoryDevOps},
		{"Product Manager", CategoryProduct},
		{"Data Analyst", CategoryData},
		{"Machine Learning Engineer", CategoryData},
		{"Engineering Manager- Data infrastructure", CategoryDevOps},
		{"Operations Manager", CategoryManagement},
		{"Sales Manager", CategorySales},
		{"Head of Finance", CategoryManagement},
		{"Registered Nurse", CategoryOther},
		{"Lead Generation Specialist", CategoryOther},
		{"Team Lead, Operations", CategoryManagement},
		// Substrings inside other words do not match.
		{"Building Guide", CategoryOther},
		{"Luxury Retail Assistant", CategoryOther},
		{"Branch Assistant - Katito", CategoryOther},
		{"Plain text", CategoryOther},
		{"", CategoryOther},
	}
	for _, c := range cases {
		if got := DeriveCategory(c.title, ""); got != c.want {
			t.Errorf("DeriveCategory(%q) = %q, want %q", c.title, got, c.want)
		}
	}
}
