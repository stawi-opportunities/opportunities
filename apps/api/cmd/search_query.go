package main

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// maxSearchQueryRunes caps the free-text query. A pasted job title or a
// sentence fits; a pasted job description is cut at a word boundary so it
// cannot build a tsquery of thousands of terms.
const maxSearchQueryRunes = 256

// maxQueryVariants caps how many other names of an occupation a query is
// widened with (roles.QueryVariants), so the tsquery stays small.
const maxQueryVariants = 12

// normalizeSearchQuery is the user's query as the search matches it:
// invalid UTF-8 and control characters (NUL among them, which PostgreSQL
// rejects in text) turned into spaces, whitespace collapsed, capped at
// maxSearchQueryRunes, and "" when it holds no letter or digit ("()", "-",
// quotes alone browse instead of matching nothing).
//
// The text keeps its punctuation: it reaches PostgreSQL through
// plainto_tsquery, which tokenises it with the same parser as search_tsv
// and reads no operators, so "Pre-sales", "C++" and ".NET" lex exactly as
// they do in the listing, and " - Kansai", "(…)", quotes and "or" in a
// pasted title stay plain words. websearch_to_tsquery would read " - Kansai"
// as NOT kansai and drop the very listing whose title was pasted.
func normalizeSearchQuery(q string) string {
	q = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, strings.ToValidUTF8(q, " "))
	q = strings.Join(strings.Fields(q), " ")
	if !strings.ContainsFunc(q, isWordRune) {
		return ""
	}
	if utf8.RuneCountInString(q) <= maxSearchQueryRunes {
		return q
	}
	cut := string([]rune(q)[:maxSearchQueryRunes])
	if i := strings.LastIndexByte(cut, ' '); i > 0 {
		cut = cut[:i]
	}
	return cut
}

// anyTermsQuery is the websearch_to_tsquery text matching any one of terms.
// Only letters and digits survive, so a term cannot carry its own
// operators (-negation, "phrases", or); the " or " joins are the only ones.
func anyTermsQuery(terms []string) (string, []string) {
	kept := make([]string, 0, len(terms))
	for _, t := range terms {
		words := strings.FieldsFunc(t, func(r rune) bool { return !isWordRune(r) })
		words = removeOr(words)
		if len(words) > 0 {
			kept = append(kept, strings.Join(words, " "))
		}
	}
	return strings.Join(kept, " or "), kept
}

func removeOr(words []string) []string {
	out := words[:0]
	for _, w := range words {
		if !strings.EqualFold(w, "or") {
			out = append(out, w)
		}
	}
	return out
}

func isWordRune(r rune) bool { return unicode.IsLetter(r) || unicode.IsNumber(r) }

// stopwordAcronym is an acronym the english text-search dictionary drops as
// a stop word: "IT" is "it", "OR" (operating theatre) is "or". Left in the
// tsquery text, q=IT would match nothing and "IT jobs" would match every
// listing saying "jobs". AI, HR and PR are not stop words, so search_tsv
// already matches them.
//
// The upper-case form is the acronym anywhere in q. Another casing is the
// stop word ("is it remote", "Sales or Marketing"), except that a leading
// "it" is the acronym when leadingAnyCase: people type "it support" and
// "it jobs", while a query rarely starts with the pronoun.
type stopwordAcronym struct {
	word           string
	leadingAnyCase bool
}

var stopwordAcronyms = []stopwordAcronym{
	{word: "IT", leadingAnyCase: true},
	{word: "OR"},
}

// pattern is the PostgreSQL regex matching the acronym as a whole word.
func (a stopwordAcronym) pattern() string { return `\m` + a.word + `\M` }

// operator is the title regex match operator: ~* where titles spell the
// acronym in any case ("It Support"), ~ where only the upper case is it.
func (a stopwordAcronym) operator() string {
	if a.leadingAnyCase {
		return "~*"
	}
	return "~"
}

// is reports whether token is the acronym; first is true for q's first word.
func (a stopwordAcronym) is(token string, first bool) bool {
	return token == a.word || (first && a.leadingAnyCase && strings.EqualFold(token, a.word))
}

// splitStopwordAcronyms takes the stop-word acronyms out of q: rest is the
// text left for plainto_tsquery, acronyms the ones q holds, each once.
func splitStopwordAcronyms(q string) (rest string, acronyms []stopwordAcronym) {
	kept := make([]string, 0, 8)
	for n, tok := range strings.Fields(q) {
		core := strings.TrimFunc(tok, func(r rune) bool { return !isWordRune(r) })
		i := slices.IndexFunc(stopwordAcronyms, func(a stopwordAcronym) bool { return a.is(core, n == 0) })
		if i < 0 {
			kept = append(kept, tok)
			continue
		}
		if !slices.Contains(acronyms, stopwordAcronyms[i]) {
			acronyms = append(acronyms, stopwordAcronyms[i])
		}
	}
	return strings.Join(kept, " "), acronyms
}
