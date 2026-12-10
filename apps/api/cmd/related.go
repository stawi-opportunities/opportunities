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
	// relatedSameCategoryMargin lowers the floor for a listing of exactly the
	// source's category found by the category probe: the category vouches
	// for the work, the vectors need only not contradict it. Lower, and the
	// production-pool precision test (TestRelatedQuality) loses the
	// software fields to listings that merely share a category label.
	relatedSameCategoryMargin = 0.15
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
			// Over-fetch: duplicates, the same employer and the per-employer
			// cap thin it.
			CategoryFetch: min(limit*2, relatedMaxLimit*2),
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

// rankRelated turns the candidates (nearest neighbours by embedding, and the
// category probe's listings of the same kind and category) into the similar
// list. A candidate is dropped when it:
//   - is under the similarity floor: higher for a pair the category guard
//     cannot vouch for, lower (relatedSameCategoryMargin) for a
//     category-probe row of exactly the source's category, which is kept
//     even without a vector to measure,
//   - sits in an incompatible category (see categoryCompat),
//   - is the same employer: employers' boilerplate dominates the embedding of
//     their listings (a company's accountant and designer score 0.99), so
//     those belong in the same-employer list instead,
//   - repeats a closer posting of the same title at the same employer,
//   - would be a third listing from one other employer: a listing posted
//     with another organisation's template (a cook on an NGO's board) sits
//     next to all of that organisation's listings.
//
// The rest are ranked by tier (relatedTier: same category and country, same
// category elsewhere, then what the category cannot vouch for, those sharing
// a word of the occupation first), within a tier by cosine similarity plus
// small boosts for the same category, seniority and place (a row without a
// vector after the measured ones), and cut to limit. The reported
// similarity is the raw cosine similarity, not the boosted score, and is
// absent for a row without a vector.
func rankRelated(src job, neighbours []relatedNeighbour, floor float64, limit int) []relatedItem {
	type scored struct {
		job      job
		sim      float64
		measured bool
		tier     int
		score    float64
	}
	srcKey := domain.EmployerKey(src.IssuingEntity)
	sameEmployerMatters := srcKey != "" && !domain.PlaceholderEmployer(srcKey)
	srcKeys := map[string]struct{}{src.Slug: {}, src.CanonicalID: {}}

	// One candidate per canonical: a listing both probes found keeps the
	// category probe's standing and the neighbour's distance.
	merged := make([]relatedNeighbour, 0, len(neighbours))
	at := map[string]int{}
	for _, n := range neighbours {
		if i, ok := at[n.Job.CanonicalID]; ok && n.Job.CanonicalID != "" {
			m := &merged[i]
			m.ByCategory = m.ByCategory || n.ByCategory
			if m.NoDistance && !n.NoDistance {
				m.Distance, m.NoDistance = n.Distance, false
			}
			continue
		}
		at[n.Job.CanonicalID] = len(merged)
		merged = append(merged, n)
	}
	// Closest first (unmeasured last), so a duplicate collapses onto the
	// closest posting.
	sort.SliceStable(merged, func(i, j int) bool {
		if merged[i].NoDistance != merged[j].NoDistance {
			return !merged[i].NoDistance
		}
		return merged[i].Distance < merged[j].Distance
	})

	dup := map[string]struct{}{}
	cands := make([]scored, 0, len(merged))
	for _, n := range merged {
		j := n.Job
		compatible, vouched := categoryCompat(src.Category, j.Category)
		if !compatible {
			continue
		}
		sim := 0.0
		if !n.NoDistance {
			sim = similarityOf(n.Distance)
		}
		switch {
		case n.ByCategory && sameCategory(src.Category, j.Category):
			// The category vouches: a lower floor, and none without a vector.
			if !n.NoDistance && sim < floor-relatedSameCategoryMargin {
				continue
			}
		default:
			need := floor
			if !vouched {
				need += relatedUncategorisedMargin
			}
			if n.NoDistance || sim < need {
				continue
			}
		}
		if _, ok := srcKeys[j.Slug]; ok {
			continue
		}
		if _, ok := srcKeys[j.CanonicalID]; ok {
			continue
		}
		key := domain.EmployerKey(j.IssuingEntity)
		if sameEmployerMatters && key == srcKey {
			continue
		}
		dk := titleKey(j) + "|" + key
		if _, ok := dup[dk]; ok {
			continue
		}
		dup[dk] = struct{}{}
		cands = append(cands, scored{
			job: j, sim: sim, measured: !n.NoDistance,
			tier:  relatedTier(src, j, vouched),
			score: sim + relatedBoost(src, j),
		})
	}
	sort.SliceStable(cands, func(i, j int) bool {
		a, b := cands[i], cands[j]
		if a.tier != b.tier {
			return a.tier < b.tier
		}
		if a.measured != b.measured {
			return a.measured
		}
		return a.score > b.score
	})
	perEmployer := map[string]int{}
	out := make([]relatedItem, 0, min(limit, len(cands)))
	for _, c := range cands {
		if len(out) >= limit {
			break
		}
		if key := domain.EmployerKey(c.job.IssuingEntity); key != "" && !domain.PlaceholderEmployer(key) {
			if perEmployer[key] >= relatedPerEmployer {
				continue
			}
			perEmployer[key]++
		}
		item := relatedItem{searchResult: toSearchResult(c.job, nil)}
		if c.measured {
			s := math.Round(c.sim*1000) / 1000
			item.Similarity = &s
		}
		out = append(out, item)
	}
	return out
}

