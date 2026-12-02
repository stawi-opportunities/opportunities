// destination-probe measures destination enrichment on a sample of live
// listings, read-only: it reads listings from the public jobs API, resolves
// and reads each one's destination with the production code path
// (pkg/destination, the crawler's user agent, robots.txt, per-host spacing)
// and reports how many reach a destination, why the rest do not, and how
// often the destination's description is better than the listing's. It
// writes nothing anywhere.
//
// Usage:
//
//	go run ./cmd/destination-probe -n 300 [-per-board 40] [-api https://api.stawi.org/opportunities] \
//	    [-ua "opportunities-bot/2.0 (+https://stawicv.com)"] [-concurrency 6] [-out report.json]
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/pkg/connectors/httpx"
	"github.com/stawi-opportunities/opportunities/pkg/destination"
	"github.com/stawi-opportunities/opportunities/pkg/jobqueue"
)

type apiListing struct {
	Title       string `json:"title"`
	Company     string `json:"company"`
	ApplyURL    string `json:"apply_url"`
	Description string `json:"description"`
	Slug        string `json:"slug"`
}

type sample struct {
	Board       string `json:"board"`
	Slug        string `json:"slug"`
	Outcome     string `json:"outcome"`
	Reason      string `json:"reason"`
	Method      string `json:"method,omitempty"`
	Destination string `json:"destination,omitempty"`
	ApplyURL    string `json:"apply_url,omitempty"`
	ListingLen  int    `json:"listing_chars"`
	DestLen     int    `json:"destination_chars"`
	Improved    bool   `json:"improved"`
	Deadline    bool   `json:"deadline"`
	Salary      bool   `json:"salary"`
	Location    bool   `json:"location"`
}

func main() {
	n := flag.Int("n", 300, "listings to sample")
	perBoard := flag.Int("per-board", 40, "at most this many listings per board host")
	api := flag.String("api", "https://api.stawi.org/opportunities", "public jobs API base")
	ua := flag.String("ua", "opportunities-bot/2.0 (+https://stawicv.com)", "crawler user agent")
	conc := flag.Int("concurrency", 6, "listings probed at once")
	interval := flag.Duration("host-interval", 2*time.Second, "spacing between requests to one host")
	out := flag.String("out", "", "write per-listing results as JSON here")
	flag.Parse()
	ctx := context.Background()
	log := util.Log(ctx)

	listings, err := loadListings(ctx, *api, *ua, *n, *perBoard)
	if err != nil {
		log.WithError(err).Fatal("load listings")
	}
	fetcher := destination.NewFetcher(httpx.NewPublicNoRedirectClient(15*time.Second), httpx.NewHostLimiter(*interval),
		destination.FetchConfig{UserAgent: *ua, RobotsDoer: httpx.NewPublicClient(15 * time.Second)})
	enricher := destination.NewEnricher(fetcher, nil, nil, destination.EnricherConfig{})

	results := make([]sample, len(listings))
	sem := make(chan struct{}, max(*conc, 1))
	var wg sync.WaitGroup
	for i, l := range listings {
		wg.Go(func() {
			sem <- struct{}{}
			defer func() { <-sem }()
			results[i] = probe(ctx, enricher, l)
		})
	}
	wg.Wait()
	report(results)
	if *out != "" {
		b, _ := json.MarshalIndent(results, "", "  ")
		if err := os.WriteFile(*out, b, 0o600); err != nil {
			log.WithError(err).Fatal("write report")
		}
	}
}

func probe(ctx context.Context, e *destination.Enricher, l apiListing) sample {
	board := destination.RegistrableDomain(l.ApplyURL)
	s := sample{Board: board, Slug: l.Slug}
	res, err := e.Enrich(ctx, destination.Listing{
		Title: l.Title, Company: l.Company, ListingURLs: []string{l.ApplyURL}, Description: l.Description,
		Prior: destination.Prior{ClosedSightings: 1}, // report a closed sighting as closed
	})
	if err != nil {
		s.Outcome, s.Reason = "error", err.Error()
		return s
	}
	s.Outcome, s.Reason, s.Destination, s.ApplyURL = res.Outcome, res.Reason, res.DestinationURL, res.ApplyURL
	s.ListingLen = len([]rune(strings.Join(strings.Fields(l.Description), " ")))
	if p := res.Posting; p != nil {
		s.Method = p.Method
		s.DestLen = len([]rune(p.DescriptionText()))
		s.Deadline = p.Deadline != nil
		s.Salary = p.SalaryMin > 0 || p.SalaryMax > 0
		s.Location = p.Country != "" || p.City != ""
		listingHeld := s.ListingLen < jobqueue.MinPeelRunes
		s.Improved = res.Outcome == destination.OutcomeMerged && s.DestLen >= jobqueue.MinPeelRunes &&
			(listingHeld || float64(s.DestLen) >= 1.1*float64(s.ListingLen))
	}
	return s
}

