package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/stawi-opportunities/opportunities/apps/crawler/service"
	"github.com/stawi-opportunities/opportunities/pkg/connectors"
	"github.com/stawi-opportunities/opportunities/pkg/connectors/httpx"
	"github.com/stawi-opportunities/opportunities/pkg/crawlaccept"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	eventsv1 "github.com/stawi-opportunities/opportunities/pkg/events/v1"
	"github.com/stawi-opportunities/opportunities/pkg/opportunity"
	"github.com/stawi-opportunities/opportunities/pkg/recipe"
	"github.com/stawi-opportunities/opportunities/pkg/sourceverify"
)

// listEndpoint is the first URL the recipe's list rule requests, resolved
// against the base URL ("" when it cannot be built).
func listEndpoint(rec *recipe.Recipe, baseURL string) string {
	b, err := url.Parse(baseURL)
	if err != nil {
		return ""
	}
	if rec.List.Endpoint == "" {
		return b.String()
	}
	ep := strings.ReplaceAll(rec.List.Endpoint, "{tenant}", firstTenant(rec))
	r, err := url.Parse(ep)
	if err != nil {
		return ""
	}
	return b.ResolveReference(r).String()
}

func firstTenant(rec *recipe.Recipe) string {
	if len(rec.List.Tenants) > 0 {
		return rec.List.Tenants[0]
	}
	return ""
}

// checkRobots exits non-zero when robots.txt forbids any of urls for the
// crawler's User-Agent.
func checkRobots(ctx context.Context, rc *sourceverify.RobotsHTTPChecker, ua string, urls []string) {
	denied := 0
	for _, u := range urls {
		ok, err := rc.Allowed(ctx, u, ua)
		switch {
		case err != nil:
			fmt.Printf("WARN %s: %v\n", u, err)
		case ok:
			fmt.Printf("OK   %s\n", u)
		default:
			fmt.Printf("DENY %s\n", u)
			denied++
		}
	}
	if denied > 0 {
		fmt.Println("\nVERDICT: NOT VERIFIED — robots.txt disallows the crawler")
		os.Exit(1)
	}
}

// dryCrawl runs the recipe for a bounded number of pages through the
// production accept path and reports what a crawl would store.
type dryCrawl struct {
	pages   int
	out     string
	print   int
	fetcher recipe.Fetcher
	reg     *opportunity.Registry
	src     *domain.Source
}

// sampleRow is one accepted listing as written to -sample-out.
type sampleRow struct {
	Kind          string         `json:"kind"`
	Title         string         `json:"title"`
	IssuingEntity string         `json:"issuing_entity"`
	Country       string         `json:"country"`
	Location      string         `json:"location"`
	Remote        bool           `json:"remote"`
	PostedAt      string         `json:"posted_at,omitempty"`
	Deadline      string         `json:"deadline,omitempty"`
	ApplyURL      string         `json:"apply_url"`
	Description   string         `json:"description"`
	Attributes    map[string]any `json:"attributes,omitempty"`
}

func (d dryCrawl) run(ctx context.Context, rec *recipe.Recipe) {
	if d.pages <= 0 {
		return
	}
	fmt.Printf("\n── 4. dry crawl (%d pages, accept path) ──\n", d.pages)
	ex := recipe.NewExecutor(rec, d.fetcher,
		recipe.WithHostLimiter(recipe.NewHostLimiter(recipe.DefaultHostInterval)))
	var (
		st       recipe.PageState
		rows     []sampleRow
		found    int
		rejected = map[string]int{}
	)
	for page := 0; page < d.pages; page++ {
		items, _, status, next, done, err := ex.Page(ctx, *d.src, st)
		if err != nil {
			fmt.Printf("page %d: %v (status=%d)\n", page+1, err, status)
			break
		}
		for _, it := range items {
			found++
			res := crawlaccept.Accept(crawlaccept.Input{Opp: it, Source: d.src, Kinds: d.reg})
			if res.Rejected != nil {
				rejected[res.Rejected.Reason+" "+strings.Join(res.Rejected.Missing, ",")]++
				continue
			}
			if res.Accepted != nil {
				rows = append(rows, toSample(res.Accepted))
			}
		}
		if done {
			break
		}
		st = next
	}
	fmt.Printf("found=%d accepted=%d rejected=%d truncated=%q\n", found, len(rows), found-len(rows), ex.Truncation())
	for reason, n := range rejected {
		fmt.Printf("     rejected %-40s %d\n", reason, n)
	}
	printCompleteness(rows)
	for i, r := range rows {
		if i >= d.print {
			break
		}
		fmt.Printf("     • %s | %s | %s | %s | deadline=%s | %s\n",
			trunc(r.Title, 60), trunc(r.IssuingEntity, 35), r.Country, trunc(r.Location, 30), r.Deadline, trunc(r.ApplyURL, 80))
	}
	if d.out != "" {
		fatal(writeJSONL(d.out, rows), "write sample")
		fmt.Printf("wrote %d listings to %s\n", len(rows), d.out)
	}
}

