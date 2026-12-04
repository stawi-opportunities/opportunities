package roles

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestQueryVariants_SwahiliAndEnglishNames(t *testing.T) {
	tests := []struct {
		q        string
		contains []string
	}{
		{"mpishi", []string{"cook", "chef"}},
		{"Mpishi Nairobi", []string{"cook nairobi", "chef nairobi"}},
		{"cook", []string{"mpishi", "chef"}},
		{"watchman", []string{"security guard", "askari", "mlinzi"}},
		{"askari", []string{"security guard", "watchman"}},
		{"security guard kisumu", []string{"watchman kisumu", "askari kisumu"}},
		{"dereva", []string{"driver", "chauffeur"}},
		{"housegirl", []string{"house help", "nanny", "maid"}},
		{"house help", []string{"housegirl", "nanny"}},
		{"shamba", []string{"farm worker", "farm hand"}},
		{"vibarua", []string{"casual worker", "kibarua"}},
		{"polisi", []string{"police officer", "police constable"}},
		{"baharia", []string{"seafarer", "seaman"}},
		{"rubani", []string{"pilot"}},
		{"mwanajeshi", []string{"soldier"}},
	}
	for _, tc := range tests {
		t.Run(tc.q, func(t *testing.T) {
			got := QueryVariants(tc.q, 20)
			for _, want := range tc.contains {
				require.Contains(t, got, want)
			}
			require.NotContains(t, got, strings.Join(words(tc.q), " "), "q itself is not a variant")
		})
	}
}

func TestQueryVariants_NoOccupationNoLimit(t *testing.T) {
	require.Empty(t, QueryVariants("software engineer", 10))
	require.Empty(t, QueryVariants("guard", 10), "a bare guard is too broad (Data Guard, guard against)")
	require.Empty(t, QueryVariants("", 10))
	require.Empty(t, QueryVariants("cook", 0))
	require.Len(t, QueryVariants("house help", 3), 3)
}

// "security guard" is replaced whole, not as "security" + another name of
// "guard".
func TestQueryVariants_LongestNameIsReplaced(t *testing.T) {
	got := QueryVariants("security guard", 20)
	require.Contains(t, got, "watchman")
	require.NotContains(t, got, "security watchman")
}

func TestEquivalents(t *testing.T) {
	require.Equal(t, []string{"Cook"}, Equivalents("Mpishi"))
	require.Equal(t, []string{"Mpishi"}, Equivalents("Cook"))
	require.Equal(t, []string{"Cook", "Mpishi"}, Equivalents("Chef"))
	require.Equal(t, []string{"Security guard", "Mlinzi"}, Equivalents("Watchman"))
	require.Equal(t, []string{"Driver"}, Equivalents("dereva"))
	require.Equal(t, []string{"House help", "Mfanyakazi wa nyumbani"}, Equivalents("Housegirl"))
	require.Empty(t, Equivalents("Head Chef"))
	require.Empty(t, Equivalents("Software Engineer"))
	require.Empty(t, Equivalents(""))
}

func TestAlternatives_SplitTheNameFromTheRest(t *testing.T) {
	alts := Alternatives("Mpishi Nairobi", 20)
	require.Contains(t, alts, Alternative{Name: "cook", Rest: "nairobi", Text: "cook nairobi"})
	require.Contains(t, Alternatives("askari", 20), Alternative{Name: "security guard", Text: "security guard"})
	require.Contains(t, Alternatives("yaya", 20), Alternative{Name: "house help", Text: "house help", Unless: []string{"in-house"}})
	require.Contains(t, Alternatives("yaya", 20), Alternative{Name: "nanny", Text: "nanny"}, "only the name the words confuse is ruled out")
}

func TestCanonical(t *testing.T) {
	cases := map[string]string{
		"mpishi":                   "Cook",
		"Askari":                   "Security guard",
		"  Mfanyakazi wa nyumbani": "House help",
		"salonist":                 "Hairdresser",
		"Shamba boy":               "Farm worker",
	}
	for in, want := range cases {
		got, ok := Canonical(in)
		if !ok || got != want {
			t.Errorf("Canonical(%q) = %q, %v; want %q", in, got, ok, want)
		}
	}
	for _, in := range []string{"", "head chef", "software developer"} {
		if got, ok := Canonical(in); ok {
			t.Errorf("Canonical(%q) = %q; want none", in, got)
		}
	}
}
