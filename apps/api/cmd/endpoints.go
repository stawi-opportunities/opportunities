// apps/api/cmd/endpoints_v2.go
package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/pitabwire/util"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/counters"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/opportunity"
)

// (universalFacets was removed when the search response moved to the
// fixed SPA-shaped facet families in shapeFacetsForSPA — the SPA's
// Facets type already enumerates the wanted families.)

func searchHandler(jm JobsBackend, reg *opportunity.Registry, ct *counters.Counters) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		ctx := req.Context()
		qs := req.URL.Query()

		q := searchText(qs)
		filter := listingFilters(qs)
		if v := strings.ToUpper(strings.TrimSpace(qs.Get("country"))); v != "" {
			filter = append(filter, map[string]any{"equals": map[string]any{"country": v}})
		}

		limit := parseLimit(qs.Get("limit"), 20, 50)
		after, offset := pageParams(qs)
		if offsetTooDeep(w, offset) {
			return
		}

		// Default sort is newest-first so browse and filtered lists surface
		// fresh roles. Explicit "relevance" is only meaningful with a query.
		sort := strings.TrimSpace(qs.Get("sort"))
		if sort == "" {
			if q != "" {
				sort = "relevance"
			} else {
				sort = "recent"
			}
		}

		r := searchRequest{
			Q: q, TitleQ: qs.Get("q"), Filter: filter, Sort: sort, Limit: limit, After: after, Offset: offset,
			Count: true, Facets: true,
		}
		// The unfiltered listing puts the visitor's country first
		// (local_first.go). near is a URL parameter, not CF-IPCountry,
		// so the shared cache stays keyed by the URL. Offset paging keeps
		// plain recency: an offset cannot carry the order it was cut from.
		if isDefaultBrowse(q, filter, sort) && !offsetPaged(qs) {
			lf := newLocalFirst(qs.Get("near"), time.Now())
			r.LocalFirst = &lf
		}
		page, err := jm.SearchPage(ctx, r)
		if errors.Is(err, errBadCursor) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid cursor"})
			return
		}
		if err != nil {
			writeUpstreamError(req.Context(), w, "search", err)
			return
		}

		decorated := embedCounters(ctx, ct, page.Hits, registryCategoryLabel(reg))
		facets := shapeFacetsForSPA(page.Facets)
		total, hasMore, cursorNext := page.Total, page.Next != "", page.Next

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"query":       q,
			"results":     decorated,
			"facets":      facets,
			"total":       total,
			"limit":       limit,
			"offset":      offset,
			"sort":        sort,
			"has_more":    hasMore,
			"cursor_next": cursorNext,
		})
	}
}

// searchResultWithStats is the v2-search result row in the wire shape
// the SPA expects, plus the 24h view + apply counters. Embedded
// in-line so the SPA component reads the counters as top-level fields.
type searchResultWithStats struct {
	searchResult
	Views24h   int64 `json:"views_24h"`
	Applies24h int64 `json:"applies_24h"`
}

// embedCounters fetches view+apply counts in one Valkey MGET and
// attaches them to every hit. Returns the converted-to-wire-shape
// hits unchanged when the counters client is nil. `categoryLabel`
// resolves the first categories[] id to a display string; pass a nil
// resolver to leave Category empty.
func embedCounters(ctx context.Context, ct *counters.Counters, hits []job, categoryLabel func(int64) string) []searchResultWithStats {
	out := make([]searchResultWithStats, len(hits))
	for i, h := range hits {
		out[i] = searchResultWithStats{searchResult: toSearchResult(h, categoryLabel)}
	}
	if ct == nil || len(hits) == 0 {
		return out
	}
	slugs := make([]string, 0, len(hits))
	for _, h := range hits {
		slugs = append(slugs, h.Slug)
	}
	stats, err := ct.GetStatsBatch(ctx, slugs)
	if err != nil {
		util.Log(ctx).WithError(err).Debug("search: counters batch failed")
		return out
	}
	for i, h := range hits {
		s := stats[h.Slug]
		out[i].Views24h = s.Views24h
		out[i].Applies24h = s.Applies24h
	}
	return out
}

