package main

import (
	"encoding/json"
	"math"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"unicode"

	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
)

// Related-listings defaults.
const (
	relatedDefaultLimit        = 8
	relatedMaxLimit            = 24
	relatedDefaultCompanyLimit = 6
	relatedMaxCompanyLimit     = 12
	// relatedMinFetch is the fewest nearest neighbours read: the floor, the
	// duplicate collapse and the liveness filters all thin the list.
	relatedMinFetch = 40
	relatedMaxFetch = 100

	// defaultRelatedMinSimilarity is the cosine similarity a neighbour needs
	// to be listed (RELATED_MIN_SIMILARITY). Qwen3-Embedding scores genuinely
	// close roles 0.6-0.7 and unrelated ones below 0.5; the floor was set on
	// the production catalogue (see TestRelatedQuality for the method).
	defaultRelatedMinSimilarity = 0.55
	// relatedUncategorisedMargin raises the floor for a pair where either
	// listing has no (or only a generic) category: the category guard cannot
	// vouch for it, so the vectors alone must be closer.
	relatedUncategorisedMargin = 0.05
)

type relatedOptions struct {
	minSimilarity float64
}

// relatedOption tunes relatedHandler.
type relatedOption func(*relatedOptions)

// withRelatedMinSimilarity sets the cosine similarity floor (0..1).
func withRelatedMinSimilarity(v float64) relatedOption {
	return func(o *relatedOptions) { o.minSimilarity = v }
}

// relatedItem is one similar listing: the search-result shape plus how close
// it is to the source (cosine similarity, 0..1; absent on the text fallback).
type relatedItem struct {
	searchResult
	Similarity *float64 `json:"similarity,omitempty"`
}

// relatedCompany is the "more from this employer" block.
type relatedCompany struct {
	// Name is the employer's display name; null for a placeholder employer
	// ("Confidential", "Our client") or a listing without one.
	Name    *string        `json:"name"`
	Results []searchResult `json:"results"`
}

// relatedResponse is the wire shape. Results repeats Similar for clients that
// predate the split.
type relatedResponse struct {
	SourceSlug  string         `json:"source_slug"`
	Similar     []relatedItem  `json:"similar"`
	SameCompany relatedCompany `json:"same_company"`
	Count       int            `json:"count"`
	Results     []relatedItem  `json:"results"`
}

