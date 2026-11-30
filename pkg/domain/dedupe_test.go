package domain

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestBuildDedupeKey_SameListingOnTwoBoards(t *testing.T) {
	cases := []struct {
		name string
		a, b [5]string // kind, company, title, place, country
	}{
		{"legal suffix and case", [5]string{"job", "Safaricom PLC", "Software Engineer", "nairobi", "KE"},
			[5]string{"job", "safaricom", "SOFTWARE ENGINEER", "nairobi", "KE"}},
		{"leading the and punctuation", [5]string{"job", "The Coca-Cola Company", "Sales Rep.", "lagos", "NG"},
			[5]string{"job", "Coca Cola Company", "Sales Rep", "lagos", "NG"}},
		{"gender markers", [5]string{"job", "Siemens AG", "Data Engineer (m/w/d)", "munich", "DE"},
			[5]string{"job", "Siemens", "Data Engineer (f/m/x)", "munich", "DE"}},
		{"entities", [5]string{"job", "Procter &amp; Gamble", "R&amp;D Lead", "cape town", "ZA"},
			[5]string{"job", "Procter & Gamble", "R&D Lead", "cape town", "ZA"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ka := BuildDedupeKey(c.a[0], c.a[1], DecodeEntities(c.a[2]), c.a[3], c.a[4])
			kb := BuildDedupeKey(c.b[0], DecodeEntities(c.b[1]), DecodeEntities(c.b[2]), c.b[3], c.b[4])
			if ka == "" || ka != kb {
				t.Fatalf("want one key, got %q and %q", ka, kb)
			}
		})
	}
}

func TestBuildDedupeKey_DistinctListings(t *testing.T) {
	base := [5]string{"job", "Acme", "Accountant", "nairobi", "KE"}
	cases := []struct {
		name  string
		other [5]string
	}{
		{"other city", [5]string{"job", "Acme", "Accountant", "mombasa", "KE"}},
		{"other country", [5]string{"job", "Acme", "Accountant", "nairobi", "UG"}},
		{"other title", [5]string{"job", "Acme", "Senior Accountant", "nairobi", "KE"}},
		{"other employer", [5]string{"job", "Acme Bank", "Accountant", "nairobi", "KE"}},
		{"other kind", [5]string{"internship", "Acme", "Accountant", "nairobi", "KE"}},
	}
	want := BuildDedupeKey(base[0], base[1], base[2], base[3], base[4])
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := BuildDedupeKey(c.other[0], c.other[1], c.other[2], c.other[3], c.other[4]); got == want {
				t.Fatalf("distinct listings share key %q", got)
			}
		})
	}
}

func TestBuildDedupeKey_UnknownPartsGiveNoKey(t *testing.T) {
	for name, args := range map[string][5]string{
		"no employer": {"job", "", "Accountant", "nairobi", "KE"},
		"no title":    {"job", "Acme", "", "nairobi", "KE"},
		"no place":    {"job", "Acme", "Accountant", "", "KE"},
		"no kind":     {"", "Acme", "Accountant", "nairobi", "KE"},
	} {
		if got := BuildDedupeKey(args[0], args[1], args[2], args[3], args[4]); got != "" {
			t.Errorf("%s: want no key, got %q", name, got)
		}
	}
}

func TestDedupePlace(t *testing.T) {
	cases := []struct {
		name, city, loc, country string
		remote                   bool
		want                     string
	}{
		{"city wins", "Nairobi", "Westlands, Nairobi", "KE", false, "nairobi"},
		{"first segment of text", "", "Nairobi, Kenya", "KE", false, "nairobi"},
		{"text equal to city spelling", "", "Nairobi", "KE", false, "nairobi"},
		{"country only text", "", "Kenya", "KE", false, ""},
		{"country code text", "", "KE", "KE", false, ""},
		{"remote", "", "Remote", "", true, "remote"},
		{"remote with country", "", "Remote, Kenya", "KE", true, "remote"},
		{"remote word not remote flag", "", "Remote job", "", false, ""},
		{"nothing", "", "", "", false, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := DedupePlace(c.city, c.loc, c.country, c.remote); got != c.want {
				t.Errorf("DedupePlace = %q, want %q", got, c.want)
			}
		})
	}
}