// registryCategoryLabel returns a label-resolver function suitable for
// passing to toSearchResult / toSearchResults. nil registry yields a
// nil resolver so callers' wire output has Category=="" for every row,
// which is the right fallback when the registry can't be loaded.
func registryCategoryLabel(reg *opportunity.Registry) func(int64) string {
	if reg == nil {
		return nil
	}
	labels := reg.CategoryLabels()
	return func(id int64) string {
		return labels[id]
	}
}

func jobByIDHandler(jm JobsBackend) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		id := req.PathValue("id")
		if id == "" {
			http.Error(w, `{"error":"id required"}`, http.StatusBadRequest)
			return
		}
		j, err := jm.GetBySlug(req.Context(), id)
		if err != nil {
			writeUpstreamError(req.Context(), w, "query", err)
			return
		}
		if j != nil && j.Visibility == visibilityHidden && j.DuplicateOf != "" {
			redirectToSurvivor(w, req, jm, j.DuplicateOf)
			return
		}
		if !servePublicly(w, j) {
			return
		}
		// A source whose terms require credit gets it on every page of its
		// listings; without the lineage read the page cannot be served.
		credit, err := jm.SourceCredit(req.Context(), j.CanonicalID)
		if err != nil {
			writeUpstreamError(req.Context(), w, "source credit", err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		attrs := publicAttributes(j.Attributes)
		// attributes.region shows what the column does (j.Region is the
		// display form): never a bucket or a bare code.
		if _, ok := attrs["region"]; ok {
			if j.Region == "" {
				delete(attrs, "region")
			} else {
				attrs["region"] = j.Region
			}
		}
		// Ensure description is sanitized HTML for consistent client rendering
		// (new rows stored as HTML; legacy markdown/plain converted at read).
		// The public part only: never contacts or application instructions,
		// whatever the peel state (publicDescription).
		descHTML, hasHowToApply := publicDescriptionHTML(*j)
		body := map[string]any{
			"schema_version": 1,
			"id":             j.CanonicalID, "slug": j.Slug, "kind": j.Kind,
			"title": domain.CleanTitle(j.Title), "description": descHTML, "category": j.Category,
			// Public flag only — how_to_apply body is on GET /me/opportunities/{id}/apply.
			"has_how_to_apply": hasHowToApply,
			"issuing_entity":   domain.DecodeEntities(j.IssuingEntity), "apply_url": j.ApplyURL,
			"posted_at": j.PostedAt, "deadline": j.Deadline,
			"anchor_location": map[string]any{"country": j.Country, "region": j.Region, "city": j.City},
			"remote":          j.Remote, "geo_scope": j.GeoScope,
			"amount_min": j.AmountMin, "amount_max": j.AmountMax, "currency": j.Currency,
			"attributes": attrs,
		}
		if credit != nil {
			body["source_credit"] = credit
		}
		_ = json.NewEncoder(w).Encode(body)
	}
}

// privateAttributeKeys are attributes the public detail response never
// carries. description and title are stored copies that duplicate the
// top-level fields (the description copy is the value written beside the
// column, so it is as public as the column, no more); content_hash is
// internal dedupe state.
//
// The top-level description is the opportunities.description column after
// publicDescription: for a peeled row (ok, none) the public part the model
// peel left, with any contact masked; for any other row (pending, stale,
// failed, never peeled), whatever HOW_TO_APPLY_UNPEELED_MODE published
// (placeholder, excerpt or raw text), peeled deterministically, so contacts
// and application instructions never reach the public. description_raw is
// never selected.
var privateAttributeKeys = map[string]struct{}{
	"description":  {},
	"title":        {},
	"content_hash": {},
	// Scam classifier assessments and removal/handling records are for
	// moderators (admin opportunity detail), never the public response.
	"moderation": {},
}

// privateAttributePrefix covers how_to_apply (the paywalled application
// body) and the how_to_apply_peel* bookkeeping (marker, lease, failure
// counters) the worker keeps beside it.
const privateAttributePrefix = "how_to_apply"

// publicAttributes returns a copy of attrs without the private keys. It
// copies so the caller's map is never mutated.
func publicAttributes(attrs map[string]any) map[string]any {
	if attrs == nil {
		return nil
	}
	out := make(map[string]any, len(attrs))
	for k, v := range attrs {
		if _, private := privateAttributeKeys[k]; private || strings.HasPrefix(k, privateAttributePrefix) {
			continue
		}
		out[k] = v
	}
	return out
}

