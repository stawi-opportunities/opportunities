package main

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/require"
)

func TestNormalizeSearchQuery(t *testing.T) {
	cases := []struct {
		name, in, want string
	}{
		{"empty", "", ""},
		{"whitespace only", " \t\n ", ""},
		{"punctuation only", ` ( ) - "" & `, ""},
		{"title with dash and parentheses kept verbatim",
			"  Solutions Architect (Pre-sales)  -  Kansai Region ",
			"Solutions Architect (Pre-sales) - Kansai Region"},
		{"C++", "C++", "C++"},
		{"C#", " C# ", "C#"},
		{".NET", ".NET", ".NET"},
		{"ampersand", "Sales & Marketing", "Sales & Marketing"},
		{"Swahili", "Afisa wa Mauzo – Dar es Salaam", "Afisa wa Mauzo – Dar es Salaam"},
		{"French accents", "Développeur Sénior à Kigali", "Développeur Sénior à Kigali"},
		{"digits only", "2026", "2026"},
		{"no-break spaces", "Senior\u00a0Data \u00a0 Engineer", "Senior Data Engineer"},
		{"NUL byte", "nurse\x00midwife", "nurse midwife"},
		{"invalid UTF-8", "nurse\xffmidwife", "nurse midwife"},
		{"control characters only", "\x00\x01\x7f", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, normalizeSearchQuery(tc.in))
		})
	}
}

func TestNormalizeSearchQuery_CapsLongQueriesAtAWordBoundary(t *testing.T) {
	in := strings.Repeat("Développeur Sénior ", 100)
	got := normalizeSearchQuery(in)
	require.LessOrEqual(t, utf8.RuneCountInString(got), maxSearchQueryRunes)
	require.True(t, utf8.ValidString(got))
	for _, w := range strings.Fields(got) {
		require.Contains(t, []string{"Développeur", "Sénior"}, w, "a word was cut in half")
	}

	// One word longer than the cap is cut, not dropped.
	long := strings.Repeat("é", maxSearchQueryRunes+10)
	require.Equal(t, maxSearchQueryRunes, utf8.RuneCountInString(normalizeSearchQuery(long)))
}

func TestAnyTermsQuery(t *testing.T) {
	cases := []struct {
		name      string
		in        []string
		wantQuery string
		wantTerms []string
	}{
		{"none", nil, "", []string{}},
		{"plain words", []string{"registered", "nurse"}, "registered or nurse", []string{"registered", "nurse"}},
		{"operators stripped", []string{`-nurse`, `"senior`, `(pre-sales)`}, "nurse or senior or pre sales",
			[]string{"nurse", "senior", "pre sales"}},
		{"a bare or is not an operator", []string{"or", "Sales or Marketing"}, "Sales Marketing",
			[]string{"Sales Marketing"}},
		{"punctuation-only terms dropped", []string{"C++", "#", " "}, "C", []string{"C"}},
		{"accents kept", []string{"Développeur", "Mauzo"}, "Développeur or Mauzo", []string{"Développeur", "Mauzo"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			q, terms := anyTermsQuery(tc.in)
			require.Equal(t, tc.wantQuery, q)
			require.Equal(t, tc.wantTerms, terms)
		})
	}
}

func TestSplitStopwordAcronyms(t *testing.T) {
	cases := []struct {
		name, in, wantRest string
		want               []string
	}{
		{"none", "Registered Nurse", "Registered Nurse", nil},
		{"IT alone", "IT", "", []string{"IT"}},
		{"it lower case, first word", "it support Nairobi", "support Nairobi", []string{"IT"}},
		{"it lower case, whole query", "it", "", []string{"IT"}},
		{"It title case, first word", "It Support", "Support", []string{"IT"}},
		{"it lower case later is the pronoun", "is it remote", "is it remote", nil},
		{"get it done", "get it done", "get it done", nil},
		{"make it count", "make it count", "make it count", nil},
		{"IT upper case later is the acronym", "Head of IT", "Head of", []string{"IT"}},
		{"leading it, later it", "it make it count", "make it count", []string{"IT"}},
		{"punctuated", "(IT) Officer", "Officer", []string{"IT"}},
		{"once each", "IT it IT", "it", []string{"IT"}},
		{"OR upper case is theatre", "OR Nurse", "Nurse", []string{"OR"}},
		{"or lower case first word stays text", "or nurse", "or nurse", nil},
		{"or lower case stays text", "Sales or Marketing", "Sales or Marketing", nil},
		{"both", "IT OR", "", []string{"IT", "OR"}},
		{"not inside words", "Submit Orders", "Submit Orders", nil},
		{"AI, HR, PR are not stop words", "AI HR PR", "AI HR PR", nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rest, acr := splitStopwordAcronyms(tc.in)
			require.Equal(t, tc.wantRest, rest)
			var words []string
			for _, a := range acr {
				words = append(words, a.word)
			}
			require.Equal(t, tc.want, words)
		})
	}
}

func TestOrderSignature_BindsTitleQ(t *testing.T) {
	keys := queryKeys("relevance", "title_rank", "score", true)
	base := orderSignature(keys, "nurse", "nurse")
	require.Equal(t, base, orderSignature(keys, "nurse", "nurse"))
	require.NotEqual(t, base, orderSignature(keys, "nurse", ""), "a cursor cut with a title rank resumes only that rank")
	require.NotEqual(t, base, orderSignature(keys, "nurse", "registered nurse"))
	require.NotEqual(t, orderSignature(keys, "ab", ""), orderSignature(keys, "a", "b"), "q and titleQ are separated")
}
