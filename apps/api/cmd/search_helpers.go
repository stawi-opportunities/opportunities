// apps/api/cmd/search_helpers.go
//
// Shared helpers for endpoint handlers: wire-shape types, filter builders, and
// result converters.
package main

import (
	"context"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/pkg/crawlpolicy"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/geocode"
)

// searchText is the free-text query of a listing request: the "what" (q)
// and the "where" (l) together, as the SPA's searchQueryText builds it.
// Both match the full-text index, which covers title, body, employer and
// location.
func searchText(qs url.Values) string {
	parts := make([]string, 0, 2)
	for _, key := range []string{"q", "l"} {
		if v := strings.TrimSpace(qs.Get(key)); v != "" {
			parts = append(parts, v)
		}
	}
	return strings.Join(parts, " ")
}

// listingFilters builds the filter clauses every listing endpoint (search,
// feed, feed tier) honours from the query string, except country: the feed
// uses country to pick its local tier, search uses it as a plain filter.
func listingFilters(qs url.Values) []map[string]any {
	filter := append([]map[string]any{}, activeFilter()...)
	equals := func(col, v string) {
		if v = strings.TrimSpace(v); v != "" {
			filter = append(filter, map[string]any{"equals": map[string]any{col: v}})
		}
	}
	// remote_type is the SPA's name for the geo_scope column.
	if v := strings.TrimSpace(qs.Get("geo_scope")); v != "" {
		equals("geo_scope", v)
	} else {
		equals("geo_scope", qs.Get("remote_type"))
	}
	equals("employment_type", qs.Get("employment_type"))
	// Category labels live under attributes.categories; matched
	// case-insensitively, so the lower-case slug works.
	equals("categories", qs.Get("category"))
	equals("seniority", qs.Get("seniority"))
	equals("kind", strings.ToLower(qs.Get("kind")))
	// The descriptive attributes of the non-job kinds.
	for _, key := range []string{"field_of_study", "degree_level", "procurement_domain", "focus_area"} {
		equals(key, qs.Get(key))
	}
	// salary_min / salary_max map onto the universal amount columns.
	if n, err := strconv.Atoi(strings.TrimSpace(qs.Get("salary_min"))); err == nil {
		filter = append(filter, map[string]any{"range": map[string]any{"amount_min": map[string]any{"gte": n}}})
	}
	if n, err := strconv.Atoi(strings.TrimSpace(qs.Get("salary_max"))); err == nil {
		filter = append(filter, map[string]any{"range": map[string]any{"amount_max": map[string]any{"lte": n}}})
	}
	return filter
}

// maxPageOffset caps offset paging: a deep offset makes PostgreSQL walk and
// discard every earlier row. Past it, clients page with cursors.
const maxPageOffset = 10000

// offsetTooDeep answers 400 for an offset past maxPageOffset.
func offsetTooDeep(w http.ResponseWriter, offset int) bool {
	if offset <= maxPageOffset {
		return false
	}
	writeJSON(w, http.StatusBadRequest, map[string]string{"error": "offset too deep; page with cursor_next"})
	return true
}

// pageParams reads where a page starts: cursor, the opaque keyset cursor
// a previous page returned, or offset for callers that jump to page N. A
// decimal cursor is an offset from clients of the old API.
func pageParams(qs url.Values) (after string, offset int) {
	cursor := strings.TrimSpace(qs.Get("cursor"))
	if n, err := strconv.Atoi(cursor); err == nil && n >= 0 {
		return "", n
	}
	if cursor != "" {
		return cursor, 0
	}
	if n, err := strconv.Atoi(strings.TrimSpace(qs.Get("offset"))); err == nil && n >= 0 {
		return "", n
	}
	return "", 0
}

// activeFilter returns an empty filter slice. The Postgres backend
// applies activePred() automatically in every query, so callers do not
// need to inject an explicit active clause — this exists for API
// compatibility with the handler code that composes filter slices.
func activeFilter() []map[string]any {
	return nil
}