// servePublicly answers for a listing the public may not see and reports
// whether the caller may go on serving it. Only a live listing is served. A
// hidden one (moderation, flags, reconcile) answers exactly like an unknown
// slug, so its existence is never revealed; an expired or closed one is 410
// Gone, so the job page can tell search engines it is permanently gone.
// Neither body carries the listing, and no parameter widens this: a
// member's own saved or applied listings come from the authenticated /me
// feed.
func servePublicly(w http.ResponseWriter, j *job) bool {
	switch {
	case j == nil || j.Visibility == visibilityHidden:
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
		return false
	case j.Visibility != visibilityLive:
		writeJSON(w, http.StatusGone, map[string]string{"error": "gone"})
		return false
	}
	return true
}

// maxSurvivorHops bounds the chain of merges a duplicate's redirect
// follows (a survivor merged later into another listing), so a cycle in
// bad data cannot loop.
const maxSurvivorHops = 3

// redirectToSurvivor answers for a listing merged into another copy of
// the same opening (jobqueue.DuplicateOf): 301 to the listing that
// survived, so shared links and indexed URLs keep their visitors and the
// search engine moves its ranking to the one URL. The Location is relative
// to this request's path, so it holds behind any gateway prefix, and the
// body names the survivor's slug and kind for clients that do not follow.
// A survivor that is closed answers 410 and a hidden or missing one 404,
// exactly as it would itself (servePublicly). Only a duplicate pays for
// the survivor read; a live listing never does.
func redirectToSurvivor(w http.ResponseWriter, req *http.Request, jm JobsBackend, survivorID string) {
	ctx := req.Context()
	for hop := 1; ; hop++ {
		s, err := jm.GetBySlug(ctx, survivorID)
		if err != nil {
			writeUpstreamError(ctx, w, "survivor", err)
			return
		}
		if s != nil && s.Visibility == visibilityHidden && s.DuplicateOf != "" && hop < maxSurvivorHops {
			survivorID = s.DuplicateOf
			continue
		}
		if !servePublicly(w, s) {
			return
		}
		w.Header().Set("Location", "./"+url.PathEscape(s.Slug))
		writeJSON(w, http.StatusMovedPermanently, map[string]string{"slug": s.Slug, "kind": s.Kind})
		return
	}
}

func topHandler(jm JobsBackend) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		limit := parseLimit(req.URL.Query().Get("limit"), 20, 200)
		minScore := 60.0
		if v := req.URL.Query().Get("min_score"); v != "" {
			if f, err := strconv.ParseFloat(v, 64); err == nil && f >= 0 {
				minScore = f
			}
		}
		rows, err := jm.Top(req.Context(), minScore, limit)
		if err != nil {
			writeUpstreamError(req.Context(), w, "query", err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"min_score": minScore,
			"count":     len(rows),
			"results":   toSearchResults(rows, nil),
		})
	}
}

func latestHandler(jm JobsBackend) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		limit := parseLimit(req.URL.Query().Get("limit"), 20, 100)
		rows, err := jm.Latest(req.Context(), limit)
		if err != nil {
			writeUpstreamError(req.Context(), w, "query", err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"results": toSearchResults(rows, nil)})
	}
}

// categoryEntry is one category of /api/categories: the FacetEntry shape
// the SPA reads (key, count) plus its display label and its count per kind.
type categoryEntry struct {
	Key   string         `json:"key"`
	Label string         `json:"label"`
	Count int            `json:"count"`
	Kinds map[string]int `json:"kinds"`
}

// categoriesHandler serves GET /api/categories: every category with live
// listings, across all kinds of opportunity (job, scholarship, tender, deal,
// funding) or one (?kind=), most listings first. A category shared by
// kinds (education) is one entry whose kinds map splits its count. Labels
// come from the kind definitions.
func categoriesHandler(jm JobsBackend, reg *opportunity.Registry) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		kind := strings.ToLower(strings.TrimSpace(req.URL.Query().Get("kind")))
		counts, err := jm.CategoryCounts(req.Context(), kind)
		if err != nil {
			writeUpstreamError(req.Context(), w, "query", err)
			return
		}
		labels := categoryLabels(reg)
		out := make([]categoryEntry, 0, len(counts))
		for key, byKind := range counts {
			e := categoryEntry{Key: key, Label: labels[key], Kinds: byKind}
			if e.Label == "" {
				e.Label = key
			}
			for _, n := range byKind {
				e.Count += n
			}
			out = append(out, e)
		}
		sort.Slice(out, func(i, j int) bool {
			if out[i].Count != out[j].Count {
				return out[i].Count > out[j].Count
			}
			return out[i].Key < out[j].Key
		})
		body := map[string]any{"categories": out}
		if kind != "" {
			body["kind"] = kind
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(body)
	}
}

