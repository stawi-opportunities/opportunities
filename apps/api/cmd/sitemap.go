package main

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/stawi-opportunities/opportunities/pkg/crawlpolicy"
)

// Sitemap feed: GET /api/sitemap/opportunities lists every live listing
// (slug, kind, last-modified day) in large keyset pages, for the SSR
// function that writes sitemap chunks. Pages are ordered by canonical_id
// (an xid, so roughly by first sighting): new listings append at the end and
// earlier chunks stay stable. The partial opportunities_sitemap_idx index
// (jobqueue.OpportunityRecord) covers the scan.

const (
	sitemapDefaultLimit = 5000
	sitemapMaxLimit     = 10000
	sitemapCursorPrefix = "o1:"
)

type sitemapItem struct {
	Slug    string `json:"slug"`
	Kind    string `json:"kind"`
	Lastmod string `json:"lastmod"`
}

type sitemapPage struct {
	Items []sitemapItem `json:"items"`
	// Total is the number of live listings, on the first page only.
	Total      *int   `json:"total,omitempty"`
	HasMore    bool   `json:"has_more"`
	CursorNext string `json:"cursor_next"`
	// Limit is the page size applied to this request and MaxLimit the
	// largest the feed serves, so a client sizing chunks by page never
	// assumes more per page than it gets.
	Limit    int `json:"limit"`
	MaxLimit int `json:"max_limit"`
}

func sitemapLimit(s string) int {
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil || n <= 0 {
		return sitemapDefaultLimit
	}
	return min(n, sitemapMaxLimit)
}

func encodeSitemapCursor(id string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(sitemapCursorPrefix + id))
}

func decodeSitemapCursor(c string) (string, error) {
	raw, err := base64.RawURLEncoding.DecodeString(c)
	if err != nil {
		return "", errBadCursor
	}
	id, ok := strings.CutPrefix(string(raw), sitemapCursorPrefix)
	if !ok || id == "" || strings.ContainsRune(id, 0) || !utf8.ValidString(id) {
		return "", errBadCursor
	}
	return id, nil
}

// sitemapSQL is the feed's page query ($1 after, $2 limit). Listings whose
// source forbids passing them on through feeds (noRedistributionPred) are
// left out.
func sitemapSQL() string {
	return `SELECT canonical_id, slug, kind, COALESCE(posted_at, first_seen_at)
		FROM opportunities
		WHERE ` + activePred() + ` AND ` + redistributablePred() + ` AND canonical_id > $1
		ORDER BY canonical_id
		LIMIT $2`
}

// redistributablePred excludes listings whose source's terms forbid
// passing them on to other job boards and search engines "including through
// feeds or JobPosting structured data" (Himalayas' API terms). Such
// listings are shown on stawicv.com and link back, but stay out of the
// public sitemap feed and carry no JobPosting JSON-LD
// (functions/_lib/job-page.ts: redistributionForbidden). The source stamps
// its terms on the listing at ingest (attributes.source_terms, from the
// source's own base URL); rows ingested before the stamp are recognised by
// an apply URL on the source's host until a re-crawl stamps them.
func redistributablePred() string {
	sourceHosts := crawlpolicy.NoRedistributionSourceHosts()
	hosts := make([]string, len(sourceHosts))
	for i, h := range sourceHosts {
		hosts[i] = strings.ReplaceAll(h, ".", `\.`)
	}
	return `COALESCE(attributes->>'` + crawlpolicy.SourceTermsAttr + `','') <> '` + crawlpolicy.SourceTermsNoRedistribution + `'` +
		` AND apply_url !~* '^https?://([a-z0-9-]+\.)*(` + strings.Join(hosts, "|") + `)(:[0-9]+)?(/|\?|#|$)'`
}

// SitemapPage returns up to limit live listings after the canonical id
// after ("" from the start), and whether more follow. lastmod is the
// posting day, else the first sighting: no column records a content change,
// and updated_at moves on every crawl.
func (p *jobsPostgres) SitemapPage(ctx context.Context, after string, limit int, withTotal bool) (sitemapPage, error) {
	db, err := p.sqlDB(ctx, true)
	if err != nil {
		return sitemapPage{}, err
	}
	rows, err := db.QueryContext(ctx, sitemapSQL(), after, limit+1)
	if err != nil {
		return sitemapPage{}, fmt.Errorf("postgres: sitemap: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := sitemapPage{Items: make([]sitemapItem, 0, min(limit, 1024))}
	last := ""
	for rows.Next() {
		var id string
		var it sitemapItem
		var mod time.Time
		if err := rows.Scan(&id, &it.Slug, &it.Kind, &mod); err != nil {
			return sitemapPage{}, fmt.Errorf("postgres: sitemap scan: %w", err)
		}
		if len(out.Items) == limit {
			out.HasMore = true
			out.CursorNext = encodeSitemapCursor(last)
			break
		}
		it.Lastmod = mod.UTC().Format(time.DateOnly)
		out.Items = append(out.Items, it)
		last = id
	}
	if err := rows.Err(); err != nil {
		return sitemapPage{}, err
	}
	if withTotal {
		var n int
		if err := db.QueryRowContext(ctx, `SELECT count(*) FROM opportunities WHERE `+activePred()+` AND `+redistributablePred()).Scan(&n); err != nil {
			return sitemapPage{}, fmt.Errorf("postgres: sitemap count: %w", err)
		}
		out.Total = &n
	}
	return out, nil
}

// sitemapHandler serves GET /api/sitemap/opportunities?cursor=&limit=
// (limit default 5000, max 10000). The first page also carries the total,
// so the sitemap index can be sized. Responses are cacheable for an hour:
// sitemaps tolerate that lag and the edge absorbs the crawl load.
func sitemapHandler(jm JobsBackend) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		qs := req.URL.Query()
		after := ""
		if c := strings.TrimSpace(qs.Get("cursor")); c != "" {
			id, err := decodeSitemapCursor(c)
			if err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid cursor"})
				return
			}
			after = id
		}
		limit := sitemapLimit(qs.Get("limit"))
		page, err := jm.SitemapPage(req.Context(), after, limit, after == "")
		if errors.Is(err, errBadCursor) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid cursor"})
			return
		}
		if err != nil {
			writeUpstreamError(req.Context(), w, "sitemap", err)
			return
		}
		page.Limit, page.MaxLimit = limit, sitemapMaxLimit
		w.Header().Set("Cache-Control", "public, max-age=3600, s-maxage=3600")
		writeJSON(w, http.StatusOK, page)
	}
}
