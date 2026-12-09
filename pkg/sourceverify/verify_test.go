package sourceverify

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/lib/pq"

	"github.com/stawi-opportunities/opportunities/pkg/connectors"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/opportunity"

	"github.com/stawi-opportunities/opportunities/pkg/crawlpolicy"
)

// stubHTTP returns a fixed response for every request.
type stubHTTP struct {
	status int
	body   string
	err    error
	last   *http.Request
}

func (s *stubHTTP) Do(req *http.Request) (*http.Response, error) {
	s.last = req
	if s.err != nil {
		return nil, s.err
	}
	return &http.Response{
		StatusCode: s.status,
		Body:       io.NopCloser(strings.NewReader(s.body)),
		Header:     make(http.Header),
		Request:    req,
	}, nil
}

// optedOut is an opt-out list holding example.org and its subdomains.
var optedOut = crawlpolicy.StaticOptOuts(crawlpolicy.NewOptOutList([]crawlpolicy.OptOutRule{
	{Kind: crawlpolicy.OptOutDomain, Value: "example.org"},
}))

// stubConnector + stubIterator implement connectors.Connector for tests.
type stubConnector struct {
	t     domain.SourceType
	items []domain.ExternalOpportunity
	err   error
}

func (s *stubConnector) Type() domain.SourceType { return s.t }
func (s *stubConnector) Crawl(_ context.Context, _ domain.Source) connectors.CrawlIterator {
	return connectors.NewSinglePageIterator(s.items, []byte("{}"), 200, s.err)
}

// minimalRegistry returns a registry preloaded with a "job" kind. The
// kind is intentionally minimal so verify_test doesn't need a full YAML
// fixture — it only needs to satisfy Lookup + Verify.
func minimalRegistry(t *testing.T) *opportunity.Registry {
	t.Helper()
	yaml := `
kind: job
display_name: Job
issuing_entity_label: Company
url_prefix: jobs
universal_required: [title]
kind_required: []
kind_optional: []
extraction_prompt: ""
`
	dir := t.TempDir()
	if err := os.WriteFile(dir+"/job.yaml", []byte(yaml), 0o600); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	reg, err := opportunity.LoadFromDir(dir)
	if err != nil {
		t.Fatalf("load registry: %v", err)
	}
	return reg
}

func TestVerifier_Run(t *testing.T) {
	reg := minimalRegistry(t)
	connReg := connectors.NewRegistry()
	connReg.Register(&stubConnector{
		t: domain.SourceGenericHTML,
		items: []domain.ExternalOpportunity{
			{Title: "Senior Engineer", Kind: "job"},
		},
	})

	tests := []struct {
		name         string
		src          domain.Source
		http         *stubHTTP
		optOuts      crawlpolicy.OptOuts
		connectors   *connectors.Registry
		registry     *opportunity.Registry
		wantPass     bool
		wantURLValid bool
		wantBlock    bool
	}{
		{
			name: "happy path",
			src: domain.Source{
				BaseModel: domain.BaseModel{ID: "s1"},
				Type:      domain.SourceGenericHTML,
				BaseURL:   "https://example.com/jobs",
				Kinds:     pq.StringArray{"job"},
			},
			http:         &stubHTTP{status: 200, body: "ok"},
			optOuts:      optedOut,
			connectors:   connReg,
			registry:     reg,
			wantPass:     true,
			wantURLValid: true,
			wantBlock:    true, // BlocklistClean true
		},
		{
			name: "blocked domain",
			src: domain.Source{
				BaseModel: domain.BaseModel{ID: "s2"},
				Type:      domain.SourceGenericHTML,
				BaseURL:   "https://www.google.com/jobs",
				Kinds:     pq.StringArray{"job"},
			},
			http:         &stubHTTP{status: 200, body: "ok"},
			optOuts:      optedOut,
			connectors:   connReg,
			registry:     reg,
			wantPass:     false,
			wantURLValid: true,
			wantBlock:    false,
		},
		{
			name: "unknown kind",
			src: domain.Source{
				BaseModel: domain.BaseModel{ID: "s3"},
				Type:      domain.SourceGenericHTML,
				BaseURL:   "https://example.com/grants",
				Kinds:     pq.StringArray{"funding"}, // not in our minimal registry
			},
			http:         &stubHTTP{status: 200, body: "ok"},
			optOuts:      optedOut,
			connectors:   connReg,
			registry:     reg,
			wantPass:     false,
			wantURLValid: true,
			wantBlock:    true,
		},
		{
			name: "unreachable url",
			src: domain.Source{
				BaseModel: domain.BaseModel{ID: "s4"},
				Type:      domain.SourceGenericHTML,
				BaseURL:   "https://example.com",
				Kinds:     pq.StringArray{"job"},
			},
			http:         &stubHTTP{err: errors.New("dial tcp: connection refused")},
			optOuts:      optedOut,
			connectors:   connReg,
			registry:     reg,
			wantPass:     false,
			wantURLValid: true,
			wantBlock:    true,
		},
		{
			name: "site on the opt-out list",
			src: domain.Source{
				BaseModel: domain.BaseModel{ID: "s5"},
				Type:      domain.SourceGenericHTML,
				BaseURL:   "https://careers.example.org/jobs",
				Kinds:     pq.StringArray{"job"},
			},
			http:         &stubHTTP{status: 200, body: "ok"},
			optOuts:      optedOut,
			connectors:   connReg,
			registry:     reg,
			wantPass:     false,
			wantURLValid: true,
			wantBlock:    true,
		},
		{
			name: "invalid base url",
			src: domain.Source{
				BaseModel: domain.BaseModel{ID: "s6"},
				Type:      domain.SourceGenericHTML,
				BaseURL:   "ftp://nope/",
				Kinds:     pq.StringArray{"job"},
			},
			http:         &stubHTTP{status: 200, body: "ok"},
			optOuts:      optedOut,
			connectors:   connReg,
			registry:     reg,
			wantPass:     false,
			wantURLValid: false,
			wantBlock:    false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			v := NewVerifier(Config{
				HTTP:       tc.http,
				Connectors: tc.connectors,
				Registry:   tc.registry,
				OptOuts:    tc.optOuts,
			})
			rep := v.Run(context.Background(), &tc.src)
			if rep == nil {
				t.Fatalf("nil report")
			}
			if rep.OverallPass != tc.wantPass {
				j, _ := json.MarshalIndent(rep, "", "  ")
				t.Errorf("OverallPass=%v want %v\nreport:\n%s", rep.OverallPass, tc.wantPass, j)
			}
			if rep.URLValid != tc.wantURLValid {
				t.Errorf("URLValid=%v want %v", rep.URLValid, tc.wantURLValid)
			}
			if rep.BlocklistClean != tc.wantBlock {
				t.Errorf("BlocklistClean=%v want %v", rep.BlocklistClean, tc.wantBlock)
			}
			if rep.CompletedAt == nil {
				t.Errorf("CompletedAt is nil; verifier should always finalize")
			}
		})
	}
}

