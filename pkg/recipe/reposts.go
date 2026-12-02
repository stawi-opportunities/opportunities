package recipe

import (
	"strings"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
)

// repostSimilarity is how alike two descriptions' words must be (Jaccard)
// for the copies to be one advert: a repost often differs only by a line
// of boilerplate ("View Other Job Updates Posted On Channel ...").
const repostSimilarity = 0.9

// collapseReposts keeps one listing per repost on a page: listings with the
// same employer and title (as the cross-source key compares them) whose
// descriptions share nearly all their words are one advert published more
// than once. Of such copies the last is kept, which on a newest-first feed
// is the oldest, the one already in the catalogue when the repost appears.
// A new batch under a generic title ("4 Vacancies Open At KEMRI" with other
// roles) has another description and is kept. Listings without an
// employer, a title or a description are kept as they are.
func collapseReposts(items []domain.ExternalOpportunity) []domain.ExternalOpportunity {
	entries := make([]repostEntry, len(items))
	for i, it := range items {
		c, t := domain.DedupeCompany(it.IssuingEntity), domain.DedupeTitle(it.Title)
		words := wordSet(it.Description)
		if c == "" || t == "" || len(words) == 0 {
			continue
		}
		entries[i] = repostEntry{key: c + "|" + t, words: words}
	}
	out := items[:0]
	for i, it := range items {
		if entries[i].key == "" || !repostedLater(entries[i].key, entries[i].words, entries[i+1:]) {
			out = append(out, it)
		}
	}
	return out
}

// repostEntry is a listing's repost identity: employer and title, and its
// description's words.
type repostEntry struct {
	key   string
	words map[string]bool
}

// repostedLater reports whether an older copy of the advert (same key,
// nearly the same words) follows on the page.
func repostedLater(key string, words map[string]bool, later []repostEntry) bool {
	for _, e := range later {
		if e.key == key && jaccard(words, e.words) >= repostSimilarity {
			return true
		}
	}
	return false
}

func wordSet(text string) map[string]bool {
	set := map[string]bool{}
	for _, w := range strings.Fields(strings.ToLower(text)) {
		if w = strings.Trim(w, ".,:;!?()[]\"'"); w != "" {
			set[w] = true
		}
	}
	return set
}

func jaccard(a, b map[string]bool) float64 {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	inter := 0
	for w := range a {
		if b[w] {
			inter++
		}
	}
	return float64(inter) / float64(len(a)+len(b)-inter)
}
