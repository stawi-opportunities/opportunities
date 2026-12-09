package destination

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
)

const boardURL = "https://www.board.example/job/senior-backend-engineer"

func listing() Listing {
	return Listing{CanonicalID: "c1", Title: "Senior Backend Engineer", Company: "Acme Payments",
		ListingURLs: []string{boardURL}, Description: "<p>Short board teaser.</p>"}
}

// boardTo serves the board listing page whose apply redirector leads to
// target.
func boardTo(d *routedDoer, target string) {
	d.handle("www.board.example", site{
		"/job/senior-backend-engineer": page(`<html><body><h1>Senior Backend Engineer</h1>
			<a class="apply-button" href="/apply-now/1">Apply on the employer's site</a></body></html>`),
		"/apply-now/1": redirect(http.StatusFound, target),
	})
}

func newTestEnricher(d HTTPDoer, llm LLMExtractor, cfg EnricherConfig) *Enricher {
	return NewEnricher(testFetcher(d), llm, nil, cfg)
}

func TestEnrich_MergesStructuredDestination(t *testing.T) {
	d := newRoutedDoer()
	boardTo(d, "https://careers.acme-pay.example/jobs/42?utm_source=board")
	d.handle("careers.acme-pay.example", site{"/jobs/42": page(fixture(t, "dest_jsonld.html"))})

	res, err := newTestEnricher(d, nil, EnricherConfig{}).Enrich(context.Background(), listing())

	require.NoError(t, err)
	require.Equal(t, OutcomeMerged, res.Outcome)
	require.Equal(t, MethodJSONLD, res.Method())
	require.Equal(t, "https://careers.acme-pay.example/jobs/42?utm_source=board", res.DestinationURL)
	require.Equal(t, "https://careers.acme-pay.example/jobs/42", res.ApplyURL, "the posting's own URL, tracking stripped")
	require.Equal(t, "KE", res.Posting.Country)
}

func TestEnrich_ReadsEveryATSThroughItsAPI(t *testing.T) {
	cases := []struct {
		name, page, apiHost, apiPath, fixture, method string
	}{
		{"greenhouse", "https://job-boards.greenhouse.io/acmepay/jobs/4012345", "boards-api.greenhouse.io", "/v1/boards/acmepay/jobs/4012345", "greenhouse.json", "ats:greenhouse"},
		{"lever", "https://jobs.lever.co/acmepay/7f1c", "api.lever.co", "/v0/postings/acmepay/7f1c", "lever.json", "ats:lever"},
		{"workable", "https://apply.workable.com/acmepay/j/AB12/", "apply.workable.com", "/api/v2/accounts/acmepay/jobs/AB12", "workable.json", "ats:workable"},
		{"smartrecruiters", "https://jobs.smartrecruiters.com/AcmePayments/744000012345-senior-backend-engineer", "api.smartrecruiters.com", "/v1/companies/AcmePayments/postings/744000012345", "smartrecruiters.json", "ats:smartrecruiters"},
		{"ashby", "https://jobs.ashbyhq.com/acmepay/80de9204-db5f-4ed9-95f6-014d33994a75", "api.ashbyhq.com", "/posting-api/job-board/acmepay", "ashby.json", "ats:ashby"},
		{"bamboohr", "https://acmepay.bamboohr.com/careers/57", "acmepay.bamboohr.com", "/careers/57/detail", "bamboohr.json", "ats:bamboohr"},
		{"recruitee", "https://acmepay.recruitee.com/o/senior-backend-engineer", "acmepay.recruitee.com", "/api/offers/senior-backend-engineer", "recruitee.json", "ats:recruitee"},
		{"personio", "https://acmepay.jobs.personio.de/job/1234567", "acmepay.jobs.personio.de", "/xml", "personio.xml", "ats:personio"},
		{"workday", "https://acme.wd3.myworkdayjobs.com/en-US/External/job/Nairobi/Senior-Backend-Engineer_R-1234", "acme.wd3.myworkdayjobs.com", "/wday/cxs/acme/External/job/Nairobi/Senior-Backend-Engineer_R-1234", "workday.json", "ats:workday"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := newRoutedDoer()
			boardTo(d, tc.page)
			u := mustURL(t, tc.page)
			// The posting page itself is a JavaScript shell: the API is what
			// is read.
			pageSite := site{u.Path: page(fixture(t, "js_shell.html"))}
			if u.Host == tc.apiHost {
				pageSite[tc.apiPath] = jsonBody(fixture(t, tc.fixture))
				d.handle(u.Host, pageSite)
			} else {
				d.handle(u.Host, pageSite)
				d.handle(tc.apiHost, site{tc.apiPath: jsonBody(fixture(t, tc.fixture))})
			}
			res, err := newTestEnricher(d, nil, EnricherConfig{}).Enrich(context.Background(), listing())
			require.NoError(t, err)
			require.Equal(t, OutcomeMerged, res.Outcome, "reason %s", res.Reason)
			require.Equal(t, tc.method, res.Method())
		})
	}
}

