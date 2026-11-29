package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"unicode"

	"github.com/pitabwire/util"
)

// relatedHandler serves GET /api/opportunities/{id}/related — similar listings
// for the detail page (same kind + shared title tokens / country / entity).
//
// Query:
//
//	limit — default 8, max 24
func relatedHandler(jm JobsBackend) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		id := req.PathValue("id")
		if id == "" {
			http.Error(w, `{"error":"id required"}`, http.StatusBadRequest)
			return
		}
		limit := parseLimit(req.URL.Query().Get("limit"), 8, 24)

		src, err := jm.GetBySlug(req.Context(), id)
		if err != nil {
			writeUpstreamError(req.Context(), w, "query", err)
			return
		}
		if !servePublicly(w, src) {
			return
		}

		// Text search on the distinctive title tokens, any of them (OR):
		// requiring every token only ever matched the listing itself. Same
		// kind and country as the source listing; recent listings of that
		// kind and country fill a short result.
		terms := relatedTerms(src.Title, src.IssuingEntity)
		filter := []map[string]any{}
		if k := strings.TrimSpace(src.Kind); k != "" {
			filter = append(filter, map[string]any{"equals": map[string]any{"kind": k}})
		}
		if c := strings.TrimSpace(src.Country); c != "" {
			filter = append(filter, map[string]any{"equals": map[string]any{"country": c}})
		}

		// Over-fetch then drop self + de-dupe.
		fetchLimit := limit * 3
		if fetchLimit < 24 {
			fetchLimit = 24
		}
		var hits, fill []job
		degraded := false
		if len(terms) > 0 {
			// One page, no total and no facets: related listings show neither.
			page, sErr := jm.SearchPage(req.Context(), searchRequest{
				AnyTerms: terms, Filter: filter, Sort: "relevance", Limit: fetchLimit,
			})
			if sErr != nil {
				util.Log(req.Context()).WithError(sErr).Warn("related: text search failed; using recent listings")
				degraded = true
			}
			hits = page.Hits
		}
		if len(hits) <= limit {
			rows, sErr := jm.SearchFiltered(req.Context(), filter, fetchLimit, "posted_at")
			if sErr != nil {
				writeUpstreamError(req.Context(), w, "query", sErr)
				return
			}
			fill = rows
		}

		out := make([]job, 0, limit)
		seen := map[string]struct{}{src.Slug: {}, src.CanonicalID: {}}
		// Prefer same issuing entity first.
		entity := strings.ToLower(strings.TrimSpace(src.IssuingEntity))
		pick := func(preferEntity bool) {
			for _, h := range hits {
				if len(out) >= limit {
					return
				}
				key := h.Slug
				if key == "" {
					key = h.CanonicalID
				}
				if _, ok := seen[key]; ok {
					continue
				}
				if preferEntity {
					if entity == "" || !strings.EqualFold(strings.TrimSpace(h.IssuingEntity), entity) {
						continue
					}
				} else if entity != "" && strings.EqualFold(strings.TrimSpace(h.IssuingEntity), entity) {
					continue // already considered
				}
				seen[key] = struct{}{}
				if h.CanonicalID != "" {
					seen[h.CanonicalID] = struct{}{}
				}
				out = append(out, h)
			}
		}
		// Text matches first (same employer, then others); recent listings
		// of the same kind and country only fill the remaining slots.
		pick(true)
		pick(false)
		hits = fill
		pick(true)
		pick(false)

		if degraded {
			// Recent listings stand in for the failed text search: do not let
			// a shared cache keep the weaker answer.
			markUncacheable(w)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"source_slug": src.Slug,
			"count":       len(out),
			"results":     toSearchResults(out, nil),
		})
	}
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
