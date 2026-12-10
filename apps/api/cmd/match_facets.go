package main

import (
	"context"
	"database/sql"
	"strings"
)

// facetFilterColumns are the filter names that narrow each facet family. A
// family's counts ignore its own filter (and only its own), so a list
// filtered to Kenya still offers the other countries, each with the count
// it would show under the remaining filters.
var facetFilterColumns = map[string][]string{
	"kind":               {"kind"},
	"country":            {"country"},
	"geo_scope":          {"geo_scope"},
	"employment_type":    {"employment_type"},
	"seniority":          {"seniority"},
	"field_of_study":     {"field_of_study"},
	"degree_level":       {"degree_level"},
	"procurement_domain": {"procurement_domain"},
	"focus_area":         {"focus_area"},
	"categories":         {"categories", "category"},
}

// withoutFacetFilter is filter without the equals clauses on family's
// columns. filter itself is not modified.
func withoutFacetFilter(filter []map[string]any, family string) []map[string]any {
	cols := facetFilterColumns[family]
	out := make([]map[string]any, 0, len(filter))
	for _, clause := range filter {
		eq, ok := clause["equals"].(map[string]any)
		if !ok {
			out = append(out, clause)
			continue
		}
		kept := make(map[string]any, len(eq))
		for col, v := range eq {
			if !containsString(cols, col) {
				kept[col] = v
			}
		}
		if len(kept) > 0 {
			out = append(out, map[string]any{"equals": kept})
		}
	}
	return out
}

func containsString(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// needsMatchFacets reports whether r's facets differ from the cached facets
// of its kind: any text, or any filter beyond the kind and the time window.
func needsMatchFacets(r searchRequest) bool {
	if strings.TrimSpace(r.Q) != "" || len(r.AnyTerms) > 0 {
		return true
	}
	for _, clause := range r.Filter {
		if _, ok := clause["since"]; ok && len(clause) == 1 {
			continue
		}
		eq, ok := clause["equals"].(map[string]any)
		if !ok {
			return true
		}
		for col := range eq {
			if col != "kind" {
				return true
			}
		}
	}
	return false
}

// matchFacets counts the facets of r's matches: each family over the
// listings that match the text and every other filter, so a count is what
// choosing that option would list. Cached like the counts, per text and
// filter.
func (p *jobsPostgres) matchFacets(ctx context.Context, db *sql.DB, r searchRequest) (map[string]map[string]int, error) {
	load := func(ctx context.Context) (map[string]map[string]int, error) {
		type scoped struct {
			where string
			args  []any
		}
		byFilter := map[string]scoped{}
		scopes := map[string]scoped{}
		for family := range facetFilterColumns {
			sub := searchRequest{Q: r.Q, AnyTerms: r.AnyTerms, Filter: withoutFacetFilter(r.Filter, family), Limit: 1}
			key := countCacheKey("", "", sub.Filter)
			sc, ok := byFilter[key]
			if !ok {
				plan, err := p.planSearch(ctx, db, sub)
				if err != nil {
					return nil, err
				}
				sc = scoped{plan.countWhere, plan.countArgs}
				byFilter[key] = sc
			}
			scopes[family] = sc
		}
		return p.loadFacets(ctx, filterKind(r.Filter), func(family string) (string, []any) {
			sc := scopes[family]
			return sc.where, sc.args
		})
	}
	if p.aggs == nil {
		return load(ctx)
	}
	key := countCacheKey(p.searchBackend+"/facets", r.Q+"\x1d"+strings.Join(r.AnyTerms, "\x1d"), r.Filter)
	return cachedAggregate(ctx, p.aggs, p.aggs.facets, key, load)
}