func TestEnrich_TeamtailorPageJSONLD(t *testing.T) {
	d := newRoutedDoer()
	boardTo(d, "https://acmepay.teamtailor.com/jobs/123-senior-backend-engineer")
	d.handle("acmepay.teamtailor.com", site{"/jobs/123-senior-backend-engineer": page(fixture(t, "teamtailor.html"))})
	res, err := newTestEnricher(d, nil, EnricherConfig{}).Enrich(context.Background(), listing())
	require.NoError(t, err)
	require.Equal(t, OutcomeMerged, res.Outcome)
	require.Equal(t, MethodJSONLD, res.Method())
}

func TestEnrich_StopsWithoutMerging(t *testing.T) {
	cases := []struct {
		name    string
		setup   func(t *testing.T, d *routedDoer)
		prior   Prior
		outcome string
		reason  string
	}{
		{name: "cloudflare challenge at the destination", outcome: OutcomeTrap, reason: TrapChallenge,
			setup: func(t *testing.T, d *routedDoer) {
				boardTo(d, "https://careers.acme-pay.example/jobs/42")
				d.handle("careers.acme-pay.example", site{"/jobs/42": status(403, fixture(t, "challenge_cloudflare.html"))})
			}},
		{name: "login wall at the destination", outcome: OutcomeTrap, reason: TrapLogin,
			setup: func(t *testing.T, d *routedDoer) {
				boardTo(d, "https://careers.acme-pay.example/jobs/42")
				d.handle("careers.acme-pay.example", site{"/jobs/42": page(fixture(t, "login.html"))})
			}},
		{name: "javascript shell with no API", outcome: OutcomeTrap, reason: TrapJSRequired,
			setup: func(t *testing.T, d *routedDoer) {
				boardTo(d, "https://careers.acme-pay.example/jobs/42")
				d.handle("careers.acme-pay.example", site{"/jobs/42": page(fixture(t, "js_shell.html"))})
			}},
		{name: "redirect loop off the board", outcome: OutcomeTrap, reason: TrapRedirectLoop,
			setup: func(t *testing.T, d *routedDoer) {
				boardTo(d, "https://a.example/1")
				d.handle("a.example", site{"/1": redirect(302, "https://b.example/2")})
				d.handle("b.example", site{"/2": redirect(302, "https://a.example/1")})
			}},
		{name: "destination is another job", outcome: OutcomeMismatch, reason: "title",
			setup: func(t *testing.T, d *routedDoer) {
				boardTo(d, "https://careers.acme-pay.example/jobs/43")
				d.handle("careers.acme-pay.example", site{"/jobs/43": page(fixture(t, "dest_other_job.html"))})
			}},
		{name: "board needs a login to apply", outcome: OutcomeNoDestination, reason: "board_login",
			setup: func(t *testing.T, d *routedDoer) {
				d.handle("www.board.example", site{"/job/senior-backend-engineer": page(fixture(t, "board_login.html"))})
			}},
		{name: "board challenge page", outcome: OutcomeTrap, reason: "board_" + TrapChallenge,
			setup: func(t *testing.T, d *routedDoer) {
				d.handle("www.board.example", site{"/job/senior-backend-engineer": page(fixture(t, "challenge_cloudflare.html"))})
			}},
		{name: "board link leads back to the board", outcome: OutcomeNoDestination, reason: "none",
			setup: func(t *testing.T, d *routedDoer) {
				boardTo(d, "https://www.board.example/job/senior-backend-engineer/form")
				d.handle("www.board.example", site{
					"/job/senior-backend-engineer":      page(`<a href="/apply-now/1">Apply now</a>`),
					"/apply-now/1":                      redirect(302, "/job/senior-backend-engineer/form"),
					"/job/senior-backend-engineer/form": page("form"),
				})
			}},
		{name: "destination host rate-limits us", outcome: OutcomeRateLimited, reason: "http_429",
			setup: func(t *testing.T, d *routedDoer) {
				boardTo(d, "https://careers.acme-pay.example/jobs/42")
				d.handle("careers.acme-pay.example", site{"/jobs/42": status(429, "slow down")})
			}},
		{name: "destination host refuses us", outcome: OutcomeBlocked, reason: "http_403",
			setup: func(t *testing.T, d *routedDoer) {
				boardTo(d, "https://careers.acme-pay.example/jobs/42")
				d.handle("careers.acme-pay.example", site{"/jobs/42": status(403, "go away")})
			}},
		{name: "destination on a site on the opt-out list", outcome: OutcomeBlocked, reason: "opted_out",
			setup: func(t *testing.T, d *routedDoer) {
				boardTo(d, "https://careers.optedout.example/jobs/42")
				d.handle("careers.optedout.example", site{"/jobs/42": page(fixture(t, "dest_jsonld.html"))})
			}},
		{name: "destination redirects to a private address", outcome: OutcomeTrap, reason: TrapNonPublic,
			setup: func(t *testing.T, d *routedDoer) {
				boardTo(d, "http://169.254.169.254/latest/meta-data/")
			}},
		{name: "first closed sighting is only closing", outcome: OutcomeClosing, reason: "http_404",
			setup: func(t *testing.T, d *routedDoer) {
				boardTo(d, "https://careers.acme-pay.example/jobs/42")
				d.handle("careers.acme-pay.example", site{})
			}},
		{name: "second closed sighting closes", prior: Prior{ClosedSightings: 1}, outcome: OutcomeClosed, reason: "http_404",
			setup: func(t *testing.T, d *routedDoer) {
				boardTo(d, "https://careers.acme-pay.example/jobs/42")
				d.handle("careers.acme-pay.example", site{})
			}},
		{name: "closed notice on the page", prior: Prior{ClosedSightings: 1}, outcome: OutcomeClosed, reason: "page_text",
			setup: func(t *testing.T, d *routedDoer) {
				boardTo(d, "https://careers.acme-pay.example/jobs/42")
				d.handle("careers.acme-pay.example", site{"/jobs/42": page(fixture(t, "dest_closed.html"))})
			}},
		{name: "validThrough in the past", prior: Prior{ClosedSightings: 1}, outcome: OutcomeClosed, reason: "valid_through_past",
			setup: func(t *testing.T, d *routedDoer) {
				boardTo(d, "https://careers.acme-pay.example/jobs/42")
				d.handle("careers.acme-pay.example", site{"/jobs/42": page(fixture(t, "dest_jsonld_expired.html"))})
			}},
		{name: "ATS says the posting is archived", prior: Prior{ClosedSightings: 1}, outcome: OutcomeClosed, reason: "workable state archived",
			setup: func(t *testing.T, d *routedDoer) {
				boardTo(d, "https://apply.workable.com/acmepay/j/AB12/")
				d.handle("apply.workable.com", site{"/acmepay/j/AB12/": page(fixture(t, "js_shell.html")),
					"/api/v2/accounts/acmepay/jobs/AB12": jsonBody(fixture(t, "workable_archived.json"))})
			}},
		{name: "greenhouse sends a closed job to the board", prior: Prior{ClosedSightings: 1}, outcome: OutcomeClosed, reason: "greenhouse_error_redirect",
			setup: func(t *testing.T, d *routedDoer) {
				boardTo(d, "https://job-boards.greenhouse.io/acmepay/jobs/1")
				d.handle("job-boards.greenhouse.io", site{"/acmepay/jobs/1": redirect(302, "https://job-boards.greenhouse.io/acmepay?error=true"),
					"/acmepay": page(fixture(t, "dest_readable.html"))})
			}},
		{name: "404 on a host that is not the employer's is not a close", prior: Prior{ClosedSightings: 1}, outcome: OutcomeNoContent, reason: "http_404_unowned",
			setup: func(t *testing.T, d *routedDoer) {
				boardTo(d, "https://tracker.example/c/abc")
				d.handle("tracker.example", site{})
			}},
		{name: "closed notice on a page about another job is not a close", prior: Prior{ClosedSightings: 1}, outcome: OutcomeNoContent, reason: "unmatched_page",
			setup: func(t *testing.T, d *routedDoer) {
				boardTo(d, "https://careers.acme-pay.example/jobs")
				d.handle("careers.acme-pay.example", site{"/jobs": page(`<html><head><title>Careers at Acme</title></head><body><h1>Careers at Acme</h1><p>The Head of Marketing position has been filled.</p><p>` + longText(10) + `</p></body></html>`)})
			}},
		{name: "a closed sighting of an earlier board lineage does not count", prior: Prior{ClosedSightings: 1, ListingKey: "old"}, outcome: OutcomeClosing, reason: "http_404",
			setup: func(t *testing.T, d *routedDoer) {
				boardTo(d, "https://careers.acme-pay.example/jobs/42")
				d.handle("careers.acme-pay.example", site{})
			}},
		{name: "listing already on an ATS", outcome: OutcomeDirect, reason: "ats",
			setup: func(t *testing.T, d *routedDoer) {}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := newRoutedDoer()
			tc.setup(t, d)
			l := listing()
			l.ListingKey = "current"
			l.Prior = tc.prior
			if tc.outcome == OutcomeDirect {
				l.ListingURLs = []string{"https://boards.greenhouse.io/acmepay/jobs/1"}
			}
			res, err := newTestEnricher(d, nil, EnricherConfig{}).Enrich(context.Background(), l)
			require.NoError(t, err)
			require.Equal(t, tc.outcome, res.Outcome, "reason %q", res.Reason)
			require.Equal(t, tc.reason, res.Reason)
			require.Empty(t, res.ApplyURL, "nothing to merge")
		})
	}
}