// searchResult is the SPA-facing wire shape for a single opportunity.
// Field names match ui/app/src/types/search.ts SearchResult exactly.
//
//	id            ← Slug when set
//	category      ← first categories[] entry resolved via Registry; "" otherwise
//	quality_score ← 0 (no proxy in the polymorphic schema)
//	snippet       ← first 280 chars of description, on a word boundary
//
// List rows never carry the description itself: twenty full bodies made a
// search page ~218 KB. The job page reads it from GET /api/opportunities/{id}.
// The snippet comes from the description column: public-only for a peeled
// row, and whatever HOW_TO_APPLY_UNPEELED_MODE publishes before the peel
// (see privateAttributeKeys).
type searchResult struct {
	ID             string     `json:"id"`
	Slug           string     `json:"slug"`
	Title          string     `json:"title"`
	ApplyURL       string     `json:"apply_url"`
	Company        string     `json:"company"`
	LocationText   string     `json:"location_text"`
	Country        string     `json:"country"`
	RemoteType     string     `json:"remote_type"`
	Category       string     `json:"category"`
	EmploymentType string     `json:"employment_type,omitempty"`
	Seniority      string     `json:"seniority,omitempty"`
	SalaryMin      float64    `json:"salary_min"`
	SalaryMax      float64    `json:"salary_max"`
	Currency       string     `json:"currency"`
	PostedAt       *time.Time `json:"posted_at"`
	// FirstSeen: the source gave no date, so PostedAt is the day the listing
	// was first seen. Set by the fresh feed only.
	FirstSeen bool `json:"first_seen,omitempty"`
	// Deadline is the primary user-facing date (apply-by / closes / expires).
	Deadline     *time.Time `json:"deadline"`
	QualityScore float64    `json:"quality_score"`
	Snippet      string     `json:"snippet"`
	IsFeatured   bool       `json:"is_featured"`
	Kind         string     `json:"kind,omitempty"`
	// RedistributionForbidden: the listing's source forbids passing it on
	// through feeds or structured data (crawlpolicy.RedistributionForbidden);
	// the SSR sitemap leaves it out.
	RedistributionForbidden bool `json:"redistribution_forbidden,omitempty"`
}

// toSearchResult converts an internal job into the SPA-facing wire shape.
func toSearchResult(j job, categoryLabel func(int64) string) searchResult {
	id := j.Slug
	out := searchResult{
		ID:             id,
		Slug:           id,
		Title:          domain.CleanTitle(j.Title),
		ApplyURL:       j.ApplyURL,
		Company:        domain.DecodeEntities(j.IssuingEntity),
		LocationText:   buildLocationText(j),
		Country:        j.Country,
		RemoteType:     deriveRemoteType(j),
		EmploymentType: j.EmploymentType,
		Seniority:      j.Seniority,
		SalaryMin:      j.AmountMin,
		SalaryMax:      j.AmountMax,
		Currency:       j.Currency,
		PostedAt:       j.PostedAt,
		Deadline:       j.Deadline,
		Snippet:        publicSnippet(j),
		Kind:           j.Kind,

		RedistributionForbidden: crawlpolicy.RedistributionForbidden(j.Attributes, j.ApplyURL),
	}
	if len(j.Categories) > 0 && categoryLabel != nil {
		out.Category = categoryLabel(j.Categories[0])
	}
	if out.Category == "" {
		out.Category = j.Category
	}
	return out
}

// toSearchResults converts a slice of jobs to wire shape.
func toSearchResults(jobs []job, categoryLabel func(int64) string) []searchResult {
	out := make([]searchResult, 0, len(jobs))
	for _, j := range jobs {
		out = append(out, toSearchResult(j, categoryLabel))
	}
	return out
}