func toSample(v *eventsv1.VariantIngestedV1) sampleRow {
	r := sampleRow{
		Kind: v.Kind, Title: v.Title, IssuingEntity: v.IssuingEntity,
		Country: v.AnchorCountry, Remote: v.Remote, ApplyURL: v.ApplyURL,
		Attributes: v.Attributes,
	}
	str := func(k string) string {
		if s, ok := v.Attributes[k].(string); ok {
			return s
		}
		return ""
	}
	r.Description = str("description")
	r.Location = str("location_text")
	if r.Country == "" {
		r.Country = str("country")
	}
	for _, k := range []string{"posted_at", "deadline"} {
		val := v.Attributes[k]
		var s string
		switch t := val.(type) {
		case string:
			s = t
		case time.Time:
			s = t.Format(time.RFC3339)
		}
		if k == "posted_at" {
			r.PostedAt = s
		} else {
			r.Deadline = s
		}
	}
	return r
}

// printCompleteness reports, per field, the share of accepted listings that
// carry it, and the country mix.
func printCompleteness(rows []sampleRow) {
	if len(rows) == 0 {
		return
	}
	n := float64(len(rows))
	count := func(f func(sampleRow) bool) string {
		c := 0
		for _, r := range rows {
			if f(r) {
				c++
			}
		}
		return fmt.Sprintf("%3.0f%%", 100*float64(c)/n)
	}
	fmt.Printf("     fields: employer %s  country %s  location %s  deadline %s  posted %s  description>200 %s\n",
		count(func(r sampleRow) bool { return r.IssuingEntity != "" && r.IssuingEntity != "Unknown" }),
		count(func(r sampleRow) bool { return r.Country != "" }),
		count(func(r sampleRow) bool { return r.Location != "" }),
		count(func(r sampleRow) bool { return r.Deadline != "" }),
		count(func(r sampleRow) bool { return r.PostedAt != "" }),
		count(func(r sampleRow) bool { return len(r.Description) > 200 }),
	)
	byCountry := map[string]int{}
	for _, r := range rows {
		byCountry[r.Country]++
	}
	keys := make([]string, 0, len(byCountry))
	for k := range byCountry {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(a, b int) bool { return byCountry[keys[a]] > byCountry[keys[b]] })
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf("%s=%d", k, byCountry[k]))
	}
	fmt.Printf("     countries: %s\n", strings.Join(parts, " "))
}

func writeJSONL(path string, rows []sampleRow) error {
	f, err := os.Create(path) //nolint:gosec // operator-supplied output path
	if err != nil {
		return fmt.Errorf("create %s: %w", path, err)
	}
	enc := json.NewEncoder(f)
	for _, r := range rows {
		if err := enc.Encode(r); err != nil {
			_ = f.Close()
			return fmt.Errorf("encode row: %w", err)
		}
	}
	return f.Close()
}

// runEngine dry-crawls a source with one of the crawler's connector engines
// (as production builds them: robots enforced on every fetch, paced per
// host, identifying honestly) and reports like the recipe dry crawl. It
// returns the process exit code.
func runEngine(ctx context.Context, src *domain.Source, reg *opportunity.Registry, ua string, d dryCrawl) int {
	// Public-only, as the crawler: sitemap <loc>s and ATS links are
	// third-party URLs (SSRF guard).
	client := httpx.NewClientFromDoer(httpx.NewPublicClient(30*time.Second), ua).
		WithReliefWebAppName(os.Getenv("RELIEFWEB_APPNAME")).RespectRobots()
	limiter := httpx.NewHostLimiter(time.Second)
	conn, ok := service.BuildRegistry(ctx, client, nil, limiter).Get(src.Type)
	if !ok {
		fmt.Printf("FAIL: no connector for engine %q\n", src.Type)
		return 2
	}
	fmt.Printf("── dry crawl: %s engine, %d pages (robots enforced per fetch) ──\n", src.Type, d.pages)
	it := conn.Crawl(ctx, *src)
	var (
		rows     []sampleRow
		found    int
		rejected = map[string]int{}
	)
	for page := 0; page < d.pages && it.Next(ctx); page++ {
		for _, opp := range it.Items() {
			found++
			res := crawlaccept.Accept(crawlaccept.Input{Opp: opp, Source: src, Kinds: reg})
			if res.Rejected != nil {
				rejected[res.Rejected.Reason+" "+strings.Join(res.Rejected.Missing, ",")]++
				continue
			}
			if res.Accepted != nil {
				rows = append(rows, toSample(res.Accepted))
			}
		}
	}
	if err := it.Err(); err != nil {
		fmt.Printf("iterator error: %v (status=%d)\n", err, it.HTTPStatus())
	}
	fmt.Printf("found=%d accepted=%d rejected=%d exhausted=%v\n", found, len(rows), found-len(rows), connectors.Exhausted(it))
	for reason, n := range rejected {
		fmt.Printf("     rejected %-40s %d\n", reason, n)
	}
	printCompleteness(rows)
	for i, r := range rows {
		if i >= d.print {
			break
		}
		fmt.Printf("     • %s | %s | %s | %s | deadline=%s | %s\n",
			trunc(r.Title, 60), trunc(r.IssuingEntity, 35), r.Country, trunc(r.Location, 30), r.Deadline, trunc(r.ApplyURL, 80))
	}
	if d.out != "" {
		fatal(writeJSONL(d.out, rows), "write sample")
		fmt.Printf("wrote %d listings to %s\n", len(rows), d.out)
	}
	if len(rows) == 0 {
		return 1
	}
	return 0
}