type fakeLLM struct {
	calls atomic.Int32
	opp   *domain.ExternalOpportunity
	err   error
}

func (f *fakeLLM) Extract(context.Context, string, []string, string) (*domain.ExternalOpportunity, error) {
	f.calls.Add(1)
	return f.opp, f.err
}

func TestEnrich_LLMFallbackIsLastAndBounded(t *testing.T) {
	// A page with neither structured data nor a readable article: the
	// readable extraction yields nothing useful, the LLM reads it.
	odd := `<html><body><table><tr><td>` + longText(120) + `</td></tr></table></body></html>`
	setup := func() *routedDoer {
		d := newRoutedDoer()
		boardTo(d, "https://careers.acme-pay.example/jobs/42")
		d.handle("careers.acme-pay.example", site{"/jobs/42": page(odd)})
		return d
	}
	llm := &fakeLLM{opp: &domain.ExternalOpportunity{Title: "Senior Backend Engineer", IssuingEntity: "Acme Payments",
		Description: longText(400)}}
	var tagged atomic.Bool
	e := NewEnricher(testFetcher(setup()), llm, func(ctx context.Context) context.Context {
		tagged.Store(true)
		return ctx
	}, EnricherConfig{LLMMaxPerTick: 1, MinDescriptionRunes: 2000})

	res, err := e.Enrich(context.Background(), listing())
	require.NoError(t, err)
	require.Equal(t, OutcomeMerged, res.Outcome)
	require.Equal(t, MethodLLM, res.Method())
	require.True(t, tagged.Load(), "the LLM call carries the background priority")

	// The tick's budget is spent: no second call.
	res, err = e.Enrich(context.Background(), listing())
	require.NoError(t, err)
	require.Equal(t, OutcomeNoContent, res.Outcome)
	require.EqualValues(t, 1, llm.calls.Load())

	e.ResetLLMBudget()
	llm.err = errors.New("model down")
	res, err = e.Enrich(context.Background(), listing())
	require.NoError(t, err)
	require.Equal(t, OutcomeNoContent, res.Outcome, "a failed LLM call merges nothing")
}

