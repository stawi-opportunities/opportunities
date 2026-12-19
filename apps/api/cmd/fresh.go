package main

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/stawi-opportunities/opportunities/pkg/locale"
)

// The home page's "Fresh jobs" (GET /api/feed?fresh=1&country=XX): pools of
// recent jobs, from which the site draws a different handful on every visit
// (ui/app/src/utils/freshJobs.ts). The response is a pool, not the pick, so
// it is the same for everyone in a country and caches by its URL.
const (
	// freshMaxAge is how old a job may be and still be called fresh.
	freshMaxAge = 14 * 24 * time.Hour
	// freshSlots is how many jobs the home page shows: a country with fewer
	// than this gets its region, and then the world, as fill.
	freshSlots = 8
	// freshPoolMax bounds each pool; freshPerEmployer stops one employer's
	// bulk posting from being the whole pool.
	freshPoolMax     = 60
	freshPerEmployer = 2
	// The regional and world pools hold a few jobs of many countries.
	freshRegionPerCountry = 8
	freshWorldPerCountry  = 3
)

// freshPool selects one pool of recent jobs, newest first.
type freshPool struct {
	// Countries to draw from; every country when empty.
	Countries []string
	// Not is a country left out (the visitor's own, already in its pool).
	Not string
	// PerCountry caps one country's share. The countries with the most
	// fresh jobs come first when the limit does not reach them all.
	PerCountry int
	Limit      int
}

func (f freshPool) key() string {
	return strings.Join(f.Countries, ",") + "|" + f.Not + "|" + strconv.Itoa(f.PerCountry) + "|" + strconv.Itoa(f.Limit)
}

// FreshJobs returns a pool of live jobs posted in the last freshMaxAge, at
// most freshPerEmployer per employer and country, newest first. A job whose
// source gave no date counts from the day it was first seen, and says so
// (searchResult.FirstSeen).
func (p *jobsPostgres) FreshJobs(ctx context.Context, f freshPool) ([]searchResult, error) {
	load := func(ctx context.Context) ([]searchResult, error) { return p.loadFresh(ctx, f) }
	if p.aggs == nil {
		return load(ctx)
	}
	return cachedAggregate(ctx, p.aggs, p.aggs.fresh, f.key(), load)
}

func (p *jobsPostgres) loadFresh(ctx context.Context, f freshPool) ([]searchResult, error) {
	db, err := p.sqlDB(ctx, true)
	if err != nil {
		return nil, err
	}
	args := []any{time.Now().UTC().Add(-freshMaxAge), freshPerEmployer, f.PerCountry, f.Limit}
	where := ` AND COALESCE(country, '') <> ''`
	if len(f.Countries) > 0 {
		ph := make([]string, len(f.Countries))
		for i, c := range f.Countries {
			args = append(args, c)
			ph[i] = "$" + intToStr(len(args))
		}
		where = ` AND country IN (` + strings.Join(ph, ", ") + `)`
	}
	if f.Not != "" {
		args = append(args, f.Not)
		where += ` AND country <> $` + intToStr(len(args))
	}
	// The windows run over narrow rows; the full row is read only for the
	// jobs that made the pool.
	q := `WITH recent AS (
	        SELECT canonical_id, country, posted_at IS NULL AS undated,
	               COALESCE(posted_at, first_seen_at) AS fresh_at,
	               row_number() OVER (PARTITION BY country, COALESCE(company_key, canonical_id::text)
	                                  ORDER BY COALESCE(posted_at, first_seen_at) DESC, canonical_id) AS employer_n
	          FROM opportunities
	         WHERE ` + activePred() + ` AND kind = 'job'` + where + `
	           AND (posted_at >= $1 OR (posted_at IS NULL AND first_seen_at >= $1))
	      ), ranked AS (
	        SELECT canonical_id, undated, fresh_at, country AS fresh_country,
	               row_number() OVER (PARTITION BY country ORDER BY fresh_at DESC, canonical_id) AS country_n,
	               count(*) OVER (PARTITION BY country) AS country_total
	          FROM recent WHERE employer_n <= $2
	      ), pool AS (
	        SELECT canonical_id, undated, fresh_at FROM ranked WHERE country_n <= $3
	         ORDER BY country_total DESC, fresh_country, country_n LIMIT $4
	      )
	      SELECT ` + selectColumns + `, undated
	        FROM opportunities JOIN pool USING (canonical_id)
	       ORDER BY fresh_at DESC, canonical_id`
	rows, err := db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("postgres: fresh jobs: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]searchResult, 0, f.Limit)
	for rows.Next() {
		var undated bool
		j, err := scanJob(rows, &undated)
		if err != nil {
			return nil, fmt.Errorf("postgres: fresh jobs scan: %w", err)
		}
		r := toSearchResult(j, nil)
		r.FirstSeen = undated
		r.Snippet = "" // the home rows do not show it; a pool is 60 rows
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("postgres: fresh jobs: %w", err)
	}
	return out, nil
}

var countryCodeRE = regexp.MustCompile(`^[A-Z]{2}$`)

// wantsFresh reports whether a feed request asks for the fresh pools.
func wantsFresh(qs url.Values) bool { return qs.Get("fresh") == "1" }

// freshFeed answers the feed with the fresh pools: "local", the visitor's
// country; when that cannot fill freshSlots, "regional", its region; and
// when the two cannot (or the country is unknown), "global", a few jobs each
// from the countries with the most.
func freshFeed(ctx context.Context, jm JobsBackend, country string, limit int) (feedResponse, error) {
	if !countryCodeRE.MatchString(country) || country == "XX" {
		country = "" // Cloudflare's XX (unknown) and T1 (Tor), or malformed
	}
	resp := feedResponse{
		Context: feedContext{Country: country, Languages: []string{}},
		Tiers:   []feedTier{},
		Facets:  map[string][]facetEntry{},
		Sort:    "recent",
	}
	have := 0
	add := func(tier feedTier, pool freshPool) error {
		jobs, err := jm.FreshJobs(ctx, pool)
		if err != nil {
			return err
		}
		if tier.Jobs = jobs; len(jobs) > 0 {
			resp.Tiers = append(resp.Tiers, tier)
		}
		have += len(jobs)
		return nil
	}
	if country != "" {
		err := add(feedTier{ID: "local", Label: "Near you", Country: country},
			freshPool{Countries: []string{country}, PerCountry: limit, Limit: limit})
		if err != nil {
			return resp, err
		}
		if region := locale.RegionOf(country); have < freshSlots && region != locale.RegionUnknown {
			resp.Context.Region = string(region)
			near := locale.CountriesIn(region)
			err := add(feedTier{ID: "regional", Label: locale.RegionLabel(region), Countries: near},
				freshPool{Countries: near, Not: country, PerCountry: freshRegionPerCountry, Limit: limit})
			if err != nil {
				return resp, err
			}
		}
	}
	if have < freshSlots {
		err := add(feedTier{ID: "global", Label: "Around the world"},
			freshPool{Not: country, PerCountry: freshWorldPerCountry, Limit: limit})
		if err != nil {
			return resp, err
		}
	}
	return resp, nil
}

// serveFreshFeed writes the fresh feed for country.
func serveFreshFeed(w http.ResponseWriter, req *http.Request, jm JobsBackend, country, limit string) {
	resp, err := freshFeed(req.Context(), jm, country, parseLimit(limit, freshPoolMax, freshPoolMax))
	if err != nil {
		writeUpstreamError(req.Context(), w, "query", err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}
