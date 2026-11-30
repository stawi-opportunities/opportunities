package main

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// maxSearchQueryRunes caps the free-text query. A pasted job title or a
// sentence fits; a pasted job description is cut at a word boundary so it
// cannot build a tsquery of thousands of terms.
const maxSearchQueryRunes = 256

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