// relatedHandler serves GET /api/opportunities/{id}/related: listings that
// are really similar (nearest neighbours by embedding, same kind, live,
// de-duplicated, above a similarity floor) and the same employer's other
// listings.
//
// Query:
//
//	limit         — similar listings, default 8, max 24
//	company_limit — same-employer listings, default 6, max 12
//
// The listing and both lists come from one database query. A listing with no
// embedding falls back to a title text search for its similar list.
func relatedHandler(jm JobsBackend, opts ...relatedOption) http.HandlerFunc {
	cfg := relatedOptions{minSimilarity: defaultRelatedMinSimilarity}
	for _, o := range opts {
		o(&cfg)
	}
	return func(w http.ResponseWriter, req *http.Request) {
		id := req.PathValue("id")
		if id == "" {
			http.Error(w, `{"error":"id required"}`, http.StatusBadRequest)
			return
		}
		q := req.URL.Query()
		limit := parseLimit(q.Get("limit"), relatedDefaultLimit, relatedMaxLimit)
		companyLimit := parseLimit(q.Get("company_limit"), relatedDefaultCompanyLimit, relatedMaxCompanyLimit)

		fetch := min(max(limit*4, relatedMinFetch), relatedMaxFetch)
		rows, err := jm.Related(req.Context(), id, relatedQuery{
			NeighbourFetch: fetch,
			// Over-fetch: near-identical postings collapse.
			CompanyLimit: min(companyLimit*3, relatedMaxCompanyLimit*3),
		})
		if err != nil {
			writeUpstreamError(req.Context(), w, "query", err)
			return
		}
		src := rows.Source
		if !servePublicly(w, src) {
			return
		}

		var similar []relatedItem
		if rows.HasEmbedding {
			similar = rankRelated(*src, rows.Neighbours, cfg.minSimilarity, limit)
		} else {
			var degraded bool
			similar, degraded = textRelated(req, jm, *src, limit)
			if degraded {
				// The recent-listings stand-in for a failed text search must
				// not stay in a shared cache.
				markUncacheable(w)
			}
		}

		resp := relatedResponse{
			SourceSlug:  src.Slug,
			Similar:     similar,
			SameCompany: sameCompanyBlock(*src, rows.CompanyKey, rows.SameCompany, companyLimit),
			Count:       len(similar),
			Results:     similar,
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	}
}

// sameCompanyBlock builds the employer block: nothing for a placeholder
// employer, otherwise the employer's other listings with duplicates folded.
func sameCompanyBlock(src job, key string, rows []job, limit int) relatedCompany {
	out := relatedCompany{Results: []searchResult{}}
	if domain.PlaceholderEmployer(key) || domain.PlaceholderEmployer(domain.EmployerKey(src.IssuingEntity)) {
		return out
	}
	name := domain.DecodeEntities(src.IssuingEntity)
	if name == "" {
		return out
	}
	out.Name = &name
	seen := map[string]struct{}{src.Slug: {}, src.CanonicalID: {}}
	// The same role posted for several offices is one entry per office.
	dup := map[string]struct{}{}
	list := make([]job, 0, limit)
	for _, j := range rows {
		if len(list) >= limit {
			break
		}
		if _, ok := seen[j.Slug]; ok {
			continue
		}
		if _, ok := seen[j.CanonicalID]; ok {
			continue
		}
		k := titleKey(j) + "|" + strings.ToLower(strings.TrimSpace(j.City)) + "|" + strings.ToLower(strings.TrimSpace(j.Country))
		if _, ok := dup[k]; ok {
			continue
		}
		seen[j.Slug], seen[j.CanonicalID], dup[k] = struct{}{}, struct{}{}, struct{}{}
		list = append(list, j)
	}
	out.Results = toSearchResults(list, nil)
	return out
}

// titleKey is a listing's title as duplicates are compared: cleaned,
// punctuation-folded, lower-cased.
func titleKey(j job) string {
	return domain.NormalizeToken(genderMarker.ReplaceAllString(domain.CleanTitle(j.Title), " "))
}

// genderMarker matches the gender notes German-language boards append to
// titles: "(m/w/d)", "(f/m/x)", "m/w/d" (same rule as the cross-source dedupe
// key's title).
var genderMarker = regexp.MustCompile(`(?i)\(?\b(?:[mwfdxh]\s*/\s*){1,3}[mwfdxh]\b\)?|\((?:all genders|alle geschlechter|gn\*?)\)`)

// similarityOf converts a cosine distance to a similarity clamped to 0..1.
func similarityOf(dist float64) float64 {
	return math.Max(0, math.Min(1, 1-dist))
}

// rankRelated turns nearest neighbours into the similar list. A neighbour is
// dropped when it:
//   - is under the similarity floor (higher for a pair the category guard
//     cannot vouch for),
//   - sits in an incompatible category (see categoryCompat),
//   - is the same employer: employers' boilerplate dominates the embedding of
//     their listings (a company's accountant and designer score 0.99), so
//     those belong in the same-employer list instead,
//   - repeats a closer posting of the same title at the same employer.
//
// The rest are re-ranked by cosine similarity plus small boosts for the same
// category, seniority and place, and cut to limit. The reported similarity is
// the raw cosine similarity, not the boosted score.
func rankRelated(src job, neighbours []relatedNeighbour, floor float64, limit int) []relatedItem {
	type scored struct {
		job   job
		sim   float64
		score float64
	}
	srcKey := domain.EmployerKey(src.IssuingEntity)
	sameEmployerMatters := srcKey != "" && !domain.PlaceholderEmployer(srcKey)
	srcKeys := map[string]struct{}{src.Slug: {}, src.CanonicalID: {}}
	seen := map[string]struct{}{}
	dup := map[string]struct{}{}
	// Closest first, so a duplicate collapses onto the closest posting.
	ordered := append([]relatedNeighbour(nil), neighbours...)
	sort.SliceStable(ordered, func(i, j int) bool { return ordered[i].Distance < ordered[j].Distance })

	cands := make([]scored, 0, len(ordered))
	for _, n := range ordered {
		sim := similarityOf(n.Distance)
		j := n.Job
		compatible, vouched := categoryCompat(src.Category, j.Category)
		need := floor
		if !vouched {
			need += relatedUncategorisedMargin
		}
		if sim < need || !compatible {
			continue
		}
		if _, ok := srcKeys[j.Slug]; ok {
			continue
		}
		if _, ok := srcKeys[j.CanonicalID]; ok {
			continue
		}
		if _, ok := seen[j.CanonicalID]; ok {
			continue
		}
		seen[j.CanonicalID] = struct{}{}
		key := domain.EmployerKey(j.IssuingEntity)
		if sameEmployerMatters && key == srcKey {
			continue
		}
		dk := titleKey(j) + "|" + key
		if _, ok := dup[dk]; ok {
			continue
		}
		dup[dk] = struct{}{}
		cands = append(cands, scored{job: j, sim: sim, score: sim + relatedBoost(src, j)})
	}
	sort.SliceStable(cands, func(i, j int) bool { return cands[i].score > cands[j].score })
	if len(cands) > limit {
		cands = cands[:limit]
	}
	out := make([]relatedItem, 0, len(cands))
	for _, c := range cands {
		s := math.Round(c.sim*1000) / 1000
		out = append(out, relatedItem{searchResult: toSearchResult(c.job, nil), Similarity: &s})
	}
	return out
}

// categoryCluster groups functional categories that are close enough to
// neighbour each other (a data engineer and a backend developer). Categories
// not listed form a cluster of their own.
var categoryCluster = map[string]string{
	"programming": "tech", "devops": "tech", "data": "tech", "product": "tech", "design": "tech",
	"sales": "market", "marketing": "market",
	// A house help, a cleaner and a cook do overlapping household work; a
	// mason, an electrician, an engineer and a casual on a site share the
	// site.
	"domestic-work": "household", "cleaning": "household",
	"construction": "site", "trades": "site", "casual-labour": "site", "engineering": "site",
	// A truck driver and a warehouse hand move the same freight.
	"driving": "transport", "logistics": "transport",
}

// genericCategories say little about the work itself ("management" covers
// every sort of manager); they are compatible with anything but cannot vouch
// for a match.
var genericCategories = map[string]struct{}{"": {}, "management": {}, "operations": {}}

// categoryCompat compares two listings' functional categories: compatible
// unless both are specific and from different clusters; vouched when both are
// specific and compatible.
func categoryCompat(a, b string) (compatible, vouched bool) {
	a, b = strings.ToLower(strings.TrimSpace(a)), strings.ToLower(strings.TrimSpace(b))
	_, ga := genericCategories[a]
	_, gb := genericCategories[b]
	if ga || gb {
		return true, false
	}
	cluster := func(c string) string {
		if g, ok := categoryCluster[c]; ok {
			return g
		}
		return c
	}
	ok := cluster(a) == cluster(b)
	return ok, ok
}

// seniorityLadder orders seniority labels; neighbouring rungs are compatible.
var seniorityLadder = map[string]int{
	"intern": 0, "internship": 0, "entry": 1, "entry-level": 1, "junior": 1, "graduate": 1,
	"mid": 2, "mid-level": 2, "intermediate": 2, "senior": 3, "lead": 4, "staff": 4,
	"principal": 4, "manager": 4, "head": 5, "director": 5, "executive": 6, "vp": 6, "c-level": 6,
}

// relatedBoost is the small re-ranking bonus a neighbour earns for fitting the
// source in category, seniority and place. Bounded well under the gap between
// a good and a poor match, so it orders near-ties and never rescues a weak
// match (the similarity floor ignores it).
func relatedBoost(src, c job) float64 {
	var b float64
	if sc, cc := strings.ToLower(src.Category), strings.ToLower(c.Category); sc != "" && sc == cc {
		b += 0.03
	}
	ss, ok1 := seniorityLadder[strings.ToLower(strings.TrimSpace(src.Seniority))]
	cs, ok2 := seniorityLadder[strings.ToLower(strings.TrimSpace(c.Seniority))]
	if ok1 && ok2 {
		switch ss - cs {
		case 0:
			b += 0.02
		case 1, -1:
			b += 0.01
		}
	}
	switch {
	case src.City != "" && strings.EqualFold(src.City, c.City) && strings.EqualFold(src.Country, c.Country):
		b += 0.03
	case src.Country != "" && strings.EqualFold(src.Country, c.Country):
		b += 0.02
	case src.Remote && c.Remote:
		b += 0.02
	}
	return b
}

// textRelated is the similar list for a listing without an embedding: a title
// token text search (any token) over the same kind and country, with recent
// listings of that kind and country filling a short answer. degraded reports
// a failed search, answered from recent listings only (or from nothing when
// that read fails too: the employer block does not depend on this list).
func textRelated(req *http.Request, jm JobsBackend, src job, limit int) (out []relatedItem, degraded bool) {
	terms := relatedTerms(src.Title, src.IssuingEntity)
	filter := []map[string]any{}
	if k := strings.TrimSpace(src.Kind); k != "" {
		filter = append(filter, map[string]any{"equals": map[string]any{"kind": k}})
	}
	if c := strings.TrimSpace(src.Country); c != "" {
		filter = append(filter, map[string]any{"equals": map[string]any{"country": c}})
	}
	fetchLimit := max(limit*3, 24)
	var hits, fill []job
	if len(terms) > 0 {
		// One page, no total and no facets: related listings show neither.
		page, err := jm.SearchPage(req.Context(), searchRequest{
			AnyTerms: terms, Filter: filter, Sort: "relevance", Limit: fetchLimit,
		})
		if err != nil {
			util.Log(req.Context()).WithError(err).Warn("related: text search failed; using recent listings")
			degraded = true
		}
		hits = page.Hits
	}
	if len(hits) <= limit {
		rows, err := jm.SearchFiltered(req.Context(), filter, fetchLimit, "posted_at")
		if err != nil {
			// Best effort: a similar list is optional, the employer block is not lost.
			util.Log(req.Context()).WithError(err).Warn("related: recent listings failed")
			degraded = true
		}
		fill = rows
	}

	picked := make([]job, 0, limit)
	seen := map[string]struct{}{src.Slug: {}, src.CanonicalID: {}}
	dup := map[string]struct{}{}
	pick := func(from []job) {
		for _, h := range from {
			if len(picked) >= limit {
				return
			}
			key := h.Slug
			if key == "" {
				key = h.CanonicalID
			}
			if _, ok := seen[key]; ok {
				continue
			}
			dk := titleKey(h) + "|" + domain.EmployerKey(h.IssuingEntity)
			if _, ok := dup[dk]; ok {
				continue
			}
			seen[key], seen[h.CanonicalID], dup[dk] = struct{}{}, struct{}{}, struct{}{}
			picked = append(picked, h)
		}
	}
	// Text matches first; recent listings only fill the remaining slots.
	pick(hits)
	pick(fill)

	out = make([]relatedItem, 0, len(picked))
	for _, j := range picked {
		out = append(out, relatedItem{searchResult: toSearchResult(j, nil)})
	}
	return out, degraded
}

// relatedTerms picks up to five distinctive title tokens to match related
// listings on, or the issuing entity when the title has none.
func relatedTerms(title, entity string) []string {
	stop := map[string]struct{}{
		"a": {}, "an": {}, "the": {}, "and": {}, "or": {}, "of": {}, "to": {},
		"for": {}, "in": {}, "on": {}, "at": {}, "with": {}, "remote": {},
		"full": {}, "time": {}, "part": {}, "contract": {}, "junior": {},
		"senior": {}, "mid": {}, "level": {}, "ii": {}, "iii": {}, "iv": {},
	}
	var tokens []string
	for _, raw := range strings.FieldsFunc(title, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsNumber(r)
	}) {
		t := strings.ToLower(strings.TrimSpace(raw))
		if len(t) < 3 {
			continue
		}
		if _, bad := stop[t]; bad {
			continue
		}
		tokens = append(tokens, t)
		if len(tokens) >= 5 {
			break
		}
	}
	if len(tokens) == 0 {
		if entity = strings.TrimSpace(entity); entity != "" {
			// The entity is one phrase: all of its words must match. Only
			// letters and digits survive, so entity text cannot inject
			// websearch_to_tsquery syntax (or, -negation, "phrases").
			words := strings.FieldsFunc(entity, func(r rune) bool {
				return !unicode.IsLetter(r) && !unicode.IsNumber(r)
			})
			if len(words) > 0 {
				return []string{strings.Join(words, " ")}
			}
		}
	}
	return tokens
}
