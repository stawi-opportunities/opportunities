package domain

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSplitTitleEmployer(t *testing.T) {
	cases := []struct {
		name, title, employer string
		wantTitle, wantEmp    string
		split                 bool
	}{
		{"employer equals title", "Farm Poultry Attendant at Regal Bablo Farms", "Farm Poultry Attendant at Regal Bablo Farms",
			"Farm Poultry Attendant", "Regal Bablo Farms", true},
		{"employer equals title, other case and spacing", "Montessori Teacher at  Little Angels School", "montessori teacher at little angels school",
			"Montessori Teacher", "Little Angels School", true},
		{"employer missing", "Mtswachi at Mama Ngina Home", "", "Mtswachi", "Mama Ngina Home", true},
		{"split at the last at", "Head of Data at Scale at Acme Ltd", "", "Head of Data at Scale", "Acme Ltd", true},
		{"number-led employer", "Cashier at 7 Eleven", "", "Cashier", "7 Eleven", true},
		{"dash before the tail", "Chef - at Serena Hotel", "", "Chef", "Serena Hotel", true},
		{"a real employer is kept", "Nurse at Aga Khan Hospital", "Aga Khan University Hospital",
			"Nurse at Aga Khan Hospital", "Aga Khan University Hospital", false},
		{"no at", "Accountant", "", "Accountant", "", false},
		{"phrase, not a name", "Work at Home Data Entry", "", "Work at Home Data Entry", "", false},
		{"lower-case tail", "Driver at night shifts", "", "Driver at night shifts", "", false},
		{"employer starting with The", "Nurse at The Nairobi Hospital", "", "Nurse", "The Nairobi Hospital", true},
		{"lower-case article", "Cook at a busy hotel", "", "Cook at a busy hotel", "", false},
		{"sentence-long tail", "Nurse at Clinic One Two Three Four Five Six Seven Eight", "",
			"Nurse at Clinic One Two Three Four Five Six Seven Eight", "", false},
		{"nothing before at", "at Acme", "", "at Acme", "", false},
		{"word containing at", "Data Analyst Kenya", "", "Data Analyst Kenya", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotT, gotE, ok := SplitTitleEmployer(tc.title, tc.employer)
			require.Equal(t, tc.split, ok)
			require.Equal(t, tc.wantTitle, gotT)
			require.Equal(t, tc.wantEmp, gotE)
		})
	}
}