// buildLocationText is a list card's place: city, subdivision name and
// country code. The region goes through geocode.RegionName, so a stored
// labour-market bucket ("southern_africa") or bare code ("09", "GP") never
// shows, and one that only repeats the city ("Doha, Doha") is left out.
func buildLocationText(j job) string {
	parts := make([]string, 0, 3)
	if j.City != "" {
		parts = append(parts, j.City)
	}
	if r := geocode.RegionName(j.Country, j.City, j.Region); r != "" && !strings.EqualFold(r, j.City) {
		parts = append(parts, r)
	}
	if j.Country != "" {
		parts = append(parts, j.Country)
	}
	return strings.Join(parts, ", ")
}

// deriveRemoteType collapses the schema's (remote bool, geo_scope)
// columns into the single string the SPA expects.
func deriveRemoteType(j job) string {
	if j.Remote {
		return "remote"
	}
	switch j.GeoScope {
	case "hybrid":
		return "hybrid"
	case "remote":
		return "remote"
	case "local", "national", "regional", "onsite", "on_site":
		return "on_site"
	}
	return ""
}

// buildSnippet trims description to ~280 chars on a word boundary.
// Descriptions are stored as HTML; strip tags for plain-text snippets.
func buildSnippet(desc string) string {
	desc = stripTagsForSnippet(desc)
	const max = 280
	r := []rune(desc)
	if len(r) <= max {
		return desc
	}
	cut := string(r[:max])
	if i := strings.LastIndex(cut, " "); i > len(cut)/2 {
		cut = cut[:i]
	}
	return cut + "…"
}

var snippetTagRe = regexp.MustCompile(`(?s)<[^>]*>`)

func stripTagsForSnippet(s string) string {
	if s == "" {
		return ""
	}
	plain := snippetTagRe.ReplaceAllString(s, " ")
	return strings.Join(strings.Fields(plain), " ")
}

// facetEntry matches FacetEntry in ui/app/src/types/search.ts.
type facetEntry struct {
	Key   string `json:"key"`
	Count int    `json:"count"`
}

// toFacetEntries flattens a {key:count} map into a count-desc slice.
func toFacetEntries(m map[string]int) []facetEntry {
	out := make([]facetEntry, 0, len(m))
	for k, c := range m {
		out = append(out, facetEntry{Key: k, Count: c})
	}
	for i := 0; i < len(out); i++ {
		for j := i + 1; j < len(out); j++ {
			if out[j].Count > out[i].Count || (out[j].Count == out[i].Count && out[j].Key < out[i].Key) {
				out[i], out[j] = out[j], out[i]
			}
		}
	}
	return out
}

// shapeFacetsForSPA converts raw facet aggregations into the five
// families the SPA's Facets type declares.
func shapeFacetsForSPA(raw map[string]map[string]int) map[string][]facetEntry {
	return map[string][]facetEntry{
		"category":        toFacetEntries(raw["categories"]),
		"remote_type":     toFacetEntries(raw["geo_scope"]),
		"employment_type": toFacetEntries(raw["employment_type"]),
		"seniority":       toFacetEntries(raw["seniority"]),
		"country":         toFacetEntries(raw["country"]),
		// Every kind is a category of opportunity: the kind facet counts
		// them, and each kind's descriptive attributes are facets too.
		"kind":               toFacetEntries(raw["kind"]),
		"field_of_study":     toFacetEntries(raw["field_of_study"]),
		"degree_level":       toFacetEntries(raw["degree_level"]),
		"procurement_domain": toFacetEntries(raw["procurement_domain"]),
		"focus_area":         toFacetEntries(raw["focus_area"]),
	}
}

// writeUpstreamError answers a failed backend call with 502 and a generic
// JSON message. The cause is logged, never sent: it can carry SQL, hosts or
// the caller's own input echoed back.
func writeUpstreamError(ctx context.Context, w http.ResponseWriter, op string, err error) {
	util.Log(ctx).WithError(err).WithField("op", op).Error("api: backend call failed")
	writeJSON(w, http.StatusBadGateway, map[string]string{"error": op + " failed"})
}