// categoryLabels maps category slugs to the labels the kind definitions
// declare ("stem" → "STEM").
func categoryLabels(reg *opportunity.Registry) map[string]string {
	out := map[string]string{}
	if reg == nil {
		return out
	}
	for _, kind := range reg.Known() {
		spec, _ := reg.Lookup(kind)
		for _, label := range spec.Categories {
			if slug := opportunity.CategorySlug(label); out[slug] == "" {
				// The definitions join words with hyphens ("Domestic-Work");
				// people read "Domestic Work".
				out[slug] = strings.ReplaceAll(label, "-", " ")
			}
		}
	}
	return out
}

// categoryJobsHandler serves GET /api/categories/{slug}/jobs — jobs filtered
// by attributes.categories containing the slug (case-insensitive).
func categoryJobsHandler(jm JobsBackend) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		slug := strings.TrimSpace(req.PathValue("slug"))
		if slug == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "missing category"})
			return
		}
		qs := req.URL.Query()
		limit := parseLimit(qs.Get("limit"), 20, 100)
		filter := []map[string]any{
			{"equals": map[string]any{"categories": slug}},
			allTimeFilter(),
		}
		// A category can span kinds (education): ?kind= narrows it.
		if kind := strings.ToLower(strings.TrimSpace(qs.Get("kind"))); kind != "" {
			filter = append(filter, map[string]any{"equals": map[string]any{"kind": kind}})
		}
		// Newest postings first, paged with the same keyset cursors as
		// search (canonical_id breaks posted_at ties), so pages never
		// repeat or skip rows.
		after, offset := pageParams(qs)
		if offsetTooDeep(w, offset) {
			return
		}
		page, err := jm.SearchPage(req.Context(), searchRequest{
			Filter: filter, Sort: "recent", Limit: limit, After: after, Offset: offset,
		})
		if errors.Is(err, errBadCursor) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid cursor"})
			return
		}
		if err != nil {
			writeUpstreamError(req.Context(), w, "query", err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"category":    slug,
			"results":     toSearchResults(page.Hits, nil),
			"has_more":    page.Next != "",
			"cursor_next": page.Next,
		})
	}
}

func jobStatsHandler(jm JobsBackend) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		ctx := req.Context()
		totalJobs, err := jm.Count(ctx, nil)
		if err != nil {
			writeUpstreamError(req.Context(), w, "query", err)
			return
		}
		facets, err := jm.Facets(ctx)
		if err != nil {
			writeUpstreamError(req.Context(), w, "query", err)
			return
		}
		countries := len(facets["country"])
		// Company count: distinct employers of live listings. A failure is
		// an error, never a misleading 0.
		totalCompanies := 0
		if cc, ok := jm.(interface {
			CountCompanies(context.Context) (int, error)
		}); ok {
			n, cerr := cc.CountCompanies(ctx)
			if cerr != nil {
				writeUpstreamError(req.Context(), w, "query", cerr)
				return
			}
			totalCompanies = n
		}
		// Live listings per kind: the site promotes a vertical (scholarships,
		// tenders, funding, deals) only while it has some.
		kinds := facets["kind"]
		if kinds == nil {
			kinds = map[string]int{}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"total_jobs":      totalJobs,
			"total_companies": totalCompanies,
			"countries":       countries,
			"kinds":           kinds,
		})
	}
}

