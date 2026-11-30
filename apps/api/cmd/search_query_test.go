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