// Placeholder employers, vague places and countryless remote listings name
// nobody in particular: no key, so unrelated openings are never merged.
func TestBuildDedupeKey_PlaceholdersGiveNoKey(t *testing.T) {
	cases := []struct {
		name, company, place, country string
	}{
		{"confidential", "Confidential", "nairobi", "KE"},
		{"confidential company", "Confidential Company Ltd", "nairobi", "KE"},
		{"our client", "Our Client", "nairobi", "KE"},
		{"hiring company", "Hiring Company", "nairobi", "KE"},
		{"recruitment agency", "Recruitment Agency", "nairobi", "KE"},
		{"undisclosed", "Undisclosed", "nairobi", "KE"},
		{"undisclosed employer", "Undisclosed Employer", "nairobi", "KE"},
		{"n/a", "N/A", "nairobi", "KE"},
		{"multiple locations", "Acme", "multiple locations", "KE"},
		{"various", "Acme", "various", "KE"},
		{"nationwide", "Acme", "nationwide", "KE"},
		{"africa", "Acme", "africa", ""},
		{"emea", "Acme", "emea", ""},
		{"europe", "Acme", "Europe", ""},
		{"work from home", "Acme", "work from home", "KE"},
		{"flexible", "Acme", "flexible", "KE"},
		{"anywhere", "Acme", "anywhere", ""},
		{"remote without country", "Acme", "remote", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := BuildDedupeKey("job", c.company, "Accountant", c.place, c.country); got != "" {
				t.Errorf("want no key, got %q", got)
			}
		})
	}
	if BuildDedupeKey("job", "Acme", "Accountant", "remote", "KE") == "" {
		t.Error("remote with a country keeps its key")
	}
}

func TestDedupePlace_VagueTextIsNoPlace(t *testing.T) {
	for _, loc := range []string{"Multiple Locations", "Various", "Nationwide", "Africa", "Work from home", "Flexible", "Europe"} {
		if got := DedupePlace("", loc, "", false); got != "" {
			t.Errorf("DedupePlace(%q) = %q, want none", loc, got)
		}
	}
}

// One normaliser: the dedupe path and the grouping key agree on every
// ASCII-cased name (the SQL column covers exactly those), and the dedupe path
// only goes further by folding the case of other scripts.
func TestDedupeCompany_AgreesWithEmployerKey(t *testing.T) {
	names := []string{
		"Safaricom PLC", "  SAFARICOM  plc. ", "The Coca-Cola Company", "Acme, Inc.", "Smith &amp; Sons LLC",
		"Müller GmbH", "Nestlé S.A.", "Acme – Kenya", "Ltd", "the", "", " - ", "Confidential - Banking",
	}
	for _, n := range names {
		require.Equal(t, EmployerKey(n), DedupeCompany(n), "%q", n)
	}
	require.Equal(t, DedupeCompany("École Polytechnique"), DedupeCompany("ÉCOLE POLYTECHNIQUE"),
		"dedupe folds non-ASCII case")
}

func TestBuildDedupeKey_UnifiedPlaceholders(t *testing.T) {
	for _, k := range PlaceholderEmployerKeys {
		require.Empty(t, BuildDedupeKey("job", k, "Engineer", "nairobi", "KE"), "%q is a placeholder employer", k)
	}
	require.NotEmpty(t, BuildDedupeKey("job", "Safaricom", "Engineer", "nairobi", "KE"))
}

// What changed against the old normaliser, and that LegacyDedupeKey still
// reproduces the old key so rows registered under it can be found.
func TestLegacyDedupeKey(t *testing.T) {
	cases := []struct {
		name, company string
		differs       bool
	}{
		{"plain name is unchanged", "Safaricom PLC", false},
		{"case, suffix, the, ampersand unchanged", "The Smith & Sons Ltd", false},
		{"dots and hyphens unchanged", "Coca-Cola Co.", false},
		{"apostrophe now splits", "St. Mary's Hospital", true},
		{"colon now splits", "Acme: Kenya", true},
		{"parenthesis now splits", "Acme(Kenya)", true},
		{"non-ASCII upper case still folds", "ÉCOLE Ltd", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cur := BuildDedupeKey("job", tc.company, "Engineer", "nairobi", "KE")
			legacy := LegacyDedupeKey("job", tc.company, "Engineer", "nairobi", "KE")
			require.NotEmpty(t, cur)
			if tc.differs {
				require.NotEmpty(t, legacy)
				require.NotEqual(t, cur, legacy)
			} else {
				require.Empty(t, legacy, "identical keys need no legacy lookup")
			}
		})
	}
}

func TestDedupeCompany_SymbolsAndSingleCharacters(t *testing.T) {
	require.Equal(t, DedupeCompany("Acme"), DedupeCompany("Acme™"))
	require.Equal(t, DedupeCompany("Acme"), DedupeCompany("Acme® Ltd"))
	for _, n := range []string{"C++", "C#", "F#", "X"} {
		require.True(t, PlaceholderEmployer(EmployerKey(n)), "%q", n)
		require.Empty(t, BuildDedupeKey("job", n, "Engineer", "nairobi", "KE"), "%q", n)
	}
}