func TestEnrich_StructuredDataBeforeLLM(t *testing.T) {
	d := newRoutedDoer()
	boardTo(d, "https://careers.acme-pay.example/jobs/42")
	d.handle("careers.acme-pay.example", site{"/jobs/42": page(fixture(t, "dest_jsonld.html"))})
	llm := &fakeLLM{}
	res, err := newTestEnricher(d, llm, EnricherConfig{LLMMaxPerTick: 5}).Enrich(context.Background(), listing())
	require.NoError(t, err)
	require.Equal(t, OutcomeMerged, res.Outcome)
	require.Zero(t, llm.calls.Load())
}

func TestEnrich_StaleValidThroughAloneDoesNotClose(t *testing.T) {
	d := newRoutedDoer()
	boardTo(d, "https://careers.acme-pay.example/jobs/42")
	stale := strings.Replace(fixture(t, "dest_jsonld_expired.html"), "<p>Applications are closed.</p>", "", 1)
	d.handle("careers.acme-pay.example", site{"/jobs/42": page(stale)})
	l := listing()
	l.Prior = Prior{ClosedSightings: 1}
	res, err := newTestEnricher(d, nil, EnricherConfig{}).Enrich(context.Background(), l)
	require.NoError(t, err)
	require.Equal(t, OutcomeMerged, res.Outcome)
}
