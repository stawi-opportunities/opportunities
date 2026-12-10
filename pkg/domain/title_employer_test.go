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
		{"employer missing", "Mtswachi at Mama Ngina Children's Home", "", "Mtswachi", "Mama Ngina Children's Home", true},
		{"split at the last at", "Head of Data at Scale at Acme Ltd", "", "Head of Data at Scale", "Acme Ltd", true},
		{"number-led employer", "Cashier at 7 Eleven Supermarket", "", "Cashier", "7 Eleven Supermarket", true},
		{"dash before the tail", "Chef - at Serena Hotel", "", "Chef", "Serena Hotel", true},
		{"country word last is a place", "Engineer at Total Energies Kenya", "", "Engineer at Total Energies Kenya", "", false},
		{"bank", "Teller at Equity Bank", "", "Teller", "Equity Bank", true},
		{"supermarket", "Cashier at Naivas Supermarket", "", "Cashier", "Naivas Supermarket", true},
		{"legal suffix", "Agent at KCB Group PLC", "", "Agent", "KCB Group PLC", true},
		{"saint", "Teacher at St. Mary's School", "", "Teacher", "St. Mary's School", true},
		{"parenthetical country", "Accountant at Acme Ltd (Kenya)", "", "Accountant", "Acme Ltd (Kenya)", true},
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
		{"a town", "Driver at Nairobi", "", "Driver at Nairobi", "", false},
		{"a country", "Agent at Kenya", "", "Agent at Kenya", "", false},
		{"an estate, capitalised At", "Housekeeper At Karen", "", "Housekeeper At Karen", "", false},
		{"a branch", "Cashier at Westlands Branch", "", "Cashier at Westlands Branch", "", false},
		{"head office", "Teller at Head Office", "", "Teller at Head Office", "", false},
		{"remote", "Software Engineer at Remote", "", "Software Engineer at Remote", "", false},
		{"various locations", "Sales Agent at Various Locations", "", "Sales Agent at Various Locations", "", false},
		{"a level", "Teacher at Primary Level", "", "Teacher at Primary Level", "", false},
		{"Title Case article", "Nurse At A Private Clinic", "", "Nurse At A Private Clinic", "", false},
		{"pay", "Sales Rep at Ksh 30,000", "", "Sales Rep at Ksh 30,000", "", false},
		{"pay shorthand", "Driver at 30k", "", "Driver at 30k", "", false},
		{"town, country", "Driver at Nairobi, Kenya", "", "Driver at Nairobi, Kenya", "", false},
		{"town, country 2", "Accountant at Lagos, Nigeria", "", "Accountant at Lagos, Nigeria", "", false},
		{"town country", "Teacher at Kampala Uganda", "", "Teacher at Kampala Uganda", "", false},
		{"region", "Sales at East Africa", "", "Sales at East Africa", "", false},
		{"pan africa", "Manager at Pan Africa", "", "Manager at Pan Africa", "", false},
		{"area after an org word", "Nurse at Nairobi Hospital Area", "", "Nurse at Nairobi Hospital Area", "", false},
		{"school level", "Teacher at Primary School Level", "", "Teacher at Primary School Level", "", false},
		{"kind of place", "Nurse at Private Clinic", "", "Nurse at Private Clinic", "", false},
		{"health centre", "Officer at Health Centre", "", "Officer at Health Centre", "", false},
		{"flower farm", "Worker at Flower Farm", "", "Worker at Flower Farm", "", false},
		{"sector", "Sales Executive at Real Estate", "", "Sales Executive at Real Estate", "", false},
		{"sector 2", "Agent at Medical Insurance", "", "Agent at Medical Insurance", "", false},
		{"stop word with punctuation", "Driver at Remote, Kenya Ltd", "", "Driver at Remote, Kenya Ltd", "", false},
		{"lower-casing grows bytes", "ȺȺȺȺȺ at X", "", "ȺȺȺȺȺ at X", "", false},
		{"lower-casing shrinks bytes", "İİİİİİİİİİİİ at Foo Ltd", "", "İİİİİİİİİİİİ", "Foo Ltd", true},
		{"equal employer, but a town", "Driver at Nairobi", "Driver at Nairobi", "Driver at Nairobi", "Driver at Nairobi", false},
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