// feedTier matches the FeedTier type the SPA imports from
// ui/app/src/types/search.ts. Field names use snake_case to match the
// SPA's JSON parsing; cursor + has_more drive client-side pagination
// for the "Load more" affordance. The tier-page response
// (TierPageResponse) reads the next-page token as cursor_next, so both
// spellings carry the same value.
type feedTier struct {
	ID         string         `json:"id"`
	Label      string         `json:"label"`
	Jobs       []searchResult `json:"jobs"`
	Cursor     string         `json:"cursor"`
	CursorNext string         `json:"cursor_next"`
	HasMore    bool           `json:"has_more"`
	Country    string         `json:"country,omitempty"`
	Countries  []string       `json:"countries,omitempty"`
	Language   string         `json:"language,omitempty"`
}

// feedContext matches FeedContext on the SPA side. The geo-IP-derived
// country drives "local" tier filtering; the SPA reads context.country
// directly so this MUST be populated (or set to "") — `undefined` here
// is the exact crash the SPA exhibited before this rewrite.
type feedContext struct {
	Country   string   `json:"country"`
	Languages []string `json:"languages"`
	Region    string   `json:"region"`
}

// feedResponse matches FeedResponse on the SPA side. Facets is required
// (the SPA sidebar reads it); empty slices are fine for the no-result
// case. Sort echoes back the input so the SPA can show the active sort.
type feedResponse struct {
	Context feedContext             `json:"context"`
	Tiers   []feedTier              `json:"tiers"`
	Facets  map[string][]facetEntry `json:"facets"`
	Sort    string                  `json:"sort"`
}

// feedSort resolves the ordering of a feed request. A query ranks by
// relevance unless the caller picked a different order: the SPA sends
// sort=recent by default, which on a query would bury the best matches
// under whatever was posted last.
func feedSort(q, sort string) string {
	sort = strings.TrimSpace(sort)
	if q != "" && (sort == "" || sort == "recent") {
		return "relevance"
	}
	if sort == "" {
		return "recent"
	}
	return sort
}

// loadFeedTier runs one tier's page: the query text (q, with titleQ its
// "what" for the title rank), the shared filters and the sort are in r. The
// cursor is set when more rows match. The worldwide tier of a plain newest
// first feed is dealt in the varied order (varied.go), so it shows many
// countries and employers and not only the boards crawled last. A request
// that pages by number keeps plain recency: an offset cannot carry the window.
//
// The feed serves every live listing: unlike /api/search it has no
// last_seen_at window (live listings stay live until reconcile hides them).
func loadFeedTier(ctx context.Context, jm JobsBackend, id, label string, r searchRequest) (feedTier, error) {
	r.Filter = append(append([]map[string]any{}, r.Filter...), allTimeFilter())
	if id == feedTierGlobal && r.Q == "" && r.Sort == "recent" && r.Offset == 0 {
		v := newVariedOrder(time.Now())
		r.Varied = &v
	}
	// No total: has_more comes from the page itself (one row past the
	// limit), so a tier costs one query.
	page, err := jm.SearchPage(ctx, r)
	if err != nil {
		return feedTier{}, err
	}
	tier := feedTier{ID: id, Label: label, Jobs: toSearchResults(page.Hits, nil)}
	if page.Next != "" {
		tier.HasMore = true
		tier.Cursor = page.Next
		tier.CursorNext = page.Next
	}
	return tier, nil
}

// feedTierGlobal is the worldwide tier; every other tier is one country.
const feedTierGlobal = "global"

