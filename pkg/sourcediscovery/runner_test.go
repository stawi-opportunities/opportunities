package sourcediscovery

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// runIndex is a fake index for a whole run.
type runIndex struct {
	fakeIndex
	q fakeQuerier
}

func (r *runIndex) Query(ctx context.Context, pattern string, opts QueryOpts) ([]string, error) {
	return r.q.Query(ctx, pattern, opts)
}

type recordingSink struct {
	got []Candidate
	new map[string]bool
}

func (s *recordingSink) Propose(_ context.Context, c Candidate) (bool, error) {
	s.got = append(s.got, c)
	if s.new == nil {
		s.new = map[string]bool{}
	}
	if s.new[c.Proposal.BaseURL] {
		return false, nil
	}
	s.new[c.Proposal.BaseURL] = true
	return true, nil
}

func TestRunProposesBoardsAndSites(t *testing.T) {
	bs := &boardServer{robots: "User-agent: *\nDisallow:\n", boards: map[string]string{"nigeria": nigeriaBoard}}
	boardRewrite := bs.start(t)
	siteRewrite, _ := siteServer(t, "User-agent: *\nDisallow:\n", map[string]site{
		"acme.co.ke": employerSite("acme.co.ke", map[string]string{
			"/jobs/a": jobPage("Cook", "KE", ""), "/jobs/b": jobPage("Guard", "KE", ""),
		}, benignTerms),
	})
	idx := &runIndex{
		fakeIndex: fakeIndex{urls: map[string][]string{"*.breezy.hr": {"https://nigeria.breezy.hr/"}}},
		q:         fakeQuerier{urls: map[string][]string{"*.ke": {"https://acme.co.ke/careers"}}},
	}
	sink := &recordingSink{}
	rep, err := Run(context.Background(), RunConfig{
		Index: idx,
		Sink:  sink,
		Known: func(context.Context) (func(string, string, string) bool, error) {
			return func(string, string, string) bool { return false }, nil
		},
		ATS:       ATSConfig{Fetcher: testFetcher(), Rewrite: boardRewrite},
		Sites:     SiteConfig{Fetcher: testFetcher(), Rewrite: siteRewrite},
		Platforms: []Platform{platform(t, "breezy")},
		TLDs:      []string{"ke"},
	})
	require.NoError(t, err)
	require.Equal(t, 2, rep.Candidates)
	require.Equal(t, 2, rep.Proposed)
	require.Equal(t, map[string]int{"KE": 1, "NG": 1}, rep.ByCountry)
	require.Equal(t, map[string]int{"ats:breezy": 1, "sitemap_jsonld": 1}, rep.ByMethod)
	require.Equal(t, []string{"ke"}, rep.TLDs)
	require.Len(t, sink.got, 2)
	require.Equal(t, "nigeria", sink.got[0].Tenant, "most jobs first")
	require.False(t, rep.Finished.Before(rep.Started))
}

// A capped run takes a board of every country before a second one of any.
func TestCandidatesAreSpreadOverCountries(t *testing.T) {
	cand := func(tenant, country string, jobs int) Candidate {
		return Candidate{Tenant: tenant, Proposal: Proposal{BaseURL: "https://" + tenant},
			Sample: Sample{Jobs: jobs, Located: jobs, Countries: map[string]int{country: jobs}}}
	}
	cs := []Candidate{cand("us1", "US", 90), cand("us2", "US", 80), cand("us3", "US", 70), cand("ke1", "KE", 3), cand("in1", "IN", 5)}
	spreadCountries(cs)
	var got []string
	for _, c := range cs {
		got = append(got, c.Tenant)
	}
	require.Equal(t, []string{"us1", "in1", "ke1", "us2", "us3"}, got)
}

func TestRunStopsProposingAtTheCap(t *testing.T) {
	boards, urls := map[string]string{}, []string{}
	for _, tn := range []string{"a1", "a2", "a3", "a4"} {
		boards[tn] = kenyaBoard
		urls = append(urls, "https://"+tn+".breezy.hr/")
	}
	bs := &boardServer{robots: "User-agent: *\nDisallow:\n", boards: boards}
	sink := &recordingSink{}
	rep, err := Run(context.Background(), RunConfig{
		Index: &runIndex{fakeIndex: fakeIndex{urls: map[string][]string{"*.breezy.hr": urls}}},
		Sink:  sink,
		Known: func(context.Context) (func(string, string, string) bool, error) {
			return func(string, string, string) bool { return false }, nil
		},
		ATS:          ATSConfig{Fetcher: testFetcher(), Rewrite: bs.start(t)},
		Sites:        SiteConfig{Fetcher: testFetcher()},
		Platforms:    []Platform{platform(t, "breezy")},
		TLDs:         []string{"de"},
		MaxProposals: 2,
	})
	require.NoError(t, err)
	require.Equal(t, 4, rep.Candidates)
	require.Equal(t, 2, rep.Proposed)
	require.Len(t, sink.got, 2)
}

func TestRunFailsWithoutTheKnownSources(t *testing.T) {
	_, err := Run(context.Background(), RunConfig{
		Index: &runIndex{},
		Sink:  &recordingSink{},
		Known: func(context.Context) (func(string, string, string) bool, error) { return nil, errors.New("db down") },
	})
	require.ErrorContains(t, err, "db down")
}

func TestPickIsBounded(t *testing.T) {
	items := []int{1, 2, 3, 4, 5}
	require.Len(t, pick(items, 2), 2)
	require.ElementsMatch(t, items, pick(items, 9))
}

func TestLoadEmployers(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "employers.json")
	require.NoError(t, os.WriteFile(p, []byte(`[{"host":"WWW.Acme.co.ke","name":"Acme"},{"host":" "}]`), 0o600))
	seeds, err := LoadEmployers(p)
	require.NoError(t, err)
	require.Equal(t, []SiteSeed{{Host: "acme.co.ke", FoundVia: "curated"}}, seeds)

	seeds, err = LoadEmployers(filepath.Join(dir, "missing.json"))
	require.NoError(t, err)
	require.Empty(t, seeds)

	require.NoError(t, os.WriteFile(p, []byte(`{`), 0o600))
	_, err = LoadEmployers(p)
	require.Error(t, err)

	// The bundled list parses.
	seeds, err = LoadEmployers("../../definitions/discovery/employers.json")
	require.NoError(t, err)
	require.NotEmpty(t, seeds)
}

// The curated employer list names each host once, as a bare lower-case
// host, and no job board or ATS (curated hosts skip the board filter).
func TestCuratedEmployersAreDistinctCrawlableHosts(t *testing.T) {
	raw, err := os.ReadFile("../../definitions/discovery/employers.json")
	require.NoError(t, err)
	var rows []struct {
		Host, Name, Country string
	}
	require.NoError(t, json.Unmarshal(raw, &rows))
	seen := map[string]bool{}
	for _, r := range rows {
		require.NotEmptyf(t, r.Name, "%s: name", r.Host)
		require.Lenf(t, r.Country, 2, "%s: ISO-2 country", r.Host)
		require.Equalf(t, strings.ToLower(strings.TrimSpace(r.Host)), r.Host, "%s: bare lower-case host", r.Host)
		require.NotContainsf(t, r.Host, "/", "%s: a host, not a URL", r.Host)
		require.Falsef(t, strings.HasPrefix(r.Host, "www."), "%s: without www.", r.Host)
		require.Falsef(t, seen[r.Host], "%s listed twice", r.Host)
		require.Falsef(t, isBoardHost(r.Host), "%s: a job board or ATS, not an employer", r.Host)
		seen[r.Host] = true
	}
}
