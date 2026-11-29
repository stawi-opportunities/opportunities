// recipe-verify dry-runs an extraction recipe against the LIVE site using
// the exact production code paths and reports whether it produces the
// required outcome:
//
//  1. structural Validate() — enums, selectors, required-field extractors
//  2. ValidateRecipe() — the activation quality gate: discover real detail
//     pages, fetch them, extract every field, run opportunity.Verify
//  3. Executor.Page() — one real list-page execution, proving the list
//     rule + pagination produce items end-to-end (the part the activation
//     gate does not exercise)
//
// Usage:
//
//	go run ./cmd/recipe-verify -recipe recipe.json -base-url https://www.example.com \
//	    [-kinds job] [-country KE] [-samples 3] [-kinds-dir definitions/opportunity-kinds]
//	    [-pages 4 -sample-out out.jsonl -print 10]
//
// Before anything is fetched past robots.txt, the base URL, the listing
// endpoint and every sampled detail page are checked against the site's
// robots.txt for the crawler's own User-Agent; a disallowed URL fails the
// run. With -pages, the recipe then crawls that many pages exactly as a
// crawl slice does (host-paced), every item goes through the production
// accept path (crawlaccept.Accept: Verify, normalise, pack) and the
// accepted listings are written to -sample-out as JSON lines: the dry
// crawl and the quality sample for onboarding a source.
//
// Exit code 0 = recipe verified (robots allow it, gate pass rate met AND
// page 1 yields items).
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/stawi-opportunities/opportunities/pkg/connectors/httpx"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/opportunity"
	"github.com/stawi-opportunities/opportunities/pkg/outbound"
	"github.com/stawi-opportunities/opportunities/pkg/recipe"
	"github.com/stawi-opportunities/opportunities/pkg/sourceverify"
)

// crawlerUserAgent is the production crawler's User-Agent
// (apps/crawler/config USER_AGENT default): robots.txt is evaluated for it
// and every request carries it, so a dry run sees what production sees.
const crawlerUserAgent = "opportunities-bot/2.0 (+https://stawicv.com)"