// feedHandler returns the home-page tiered feed in the shape the
// front-end SPA expects (see ui/app/src/types/search.ts FeedResponse):
// a "Near you" tier for the visitor's country (the country parameter, else
// CF-IPCountry) and a "Global" tier. The query (q, plus the l "where" text)
// and the listing filters (category, employment_type, remote_type,
// seniority, kind, salary) apply to every tier, and a query ranks by
// relevance. Tiers with no matching listing are left out, so a search that
// matches nothing returns no tiers and the SPA shows its empty state.
// fresh=1 asks for the home page's pools of recent jobs instead (fresh.go).
func feedHandler(jm JobsBackend) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		ctx := req.Context()
		qs := req.URL.Query()

		country := strings.ToUpper(strings.TrimSpace(qs.Get("country")))
		if country == "" {
			country = strings.ToUpper(strings.TrimSpace(req.Header.Get("CF-IPCountry")))
		}
		if wantsFresh(qs) {
			serveFreshFeed(w, req, jm, country)
			return
		}
		limitParam := qs.Get("tier_limit")
		if limitParam == "" {
			limitParam = qs.Get("per_tier")
		}
		perTier := parseLimit(limitParam, 20, 30)
		q := searchText(qs)
		sort := feedSort(q, qs.Get("sort"))
		filter := listingFilters(qs)

		resp := feedResponse{
			Context: feedContext{Country: country, Languages: []string{}},
			Tiers:   []feedTier{},
			Facets:  map[string][]facetEntry{},
			Sort:    sort,
		}

		if country != "" {
			localFilter := append(append([]map[string]any{}, filter...),
				map[string]any{"equals": map[string]any{"country": country}})
			local, err := loadFeedTier(ctx, jm, "local", "Near you",
				searchRequest{Q: q, TitleQ: qs.Get("q"), Filter: localFilter, Sort: sort, Limit: perTier})
			if err != nil {
				writeUpstreamError(req.Context(), w, "query", err)
				return
			}
			local.Country = country
			if len(local.Jobs) > 0 {
				resp.Tiers = append(resp.Tiers, local)
			}
		}

		global, err := loadFeedTier(ctx, jm, feedTierGlobal, "Global",
			searchRequest{Q: q, TitleQ: qs.Get("q"), Filter: filter, Sort: sort, Limit: perTier})
		if err != nil {
			writeUpstreamError(req.Context(), w, "query", err)
			return
		}
		if len(global.Jobs) > 0 {
			resp.Tiers = append(resp.Tiers, global)
		}

		// Best-effort facets — failure here should not blank out the
		// feed since results are the more important payload.
		if facets, ferr := jm.Facets(ctx); ferr == nil {
			resp.Facets = shapeFacetsForSPA(facets)
		}

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	}
}

// feedTierHandler returns one page of a specific tier (used by the
// SPA's "Load more" button), under the same query, filters and sort as
// the feed. The SPA passes back the cursor it was given. Response shape
// mirrors TierPageResponse in ui/app/src/types/search.ts.
func feedTierHandler(jm JobsBackend) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		ctx := req.Context()
		qs := req.URL.Query()
		tierName := qs.Get("tier")
		if tierName == "" {
			tierName = qs.Get("id")
		}
		// The SPA's loadTierPage sends no tier name, only the scope the feed
		// echoed: a country means the local tier.
		if tierName == "" {
			tierName = feedTierGlobal
			if strings.TrimSpace(qs.Get("country")) != "" {
				tierName = "local"
			}
		}
		limit := parseLimit(qs.Get("limit"), 20, 50)
		q := searchText(qs)
		sort := feedSort(q, qs.Get("sort"))
		after, offset := pageParams(qs)
		if offsetTooDeep(w, offset) {
			return
		}

		filter := listingFilters(qs)
		respCountry := ""
		if tierName == "local" {
			country := strings.ToUpper(strings.TrimSpace(qs.Get("country")))
			if country == "" {
				http.Error(w, `{"error":"country required for local tier"}`, http.StatusBadRequest)
				return
			}
			filter = append(filter, map[string]any{"equals": map[string]any{"country": country}})
			respCountry = country
		}

		tier, err := loadFeedTier(ctx, jm, tierName, tierName,
			searchRequest{Q: q, TitleQ: qs.Get("q"), Filter: filter, Sort: sort, Limit: limit, After: after, Offset: offset})
		if errors.Is(err, errBadCursor) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid cursor"})
			return
		}
		if err != nil {
			writeUpstreamError(req.Context(), w, "query", err)
			return
		}
		tier.Country = respCountry

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(tier)
	}
}

func variantsRejectedHandler(db func(context.Context, bool) *gorm.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		limit := parseLimit(req.URL.Query().Get("limit"), 100, 500)
		var rows []struct {
			VariantID  string          `json:"variant_id"`
			SourceID   string          `json:"source_id"`
			OccurredAt time.Time       `json:"occurred_at"`
			Details    json.RawMessage `json:"details"`
		}
		if err := db(req.Context(), true).WithContext(req.Context()).Raw(`SELECT variant_id,source_id,occurred_at,details
			FROM job_ingest_events WHERE event_type='rejected' ORDER BY occurred_at DESC LIMIT ?`, limit).Scan(&rows).Error; err != nil {
			writeError(w, http.StatusInternalServerError, "query_failed", err.Error())
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"rejections": rows, "count": len(rows)})
	}
}
