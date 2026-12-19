package sourcediscovery

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/pkg/telemetry"
)

// Index is the Common Crawl index both discoveries read (CCIndex).
type Index interface {
	URLSource
	EmployerQuerier
}

// Proposer stores a candidate for review (RepoSink).
type Proposer interface {
	Propose(ctx context.Context, c Candidate) (bool, error)
}

// RunConfig is one scheduled discovery run. Each run does a bounded slice
// of the work, picked at random, so that runs stay short and successive
// runs cover every platform and country domain.
type RunConfig struct {
	Index Index
	Sink  Proposer
	// Known loads the boards and sites already in sources.
	Known func(ctx context.Context) (func(platform, tenant, baseURL string) bool, error)
	ATS   ATSConfig  // Index and Known are set by Run
	Sites SiteConfig // Known is set by Run

	Platforms       []Platform
	PlatformsPerRun int // default 3
	// TLDs (default CountryTLDs) are searched TLDsPerRun at a time (default
	// 3), picked at random, reading PagesPerTLD random index pages each
	// (default 2).
	TLDs        []string
	TLDsPerRun  int
	PagesPerTLD int
	// MaxProposals caps the sources one run proposes (default 25), spread
	// over the countries found; the rest are found again by a later run. It
	// keeps the review queue at a size a person can work through.
	MaxProposals int
	// Employers are curated employer hosts checked on every run.
	Employers []SiteSeed
}

// RunReport is what a run did.
type RunReport struct {
	Started   time.Time        `json:"started"`
	Finished  time.Time        `json:"finished"`
	Platforms []PlatformReport `json:"platforms"`
	TLDs      []string         `json:"tlds"`
	Sites     SiteReport       `json:"sites"`
	// Candidates found and Proposed (new rows), by country (the country
	// with most jobs) and by discovered_by.
	Candidates int            `json:"candidates"`
	Proposed   int            `json:"proposed"`
	ByCountry  map[string]int `json:"by_country"`
	ByMethod   map[string]int `json:"by_discovered_by"`
	Errors     []string       `json:"errors,omitempty"`
}

// Run discovers ATS boards and employer career sites and proposes every
// candidate for review.
func Run(ctx context.Context, cfg RunConfig) (RunReport, error) {
	rep := RunReport{Started: time.Now().UTC(), ByCountry: map[string]int{}, ByMethod: map[string]int{}}
	log := util.Log(ctx)
	if cfg.PlatformsPerRun <= 0 {
		cfg.PlatformsPerRun = 3
	}
	if cfg.TLDsPerRun <= 0 {
		cfg.TLDsPerRun = 3
	}
	if cfg.MaxProposals <= 0 {
		cfg.MaxProposals = 25
	}
	if cfg.PagesPerTLD <= 0 {
		cfg.PagesPerTLD = 2
	}
	if len(cfg.Platforms) == 0 {
		cfg.Platforms = Platforms()
	}
	if len(cfg.TLDs) == 0 {
		cfg.TLDs = CountryTLDs
	}

	known, err := cfg.Known(ctx)
	if err != nil {
		telemetry.RecordDiscoveryRun("failed")
		return rep, fmt.Errorf("source discovery: known sources: %w", err)
	}
	cfg.ATS.Index, cfg.ATS.Known, cfg.Sites.Known = cfg.Index, known, known

	var cands []Candidate
	for _, p := range pick(cfg.Platforms, cfg.PlatformsPerRun) {
		cs, prep, err := DiscoverATS(ctx, cfg.ATS, p)
		rep.Platforms = append(rep.Platforms, prep)
		if ctx.Err() != nil {
			return finish(ctx, rep, ctx.Err())
		}
		if err != nil {
			rep.Errors = append(rep.Errors, err.Error())
		}
		cands = append(cands, cs...)
	}

	rep.TLDs = pick(cfg.TLDs, cfg.TLDsPerRun)
	seeds := slices.Clone(cfg.Employers)
	indexID, err := cfg.Index.IndexID(ctx)
	if err == nil {
		found, qerr := EmployerHosts(ctx, cfg.Index, indexID, rep.TLDs, cfg.PagesPerTLD)
		if qerr != nil {
			rep.Errors = append(rep.Errors, qerr.Error())
		}
		seeds = append(seeds, found...)
	} else {
		rep.Errors = append(rep.Errors, err.Error())
	}
	if ctx.Err() != nil {
		return finish(ctx, rep, ctx.Err())
	}
	sc, srep, err := DiscoverSites(ctx, cfg.Sites, seeds)
	rep.Sites = srep
	if err != nil && ctx.Err() == nil {
		rep.Errors = append(rep.Errors, err.Error())
	}
	cands = append(cands, sc...)
	spreadCountries(cands)

	for _, c := range cands {
		if ctx.Err() != nil {
			break
		}
		rep.Candidates++
		rep.ByCountry[c.country()]++
		rep.ByMethod[c.DiscoveredBy()]++
		if rep.Proposed >= cfg.MaxProposals {
			continue // over the cap: a later run finds it again
		}
		ok, err := cfg.Sink.Propose(ctx, c)
		if err != nil {
			rep.Errors = append(rep.Errors, err.Error())
			continue
		}
		if ok {
			rep.Proposed++
		}
	}
	log.WithField("report", rep).Info("source discovery: run finished")
	return finish(ctx, rep, ctx.Err())
}

func finish(_ context.Context, rep RunReport, err error) (RunReport, error) {
	rep.Finished = time.Now().UTC()
	switch {
	case err != nil:
		telemetry.RecordDiscoveryRun("failed")
	case len(rep.Errors) > 0:
		telemetry.RecordDiscoveryRun("partial")
	default:
		telemetry.RecordDiscoveryRun("ok")
	}
	return rep, err
}

// pick returns n items chosen at random (all of them when n covers the list).
func pick[T any](items []T, n int) []T {
	if n >= len(items) {
		return slices.Clone(items)
	}
	out := slices.Clone(items)
	rand.Shuffle(len(out), func(i, j int) { out[i], out[j] = out[j], out[i] })
	return out[:n]
}

// LoadEmployers reads curated employer hosts: a JSON array of
// {"host": "...", "name": "..."}. A missing file is no employers.
func LoadEmployers(path string) ([]SiteSeed, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("employers %s: %w", path, err)
	}
	var rows []struct {
		Host string `json:"host"`
	}
	if err := json.Unmarshal(b, &rows); err != nil {
		return nil, fmt.Errorf("employers %s: %w", path, err)
	}
	out := make([]SiteSeed, 0, len(rows))
	for _, r := range rows {
		h := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(r.Host)), "www.")
		if h != "" {
			out = append(out, SiteSeed{Host: h, FoundVia: "curated"})
		}
	}
	return out, nil
}
