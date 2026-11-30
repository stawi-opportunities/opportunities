package recipe

import "github.com/stawi-opportunities/opportunities/pkg/domain"

// collapseReposts keeps one listing per employer and title (as the
// cross-source key compares them) on a page: the last one, which on a
// newest-first feed is the oldest copy, the one already in the catalogue
// when a repost appears beside it. Listings without an employer or a
// title are kept as they are.
func collapseReposts(items []domain.ExternalOpportunity) []domain.ExternalOpportunity {
	key := func(it domain.ExternalOpportunity) string {
		c, t := domain.DedupeCompany(it.IssuingEntity), domain.DedupeTitle(it.Title)
		if c == "" || t == "" {
			return ""
		}
		return c + "|" + t
	}
	last := map[string]int{}
	for i, it := range items {
		if k := key(it); k != "" {
			last[k] = i
		}
	}
	out := items[:0]
	for i, it := range items {
		if k := key(it); k == "" || last[k] == i {
			out = append(out, it)
		}
	}
	return out
}
