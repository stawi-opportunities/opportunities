package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// The listing key is the loose identity a listing keeps across boards and
// re-posts, where the cross-source dedupe key (BuildDedupeKey) is strict.
// Boards format one opening differently: "Fleet Team Lead", "Fleet Team
// Lead at Victory Farms" and "Fleet Team Lead Job Victory Farms"; "Mikano
// Internation" (truncated) and "Mikano International"; "Danish Refugee
// Council (DRC)"; a town on one board and only the country on another. The
// key is the kind, the title without the employer mention and filler, the
// country and the employer's first word. Listings sharing a key are then
// compared in full (SameListing): employers must be the same name or one a
// truncation of the other, and their places must not name two different
// towns.

// parenthetical is an aside such as an acronym: "(DRC)".
var parenthetical = regexp.MustCompile(`\([^()]*\)`)

// titleFiller are trailing words a board adds around the role.
var titleFiller = map[string]bool{"job": true, "jobs": true, "vacancy": true, "vacancies": true}

// employerConnector joins a role to the employer it names: "X at Y".
var employerConnector = map[string]bool{"at": true, "with": true, "for": true, "job": true, "jobs": true}

func listingTokens(s string) []string {
	return strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
}

// ListingEmployer is the employer as the listing key compares it:
// EmployerKey without parenthetical asides ("Danish Refugee Council
// (DRC)" is "danish refugee council").
func ListingEmployer(company string) string {
	return DedupeCompany(parenthetical.ReplaceAllString(DecodeEntities(company), " "))
}

// ListingTitle is the title as the listing key compares it: DedupeTitle
// without a reference number ("Ref: 4418"), without the employer named at
// its end ("... at Victory Farms", "... Job Victory Farms", "... -
// Coinbox Limited") and without trailing filler ("Driver Job"). A title
// that is nothing but the employer's name is kept whole.
func ListingTitle(title, company string) string {
	tokens := listingTokens(DedupeTitle(title))
	tokens = dropReferences(tokens)
	if emp := listingTokens(ListingEmployer(company)); len(emp) > 0 {
		if cut, ok := trimEmployer(tokens, emp); ok && len(cut) > 0 {
			tokens = cut
			for len(tokens) > 1 && employerConnector[tokens[len(tokens)-1]] {
				tokens = tokens[:len(tokens)-1]
			}
		}
	}
	for len(tokens) > 1 && titleFiller[tokens[len(tokens)-1]] {
		tokens = tokens[:len(tokens)-1]
	}
	return strings.Join(tokens, " ")
}

// dropReferences removes "ref 4418" / "reference no 12" pairs: a board's
// own advert number, not part of the role.
func dropReferences(tokens []string) []string {
	out := tokens[:0:0]
	for i := 0; i < len(tokens); i++ {
		if tokens[i] == "ref" || tokens[i] == "reference" {
			j := i + 1
			if j < len(tokens) && (tokens[j] == "no" || tokens[j] == "number") {
				j++
			}
			if j < len(tokens) && strings.ContainsAny(tokens[j], "0123456789") {
				i = j
				continue
			}
		}
		out = append(out, tokens[i])
	}
	return out
}

// trimEmployer removes the employer's tokens (and any legal-form tokens
// after them) from the end of the title. A one-word employer is only taken
// as named when a connector ("at", "Job") precedes it or a legal form
// follows it: "Customer Care" at employer "Care" keeps its title.
func trimEmployer(title, emp []string) ([]string, bool) {
	end := len(title)
	for end > 0 && EmployerLegalSuffixes[title[end-1]] {
		end--
	}
	legalForm := end < len(title)
	if end < len(emp) {
		return nil, false
	}
	for i := range emp {
		if title[end-len(emp)+i] != emp[i] {
			return nil, false
		}
	}
	rest := title[:end-len(emp)]
	if len(emp) == 1 && !legalForm && (len(rest) == 0 || !employerConnector[rest[len(rest)-1]]) {
		return nil, false
	}
	return rest, true
}

// SameEmployer reports whether two employer names name one employer for the
// listing key: the same ListingEmployer, or one a prefix of the other when
// the shorter has at least two words ("Mikano Internation" of "Mikano
// International", "NDC Personnel" of "NDC Personnel & Contractors CC"). A
// one-word prefix is too weak: "Kenya" is not "Kenya Power".
func SameEmployer(a, b string) bool {
	ka, kb := ListingEmployer(a), ListingEmployer(b)
	if !usableEmployer(ka) || !usableEmployer(kb) {
		return false
	}
	if ka == kb {
		return true
	}
	if len(ka) > len(kb) {
		ka, kb = kb, ka
	}
	return strings.Count(ka, " ") >= 1 && strings.HasPrefix(kb, ka)
}

func usableEmployer(key string) bool {
	return utf8.RuneCountInString(key) > 1 && !PlaceholderEmployer(key)
}

// ListingKey is the loose identity of a listing (see SameListing). Empty
// when the kind, title, country or a usable employer is missing: such
// listings are never merged loosely.
func ListingKey(kind, title, company, country string) string {
	kind = strings.ToLower(strings.TrimSpace(kind))
	country = strings.ToUpper(strings.TrimSpace(country))
	emp := ListingEmployer(company)
	t := ListingTitle(title, company)
	if kind == "" || country == "" || t == "" || !usableEmployer(emp) {
		return ""
	}
	first, _, _ := strings.Cut(emp, " ")
	h := sha256.Sum256([]byte(strings.Join([]string{"listing-v1", kind, t, country, first}, "|")))
	return hex.EncodeToString(h[:])
}

// ListingFacts are what SameListing compares. Place is DedupePlace's value:
// a town, "remote", or empty when the listing names only its country.
type ListingFacts struct {
	Kind, Title, Company, Country, Place string
}

// SameListing reports whether two listings are one opening shown twice:
// one listing key, the same employer (SameEmployer), and places that do
// not name two different towns. A listing naming only its country matches
// the same opening in any of its towns.
func SameListing(a, b ListingFacts) bool {
	ka := ListingKey(a.Kind, a.Title, a.Company, a.Country)
	if ka == "" || ka != ListingKey(b.Kind, b.Title, b.Company, b.Country) {
		return false
	}
	if ListingTitle(a.Title, a.Company) != ListingTitle(b.Title, b.Company) || !SameEmployer(a.Company, b.Company) {
		return false
	}
	return a.Place == "" || b.Place == "" || a.Place == b.Place
}