func loadListings(ctx context.Context, api, ua string, n, perBoard int) ([]apiListing, error) {
	client := httpx.NewPublicClient(30 * time.Second)
	var out []apiListing
	count := map[string]int{}
	cursor := ""
	for pages := 0; len(out) < n && pages < 80; pages++ {
		u := strings.TrimRight(api, "/") + "/api/search?limit=50"
		if cursor != "" {
			u += "&cursor=" + url.QueryEscape(cursor)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", ua)
		resp, err := client.Do(req)
		if err != nil {
			return nil, err
		}
		var page struct {
			Results    []apiListing `json:"results"`
			CursorNext string       `json:"cursor_next"`
			HasMore    bool         `json:"has_more"`
		}
		err = json.NewDecoder(resp.Body).Decode(&page)
		_ = resp.Body.Close()
		if err != nil {
			return nil, fmt.Errorf("decode search page: %w", err)
		}
		for _, l := range page.Results {
			h := destination.RegistrableDomain(l.ApplyURL)
			if count[h] >= perBoard || len(out) >= n {
				continue
			}
			count[h]++
			out = append(out, l)
		}
		if !page.HasMore || page.CursorNext == "" {
			break
		}
		cursor = page.CursorNext
	}
	return out, nil
}

func report(rs []sample) {
	total := len(rs)
	outcomes, reasons, methods, boards := map[string]int{}, map[string]int{}, map[string]int{}, map[string]map[string]int{}
	reached, improved, deadline, salary, location := 0, 0, 0, 0, 0
	for _, r := range rs {
		outcomes[r.Outcome]++
		reasons[r.Outcome+":"+r.Reason]++
		if boards[r.Board] == nil {
			boards[r.Board] = map[string]int{}
		}
		boards[r.Board][r.Outcome]++
		if r.Destination != "" {
			reached++
		}
		if r.Outcome == destination.OutcomeMerged {
			methods[r.Method]++
			if r.Deadline {
				deadline++
			}
			if r.Salary {
				salary++
			}
			if r.Location {
				location++
			}
		}
		if r.Improved {
			improved++
		}
	}
	pct := func(a int) string { return fmt.Sprintf("%d (%.1f%%)", a, 100*float64(a)/float64(max(total, 1))) }
	fmt.Printf("listings probed:           %d\n", total)
	fmt.Printf("reached a destination:     %s\n", pct(reached))
	fmt.Printf("merged (same job):         %s\n", pct(outcomes[destination.OutcomeMerged]))
	fmt.Printf("description improved:      %s\n", pct(improved))
	fmt.Printf("merged with deadline:      %d, salary: %d, location: %d\n", deadline, salary, location)
	fmt.Println("\noutcomes:")
	printCounts(outcomes)
	fmt.Println("\noutcome:reason:")
	printCounts(reasons)
	fmt.Println("\nmerge methods:")
	printCounts(methods)
	fmt.Println("\nper board:")
	names := make([]string, 0, len(boards))
	for b := range boards {
		names = append(names, b)
	}
	sort.Strings(names)
	for _, b := range names {
		fmt.Printf("  %-26s %v\n", b, boards[b])
	}
}

func printCounts(m map[string]int) {
	type kv struct {
		k string
		v int
	}
	var kvs []kv
	for k, v := range m {
		kvs = append(kvs, kv{k, v})
	}
	sort.Slice(kvs, func(i, j int) bool { return kvs[i].v > kvs[j].v })
	for _, e := range kvs {
		fmt.Printf("  %-44s %d\n", e.k, e.v)
	}
}