func main() {
	recipePath := flag.String("recipe", "", "path to recipe JSON (or '-' for stdin)")
	baseURL := flag.String("base-url", "", "source base URL (listing page)")
	kinds := flag.String("kinds", "job", "comma-separated source kinds")
	sampleN := flag.Int("samples", 3, "detail pages to validate against")
	kindsDir := flag.String("kinds-dir", "definitions/opportunity-kinds", "opportunity kind definitions dir")
	passThreshold := flag.Float64("threshold", 0.8, "required validation pass rate")
	country := flag.String("country", "", "source country (ISO 3166-1 alpha-2), the fallback for listings without one")
	userAgent := flag.String("ua", crawlerUserAgent, "User-Agent for requests and robots.txt")
	pages := flag.Int("pages", 0, "dry-crawl this many pages through the accept path (0 = skip)")
	sampleOut := flag.String("sample-out", "", "write accepted listings of the dry crawl as JSON lines")
	printN := flag.Int("print", 10, "accepted listings of the dry crawl to print")
	timeout := flag.Duration("timeout", 3*time.Minute, "overall deadline for the run")
	engine := flag.String("engine", "", "dry-crawl with a connector engine instead of a recipe (workday, sitemap, smartrecruiters_api, schema_org)")
	flag.Parse()

	if (*recipePath == "" && *engine == "") || *baseURL == "" {
		fmt.Fprintln(os.Stderr, "usage: recipe-verify -recipe recipe.json -base-url https://… | -engine workday -base-url https://…")
		os.Exit(2)
	}

	ctx, cancel := context.WithTimeout(context.Background(), *timeout)
	defer cancel()

	if *engine != "" {
		reg, err := opportunity.LoadFromDir(*kindsDir)
		fatal(err, "load kind registry")
		src := domain.Source{
			Type: domain.SourceType(*engine), BaseURL: *baseURL,
			Country: strings.ToUpper(strings.TrimSpace(*country)),
			Kinds:   strings.Split(*kinds, ","), Status: domain.SourceActive,
		}
		src.ID = "recipe-verify"
		os.Exit(runEngine(ctx, &src, reg, *userAgent, dryCrawl{pages: max(*pages, 1), out: *sampleOut, print: *printN}))
	}

	raw, err := readInput(*recipePath)
	fatal(err, "read recipe")

	var rec recipe.Recipe
	fatal(json.Unmarshal(raw, &rec), "parse recipe JSON")
	rec.Normalize()

	fmt.Printf("── 1. structural validation ─────────────────────────\n")
	if verr := rec.Validate(); verr != nil {
		fmt.Printf("FAIL: %v\n", verr)
		os.Exit(1)
	}
	fmt.Printf("OK   acquisition=%s list.mode=%s pagination=%s\n",
		rec.Acquisition, rec.List.Mode, rec.List.Pagination.Mode)

	reg, err := opportunity.LoadFromDir(*kindsDir)
	fatal(err, "load kind registry")

	src := domain.Source{
		BaseURL: *baseURL,
		Country: strings.ToUpper(strings.TrimSpace(*country)),
		Kinds:   strings.Split(*kinds, ","),
		Status:  domain.SourceActive,
	}
	src.ID = "recipe-verify"

	// Match production's fetch path: direct browser-emulated fetch first, with
	// a scrape.do unblocker fallback for WAF/anti-bot sites when SCRAPEDO_TOKEN
	// is set. Without the token, falls back to a plain browser-emulated client
	// (fine for sites that don't block).
	var client *httpx.Client
	httpDoer := outbound.NewClient(30 * time.Second)
	ucfg := httpx.UnblockerConfig{
		ScrapeDoToken:  os.Getenv("SCRAPEDO_TOKEN"),
		ScrapeDoRender: os.Getenv("SCRAPEDO_RENDER") == "true",
		ScrapeDoSuper:  os.Getenv("SCRAPEDO_SUPER") == "true",
		ProxyURL:       os.Getenv("UNBLOCKER_PROXY_URL"), // e.g. brightdata-api://<token>@<zone>
		Timeout:        60 * time.Second,
	}
	if ucfg.ScrapeDoToken != "" || ucfg.ProxyURL != "" {
		unblocker, desc, _, uerr := httpx.NewUnblocker(ucfg, httpDoer)
		if uerr != nil || unblocker == nil {
			fmt.Fprintf(os.Stderr, "warn: unblocker disabled: %v\n", uerr)
			client = httpx.NewClient(20*time.Second, *userAgent)
		} else {
			fmt.Fprintf(os.Stderr, "note: unblocker fallback enabled (%s)\n", desc)
			client = httpx.NewClientFromDoer(httpx.NewFallbackDoer(httpDoer, unblocker), *userAgent)
		}
	} else {
		client = httpx.NewClient(20*time.Second, *userAgent)
	}
	fetcher := recipe.NewHTTPFetcher(client)
	robots := sourceverify.NewRobotsHTTPChecker(httpDoer, 10*time.Second)

	fmt.Printf("\n── robots.txt (%s) ──\n", *userAgent)
	robotsURLs := []string{*baseURL}
	if listURL := listEndpoint(&rec, *baseURL); listURL != "" && listURL != *baseURL {
		robotsURLs = append(robotsURLs, listURL)
	}
	checkRobots(ctx, robots, *userAgent, robotsURLs)
	dry := dryCrawl{
		pages: *pages, out: *sampleOut, print: *printN,
		fetcher: fetcher, reg: reg, src: &src,
	}

	// API mode extracts inline from the JSON response — there are no
	// separate detail pages, so skip the detail-sample gate and verify
	// straight from the live API call (stage 3) + opportunity.Verify.
	if rec.Acquisition == "api" {
		fmt.Printf("\n── 2. api extraction (live JSON → Verify) ──\n")
		ex := recipe.NewExecutor(&rec, fetcher)
		items, _, status, _, done, perr := ex.Page(ctx, src, recipe.PageState{})
		if perr != nil {
			fmt.Printf("FAIL: api page 1: %v (status=%d)\n", perr, status)
			os.Exit(1)
		}
		verified := 0
		var firstFail string
		for i := range items {
			if v := opportunity.Verify(&items[i], &src, reg); v.OK {
				verified++
			} else if firstFail == "" {
				firstFail = fmt.Sprintf("missing=%v mismatch=%q", v.Missing, v.Mismatch)
			}
		}
		if firstFail != "" {
			fmt.Printf("     first Verify failure: %s\n", firstFail)
		}
		fmt.Printf("OK   page 1: %d items, %d pass Verify, status=%d, more_pages=%v\n", len(items), verified, status, !done)
		for i, it := range items {
			if i >= 3 {
				break
			}
			fmt.Printf("     • %q @ %q → %s\n", trunc(it.Title, 50), trunc(it.IssuingEntity, 30), trunc(it.ApplyURL, 70))
		}
		if len(items) == 0 || verified == 0 {
			fmt.Println("\nVERDICT: NOT VERIFIED")
			os.Exit(1)
		}
		fmt.Println("\nVERDICT: VERIFIED — api recipe returns items that pass opportunity.Verify")
		dry.run(ctx, &rec)
		return
	}

	fmt.Printf("\n── 2. activation gate (detail extraction vs live pages) ──\n")
	// Samples come from the recipe's OWN list rule, so the pages validated
	// are exactly the ones the recipe will crawl — not advice/category
	// pages a generic pattern matcher surfaces. Fall back to generic
	// discovery only if the list rule yields nothing.
	sampleURLs, err := recipe.NewExecutor(&rec, fetcher).ListDetailURLs(ctx, src)
	if err != nil || len(sampleURLs) == 0 {
		fmt.Printf("note: list rule yielded no detail URLs (%v); falling back to generic discovery\n", err)
		sampleURLs, err = recipe.DiscoverDetailURLs(ctx, fetcher, *baseURL, *sampleN)
		if err != nil || len(sampleURLs) == 0 {
			sampleURLs = []string{*baseURL}
		}
	}
	if len(sampleURLs) > *sampleN {
		sampleURLs = sampleURLs[:*sampleN]
	}
	checkRobots(ctx, robots, *userAgent, sampleURLs)
	var samples []recipe.SamplePage
	for _, u := range sampleURLs {
		body, status, ferr := fetcher.Get(ctx, u)
		if ferr != nil || status != 200 {
			fmt.Printf("     sample %s: fetch failed (status=%d err=%v)\n", u, status, ferr)
			continue
		}
		samples = append(samples, recipe.SamplePage{URL: u, HTML: string(body)})
	}
	if len(samples) == 0 {
		fmt.Println("FAIL: no fetchable sample pages — cannot verify extraction")
		os.Exit(1)
	}
	rep := recipe.ValidateRecipe(&rec, src, samples, reg)
	for _, s := range rep.PerSample {
		if s.OK {
			fmt.Printf("PASS %s\n", s.URL)
		} else {
			fmt.Printf("FAIL %s — missing %v\n", s.URL, s.Missing)
		}
	}
	fmt.Printf("pass rate %.2f (threshold %.2f, stored gate result at activation: see source_recipes.pass_rate)\n",
		rep.PassRate, *passThreshold)

	fmt.Printf("\n── 3. executor end-to-end (list rule + pagination, page 1) ──\n")
	ex := recipe.NewExecutor(&rec, fetcher)
	items, _, status, _, done, perr := ex.Page(ctx, src, recipe.PageState{})
	if perr != nil {
		fmt.Printf("FAIL: executor page 1: %v (status=%d)\n", perr, status)
		os.Exit(1)
	}
	fmt.Printf("OK   page 1: %d items, status=%d, more_pages=%v\n", len(items), status, !done)
	for i, it := range items {
		if i >= 3 {
			break
		}
		fmt.Printf("     • %q @ %q → %s\n", trunc(it.Title, 50), trunc(it.IssuingEntity, 30), trunc(it.ApplyURL, 70))
	}

	if rep.PassRate < *passThreshold || len(items) == 0 {
		fmt.Println("\nVERDICT: NOT VERIFIED")
		os.Exit(1)
	}
	fmt.Println("\nVERDICT: VERIFIED — recipe extracts required fields from live pages and the list rule yields items")
	dry.run(ctx, &rec)
}

func readInput(path string) ([]byte, error) {
	if path == "-" {
		var b []byte
		buf := make([]byte, 64*1024)
		for {
			n, err := os.Stdin.Read(buf)
			b = append(b, buf[:n]...)
			if err != nil {
				return b, nil
			}
		}
	}
	return os.ReadFile(path)
}

func trunc(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

func fatal(err error, what string) {
	if err != nil {
		fmt.Fprintf(os.Stderr, "recipe-verify: %s: %v\n", what, err)
		os.Exit(1)
	}
}