func TestVerifier_SampleExtraction(t *testing.T) {
	reg := minimalRegistry(t)
	connReg := connectors.NewRegistry()
	connReg.Register(&stubConnector{
		t: domain.SourceGenericHTML,
		items: []domain.ExternalOpportunity{
			{Title: "Hello", Kind: "job"},
		},
	})

	v := NewVerifier(Config{
		HTTP:       &stubHTTP{status: 200, body: "ok"},
		Connectors: connReg,
		Registry:   reg,
		OptOuts:    optedOut,
	})
	src := &domain.Source{
		BaseModel: domain.BaseModel{ID: "s"},
		Type:      domain.SourceGenericHTML,
		BaseURL:   "https://example.com/jobs",
		Kinds:     pq.StringArray{"job"},
	}
	rep := v.Run(context.Background(), src)
	if !rep.SampleExtracted {
		t.Errorf("expected SampleExtracted=true")
	}
	if rep.SampleTitle != "Hello" {
		t.Errorf("SampleTitle=%q want %q", rep.SampleTitle, "Hello")
	}
}

func TestIsBlockedHost(t *testing.T) {
	tests := []struct {
		host string
		want bool
	}{
		{"google.com", true},
		{"www.facebook.com", true},
		{"linkedin.com", false},
		{"www.linkedin.com", false},
		{"example.com", false},
		{"jobs.stawi.org", true},
		{"opportunities.stawi.org", true},
		{"stawicv.com", true},
		{"www.stawicv.com", true},
		{"notstawicv.com", false},
		{"sub.pages.dev", true},
	}
	for _, tc := range tests {
		if got := IsBlockedHost(tc.host); got != tc.want {
			t.Errorf("IsBlockedHost(%q)=%v want %v", tc.host, got, tc.want)
		}
	}
}

// Boards whose terms once kept them out are not blocked hosts any more:
// terms do not gate crawling (owner's decision, 2026-12-09); a site that
// asks us to stop goes on the opt-out list instead.
func TestIsBlockedHostDoesNotCoverFormerTermsBoards(t *testing.T) {
	for _, host := range []string{"www.jobberman.com", "jobberman.com.gh", "www.brightermonday.co.ke",
		"www.linkedin.com", "www.indeed.com", "careers.un.org", "www.myjobmag.co.ke"} {
		if IsBlockedHost(host) {
			t.Errorf("IsBlockedHost(%q) = true, want false", host)
		}
	}
}

// A robots.txt that disallows everything does not fail verification; a
// site on the opt-out list does, before any request.
func TestVerifier_RobotsDoNotGateOptOutDoes(t *testing.T) {
	reg := minimalRegistry(t)
	h := &stubHTTP{status: 200, body: "User-agent: *\nDisallow: /"}
	v := NewVerifier(Config{HTTP: h, Registry: reg, OptOuts: optedOut})
	rep := v.Run(context.Background(), &domain.Source{Type: domain.SourceGenericHTML, BaseURL: "https://example.com/jobs", Kinds: pq.StringArray{"job"}})
	if !rep.OptOutClear || !rep.Reachable {
		t.Fatalf("opt_out_clear=%v reachable=%v errors=%v", rep.OptOutClear, rep.Reachable, rep.Errors)
	}
	rep = v.Run(context.Background(), &domain.Source{Type: domain.SourceGenericHTML, BaseURL: "https://example.org/jobs", Kinds: pq.StringArray{"job"}})
	if rep.OptOutClear || rep.Reachable || rep.OverallPass {
		t.Fatalf("an opted-out site must fail before any probe: %+v", rep)
	}
}