// sameCategory: both have the same specific category (not merely the same
// cluster): what the category probe vouches for without a similarity floor.
func sameCategory(a, b string) bool {
	a, b = strings.ToLower(strings.TrimSpace(a)), strings.ToLower(strings.TrimSpace(b))
	if _, generic := genericCategories[a]; generic {
		return false
	}
	return a == b
}

// relatedPerEmployer is the most listings of any one other employer the
// similar list shows.
const relatedPerEmployer = 2

// Similar-list tiers, best first.
const (
	tierCategoryHere = iota // same category (cluster), same country (or both remote)
	tierCategory            // same category, elsewhere
	tierOccupation          // category cannot vouch, a word of the occupation shared
	tierOther               // category cannot vouch
)

// relatedTier places a compatible candidate: what the work is and where it
// is come before how close the vectors are.
func relatedTier(src, c job, vouched bool) int {
	switch {
	case vouched && samePlace(src, c):
		return tierCategoryHere
	case vouched:
		return tierCategory
	case occupationOverlap(src.Title, c.Title):
		return tierOccupation
	default:
		return tierOther
	}
}

// samePlace: both in the same (known) country, or both remote.
func samePlace(a, b job) bool {
	if ca := strings.TrimSpace(a.Country); ca != "" && strings.EqualFold(ca, strings.TrimSpace(b.Country)) {
		return true
	}
	return a.Remote && b.Remote
}

// occupationStop are title words that say how senior or what kind of
// contract, not what the work is.
var occupationStop = map[string]struct{}{
	"the": {}, "and": {}, "for": {}, "with": {}, "remote": {}, "full": {}, "time": {}, "part": {},
	"contract": {}, "junior": {}, "senior": {}, "mid": {}, "level": {}, "head": {}, "lead": {},
	"chief": {}, "principal": {}, "assistant": {}, "deputy": {}, "trainee": {}, "intern": {},
	"graduate": {}, "experienced": {}, "staff": {}, "general": {}, "urgent": {}, "needed": {},
	"wanted": {}, "vacancy": {}, "job": {}, "jobs": {}, "temporary": {}, "permanent": {},
}

// occupationWords are a title's words that name the work: letters only,
// three or more, without seniority and contract words, a plural folded.
func occupationWords(title string) map[string]struct{} {
	out := map[string]struct{}{}
	for _, w := range strings.FieldsFunc(strings.ToLower(title), func(r rune) bool { return !unicode.IsLetter(r) }) {
		if len([]rune(w)) < 3 {
			continue
		}
		if _, stop := occupationStop[w]; stop {
			continue
		}
		if len(w) > 4 && strings.HasSuffix(w, "s") && !strings.HasSuffix(w, "ss") {
			w = strings.TrimSuffix(w, "s")
		}
		out[w] = struct{}{}
	}
	return out
}

// occupationOverlap: the two titles share a word of the occupation.
func occupationOverlap(a, b string) bool {
	wa := occupationWords(a)
	for w := range occupationWords(b) {
		if _, ok := wa[w]; ok {
			return true
		}
	}
	return false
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
