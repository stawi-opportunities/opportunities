//go:build integration

package destination

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/suite"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	eventsv1 "github.com/stawi-opportunities/opportunities/pkg/events/v1"
	"github.com/stawi-opportunities/opportunities/pkg/howtoapply"
	"github.com/stawi-opportunities/opportunities/pkg/jobqueue"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

// PipelineSuite runs destination enrichment against the real catalogue
// schema: listings enter through the ingest worker's upsert
// (jobqueue.Store.Complete), the runner enriches them from in-process
// destination sites, the how-to-apply backfill peels the destination text,
// and re-crawls of the board exercise the upsert's destination lock.
type PipelineSuite struct {
	suite.Suite
	ctx    context.Context
	sqlDB  *sql.DB
	g      *gorm.DB
	ingest *jobqueue.Store
	n      int

	mu    sync.Mutex
	dest  func(w http.ResponseWriter, r *http.Request)
	board func(w http.ResponseWriter, r *http.Request)
}

// setBoard replaces the board listing page (nil restores the fixture).
func (s *PipelineSuite) setBoard(h func(http.ResponseWriter, *http.Request)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.board = h
}

func TestPipelineSuite(t *testing.T) { suite.Run(t, new(PipelineSuite)) }

func (s *PipelineSuite) SetupSuite() {
	s.ctx = context.Background()
	s.sqlDB = testhelpers.PostgresContainer(s.T(), s.ctx)
	g, err := gorm.Open(postgres.New(postgres.Config{Conn: s.sqlDB}), &gorm.Config{})
	s.Require().NoError(err)
	s.g = g
	// The product setup migrate (apps/matching migrate.Models) includes
	// Schema(); testhelpers cannot import this package, so it is added here.
	s.Require().NoError(g.AutoMigrate(Schema()...))
	s.ingest = jobqueue.New(s.dbFn)
}

func (s *PipelineSuite) SetupTest() {
	s.Require().NoError(s.g.Exec(`TRUNCATE opportunity_destinations, opportunity_sources, opportunity_identities, opportunities, job_ingest_queue CASCADE`).Error)
	s.setDest(page(fixture(s.T(), "dest_jsonld.html")))
	s.setBoard(nil)
}

func (s *PipelineSuite) dbFn(context.Context, bool) *gorm.DB { return s.g }

func (s *PipelineSuite) setDest(h func(http.ResponseWriter, *http.Request)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.dest = h
}

// runner builds the production runner over a doer that serves the board
// and the employer site in-process.
func (s *PipelineSuite) runner() *Runner { return s.runnerWith(nil) }

// runnerWith is runner with its RunnerConfig adjusted by tune.
func (s *PipelineSuite) runnerWith(tune func(*RunnerConfig)) *Runner {
	d := newRoutedDoer()
	boardPage := page(fixture(s.T(), "board_redirector.html"))
	d.handle("www.board.example", site{
		"/job/senior-backend-engineer": func(w http.ResponseWriter, r *http.Request) {
			s.mu.Lock()
			h := s.board
			s.mu.Unlock()
			if h == nil {
				h = boardPage
			}
			h(w, r)
		},
		"/apply-now/1402262": redirect(http.StatusFound, "https://careers.acme-pay.example/jobs/42?utm_source=MyJobMag"),
		"/job/other":         page(`<a href="/apply-now/9" class="apply">Apply now</a>`),
		"/apply-now/9":       redirect(http.StatusFound, "https://careers.acme-pay.example/jobs/43"),
	})
	d.handle("careers.acme-pay.example", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/jobs/42":
			s.mu.Lock()
			h := s.dest
			s.mu.Unlock()
			h(w, r)
		case "/jobs/43":
			page(fixture(s.T(), "dest_other_job.html"))(w, r)
		default:
			http.NotFound(w, r)
		}
	}))
	e := NewEnricher(testFetcher(d), nil, nil, EnricherConfig{})
	cfg := RunnerConfig{Batch: 10, Concurrency: 2, SeedPerTick: 10, RequeuePerTick: 10, PerHostPerTick: 10}
	if tune != nil {
		tune(&cfg)
	}
	return NewRunner(NewStore(s.dbFn, DefaultPolicy()), e, cfg)
}

var boardDescription = "<p>" + strings.Repeat("Board rewrite of the role with ads and a teaser. ", 4) + "</p>"

// crawl ingests one board observation through the worker's upsert.
func (s *PipelineSuite) crawl(canonical, path, title, hash string) {
	s.T().Helper()
	s.crawlAt(canonical, "https://www.board.example"+path, title, hash)
}

// crawlAt ingests one board observation with the given apply URL.
func (s *PipelineSuite) crawlAt(canonical, applyURL, title, hash string) {
	s.T().Helper()
	s.crawlFrom("board", canonical, applyURL, title, hash)
}

// crawlFrom ingests one observation of the listing by source.
func (s *PipelineSuite) crawlFrom(source, canonical, applyURL, title, hash string) {
	s.T().Helper()
	s.n++
	vid := canonical + "-v" + string(rune('a'+s.n))
	body, err := json.Marshal(eventsv1.NewEnvelope(eventsv1.TopicVariantsIngested, eventsv1.VariantIngestedV1{
		VariantID: vid, SourceID: source, ExternalID: canonical, HardKey: "hk-" + canonical, Kind: "job",
		Title: title, ApplyURL: applyURL, ScrapedAt: time.Now().UTC(),
	}))
	s.Require().NoError(err)
	s.Require().NoError(s.ingest.Enqueue(s.ctx, jobqueue.EnqueueRequest{VariantID: vid, SourceID: source, IdempotencyKey: vid, Payload: body}))
	items, err := s.ingest.Claim(s.ctx, "w", 1, time.Minute)
	s.Require().NoError(err)
	s.Require().Len(items, 1)
	deadline := time.Now().UTC().AddDate(0, 0, 30).Truncate(time.Second)
	_, err = s.ingest.Complete(s.ctx, items[0], jobqueue.Canonical{
		CandidateID: canonical, HardKey: "hk-" + canonical, Kind: "job", SourceID: source, ExternalID: canonical,
		Title: title, IssuingEntity: "Acme Payments", Description: boardDescription, ApplyURL: applyURL,
		Country: "KE", City: fixtureCity(canonical), Deadline: &deadline, SeenAt: time.Now().UTC(),
		Attributes: map[string]any{"content_hash": hash},
	})
	s.Require().NoError(err)
}

// fixtureCity is the town of a fixture canonical. Each is its own opening:
// a town of its own keeps the listing-key dedupe from joining the
// identical titles the suite crawls.
func fixtureCity(canonical string) string { return "Westlands " + canonical }

type oppRow struct {
	ApplyURL       string
	Description    *string
	DescriptionRaw *string
	HowToApply     *string
	Status         string
	Deadline       *time.Time
	Country        *string
	City           *string
	AmountMin      *float64
	AmountMax      *float64
	Currency       *string
	Attributes     string
}

func (s *PipelineSuite) opp(id string) (oppRow, map[string]any) {
	s.T().Helper()
	var r oppRow
	s.Require().NoError(s.g.Raw(`SELECT apply_url, description, description_raw, how_to_apply, status, deadline, country, city,
		amount_min, amount_max, currency, attributes::text AS attributes FROM opportunities WHERE canonical_id = ?`, id).Scan(&r).Error)
	var attrs map[string]any
	s.Require().NoError(json.Unmarshal([]byte(r.Attributes), &attrs))
	return r, attrs
}

func (s *PipelineSuite) state(id string) Record {
	s.T().Helper()
	var rec Record
	s.Require().NoError(s.g.Where("canonical_id = ?", id).First(&rec).Error)
	return rec
}

func (s *PipelineSuite) due(id string) {
	s.Require().NoError(s.g.Exec(`UPDATE opportunity_destinations SET next_check_at = now() - interval '1 second' WHERE canonical_id = ?`, id).Error)
}

func (s *PipelineSuite) tick(r *Runner) TickResult {
	s.T().Helper()
	res, err := r.Tick(s.ctx)
	s.Require().NoError(err)
	return res
}

func str(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// peeler splits "Requirements" and below off as application instructions,
// standing in for the model.
type peeler struct{}

func (peeler) PeelHowToApply(_ context.Context, _, _, description string) (string, string, error) {
	return description, "<p>Apply on the employer's site.</p>", nil
}

func (s *PipelineSuite) TestEnrichMergesDestinationAndKeepsItAcrossRecrawls() {
	s.crawl("c1", "/job/senior-backend-engineer", "Senior Backend Engineer", "h1")
	before, _ := s.opp("c1")
	s.Require().Equal(jobqueue.HeldPlaceholder, str(before.Description), "a new listing is held for the peel")

	r := s.runner()
	tick := s.tick(r)
	s.Require().EqualValues(1, tick.Seeded)
	s.Require().Equal(map[string]int{OutcomeMerged: 1}, tick.Outcomes)

	o, attrs := s.opp("c1")
	s.Equal("https://careers.acme-pay.example/jobs/42", o.ApplyURL, "the clean destination is the public apply URL")
	s.Equal("KE", str(o.Country))
	s.Equal("Nairobi", str(o.City))
	s.Require().NotNil(o.Deadline)
	s.Equal(2099, o.Deadline.Year(), "validThrough from the destination")
	s.Equal("KES", str(o.Currency))
	s.InDelta(300000, *o.AmountMin, 0.1)
	s.Contains(str(o.DescriptionRaw), "payment services that power our platform", "destination text waits for the peel")
	s.Equal(jobqueue.HeldPlaceholder, str(o.Description), "unpeeled destination text is never published")
	s.Equal(jobqueue.PeelPending, attrs[jobqueue.PeelMarkKey])
	dest := attrs["destination"].(map[string]any)
	s.Equal("merged", dest["status"])
	s.Equal(map[string]any{"description": "destination", "apply_url": "destination", "deadline": "destination",
		"location": "destination", "salary": "destination"}, dest["fields"])

	rec := s.state("c1")
	s.Equal(OutcomeMerged, rec.Status)
	s.Equal(MethodJSONLD, rec.Method)
	s.Equal("https://careers.acme-pay.example/jobs/42?utm_source=MyJobMag", rec.DestinationURL)
	s.NotNil(rec.DestinationFetchedAt)
	s.True(rec.NextCheckAt.After(time.Now().Add(71*time.Hour)), "merged listings are re-checked days later")

	// The how-to-apply backfill peels the destination text: the public
	// description is the employer's; the instructions stay private.
	res, err := howtoapply.Run(s.ctx, s.sqlDB, peeler{}, howtoapply.BackfillOptions{Limit: 5})
	s.Require().NoError(err)
	s.Equal(1, res.Peeled)
	o, _ = s.opp("c1")
	s.Contains(str(o.Description), "payment services that power our platform")
	s.Contains(str(o.HowToApply), "Apply on the employer")
	s.NotContains(str(o.Description), "Apply on the employer")

	// The board re-crawls the listing, edited: the destination's fields stay.
	s.crawl("c1", "/job/senior-backend-engineer", "Senior Backend Engineer", "h2")
	o, attrs = s.opp("c1")
	s.Equal("https://careers.acme-pay.example/jobs/42", o.ApplyURL)
	s.Equal(2099, o.Deadline.Year())
	s.Equal("Nairobi", str(o.City))
	s.InDelta(300000, *o.AmountMin, 0.1)
	s.Contains(str(o.Description), "payment services that power our platform")
	s.Empty(str(o.DescriptionRaw), "the board's copy is not queued to be peeled over the destination text")
	s.Equal(jobqueue.PeelOK, attrs[jobqueue.PeelMarkKey])

	// The edit re-queues the listing; re-reading an unchanged destination
	// re-peels nothing.
	s.tick(r)
	o, attrs = s.opp("c1")
	s.Empty(str(o.DescriptionRaw))
	s.Equal(jobqueue.PeelOK, attrs[jobqueue.PeelMarkKey])
	s.Equal(OutcomeMerged, s.state("c1").Status)
}

// visibility is what the catalogue and the reconcile read to keep a listing
// up: its status and moderation, and its board lineage (which the reconcile
// matches unobserved listings and missed passes against).
type visibility struct {
	Status       string
	Hidden       bool
	HiddenReason *string
	Lineage      string
}

func (s *PipelineSuite) visibility(id string) visibility {
	s.T().Helper()
	var v visibility
	s.Require().NoError(s.g.Raw(`SELECT o.status, o.hidden, o.hidden_reason,
		(SELECT COALESCE(jsonb_agg(to_jsonb(os) ORDER BY os.source_id, os.external_id), '[]'::jsonb)::text
		   FROM opportunity_sources os WHERE os.canonical_id = o.canonical_id) AS lineage
		FROM opportunities o WHERE o.canonical_id = ?`, id).Scan(&v).Error)
	return v
}

// A destination that says the job is closed is recorded as a signal only:
// enrichment never takes a listing down. Closing a listing stays the
// business of the reconcile and expiry, which read the boards.
func (s *PipelineSuite) TestClosedDestinationNeverTakesTheListingDown() {
	s.crawl("c2", "/job/senior-backend-engineer", "Senior Backend Engineer", "h1")
	r := s.runner()
	s.tick(r)
	before := s.visibility("c2")
	s.Equal("active", before.Status)

	s.setDest(status(http.StatusGone, "gone"))
	s.due("c2")
	s.Equal(map[string]int{OutcomeClosing: 1}, s.tick(r).Outcomes)
	s.Equal(before, s.visibility("c2"), "one closed sighting changes nothing")
	s.True(s.state("c2").NextCheckAt.Before(time.Now().Add(7*time.Hour)), "the confirmation check comes within hours")

	s.due("c2")
	s.Equal(map[string]int{OutcomeClosed: 1}, s.tick(r).Outcomes)
	_, attrs := s.opp("c2")
	s.Equal(before, s.visibility("c2"), "a confirmed closed destination is not a takedown")
	s.Equal("closed", attrs["destination"].(map[string]any)["status"], "the signal is recorded")
	s.NotNil(s.state("c2").ClosedAt)

	// The board still lists it: the re-crawl keeps it active.
	s.crawl("c2", "/job/senior-backend-engineer", "Senior Backend Engineer", "h1")
	o, _ := s.opp("c2")
	s.Equal("active", o.Status)

	// The employer re-opens the posting: merged again, the signal cleared.
	s.setDest(page(fixture(s.T(), "dest_jsonld.html")))
	s.due("c2")
	s.Equal(map[string]int{OutcomeMerged: 1}, s.tick(r).Outcomes)
	o, _ = s.opp("c2")
	s.Equal("active", o.Status)
	s.Nil(s.state("c2").ClosedAt)
}

// Whatever a destination answers, enrichment leaves alone everything the
// reconcile and the catalogue read to keep a listing up: status, hidden and
// the board lineage (last_seen_at, active, inactive_after).
func (s *PipelineSuite) TestEnrichmentNeverTouchesVisibilityOrLineage() {
	answers := map[string]func(http.ResponseWriter, *http.Request){
		"merged":       page(fixture(s.T(), "dest_jsonld.html")),
		"gone":         status(http.StatusGone, "gone"),
		"rate_limited": status(http.StatusTooManyRequests, "slow down"),
		"forbidden":    status(http.StatusForbidden, "no"),
		"server_error": status(http.StatusInternalServerError, "oops"),
		"other_job":    page(fixture(s.T(), "dest_other_job.html")),
		"closed_page":  page(fixture(s.T(), "dest_closed.html")),
	}
	s.crawl("c5", "/job/senior-backend-engineer", "Senior Backend Engineer", "h1")
	before := s.visibility("c5")
	s.Equal("active", before.Status)
	for name, h := range answers {
		for range 3 { // repeated sightings (closing, then closed)
			s.setDest(h)
			r := s.runner()
			s.due("c5")
			s.tick(r)
			s.Equal(before, s.visibility("c5"), "answer %s", name)
		}
	}
}

// A destination deadline only ever moves a listing's deadline later: an
// earlier one would expire the listing before its boards do.
func (s *PipelineSuite) TestEarlierDestinationDeadlineIsNotApplied() {
	s.crawl("c6", "/job/senior-backend-engineer", "Senior Backend Engineer", "h1")
	o, _ := s.opp("c6")
	s.Require().NotNil(o.Deadline)
	boardDeadline := *o.Deadline
	soon := time.Now().UTC().AddDate(0, 0, 3).Format("2006-01-02")
	s.setDest(page(strings.Replace(fixture(s.T(), "dest_jsonld.html"), `"validThrough": "2099-01-31T23:59:59Z"`, `"validThrough": "`+soon+`T23:59:59Z"`, 1)))
	r := s.runner()
	s.tick(r)
	o, attrs := s.opp("c6")
	s.Equal(OutcomeMerged, s.state("c6").Status)
	s.Require().NotNil(o.Deadline)
	s.True(o.Deadline.Equal(boardDeadline), "the board's later deadline stays")
	s.Equal("listing", attrs["destination"].(map[string]any)["fields"].(map[string]any)["deadline"])
}

// A date-only deadline lasts through its day, so on the same day it is the
// later one: a destination that states a time never shortens it, and a
// destination that states only the date extends a timed one.
func (s *PipelineSuite) TestDateOnlyDeadlineOutlastsATimeOnThatDay() {
	day := time.Now().UTC().AddDate(0, 0, 3).Truncate(24 * time.Hour)
	for _, tc := range []struct {
		id, dest    string
		board, want time.Time
	}{
		{"c10", "T15:00:00Z", day, day},
		{"c11", "", day.Add(9 * time.Hour), day},
	} {
		s.crawl(tc.id, "/job/senior-backend-engineer", "Senior Backend Engineer", "h1")
		s.Require().NoError(s.g.Exec(`UPDATE opportunities SET deadline = ? WHERE canonical_id = ?`, tc.board, tc.id).Error)
		s.setDest(page(strings.Replace(fixture(s.T(), "dest_jsonld.html"), `"validThrough": "2099-01-31T23:59:59Z"`,
			`"validThrough": "`+day.Format(time.DateOnly)+tc.dest+`"`, 1)))
		s.tick(s.runner())
		o, _ := s.opp(tc.id)
		s.Equal(OutcomeMerged, s.state(tc.id).Status)
		s.Require().NotNil(o.Deadline)
		s.True(o.Deadline.Equal(tc.want), "%s: board %s, destination %s: got %s", tc.id, tc.board, tc.dest, o.Deadline)
	}
}

// A listing never enriched is re-crawled as before: the destination lock
// only applies to rows that carry one.
func (s *PipelineSuite) TestRecrawlOfAnUnenrichedListingIsUnchanged() {
	s.crawl("c5", "/job/senior-backend-engineer", "Senior Backend Engineer", "h1")
	s.crawl("c5", "/job/senior-backend-engineer", "Senior Backend Engineer", "h2")
	o, attrs := s.opp("c5")
	s.Equal("https://www.board.example/job/senior-backend-engineer", o.ApplyURL)
	s.Equal(fixtureCity("c5"), str(o.City))
	s.Equal("active", o.Status)
	s.NotContains(attrs, "destination")
}

func (s *PipelineSuite) TestMismatchedDestinationMergesNothing() {
	s.crawl("c3", "/job/other", "Senior Backend Engineer", "h1")
	before, beforeAttrs := s.opp("c3")

	s.Equal(map[string]int{OutcomeMismatch: 1}, s.tick(s.runner()).Outcomes)

	after, afterAttrs := s.opp("c3")
	s.Equal(before.ApplyURL, after.ApplyURL)
	s.Equal(str(before.DescriptionRaw), str(after.DescriptionRaw))
	s.Equal(str(before.City), str(after.City))
	s.NotContains(afterAttrs, "destination")
	s.Equal(beforeAttrs[jobqueue.PeelMarkKey], afterAttrs[jobqueue.PeelMarkKey])
	s.Equal("title", s.state("c3").Reason)
}

func (s *PipelineSuite) TestNewBoardURLLiftsTheLockAndRequeues() {
	s.crawl("c4", "/job/senior-backend-engineer", "Senior Backend Engineer", "h1")
	r := s.runner()
	s.tick(r)

	// The board now points the listing somewhere else: new information.
	s.crawl("c4", "/job/other", "Senior Backend Engineer", "h1")
	o, _ := s.opp("c4")
	s.Equal("https://www.board.example/job/other", o.ApplyURL, "the board's new value applies")

	tick := s.tick(r)
	s.EqualValues(1, tick.Requeued, "the lineage change re-queues the listing")
	s.Equal(map[string]int{OutcomeMismatch: 1}, tick.Outcomes)
	_, attrs := s.opp("c4")
	dest := attrs["destination"].(map[string]any)
	s.Equal(OutcomeMismatch, dest["status"])
	s.Empty(dest["fields"], "a mismatch drops the destination's hold")
}

func (s *PipelineSuite) TestConcurrentRunnersNeverEnrichTwice() {
	for i := range 6 {
		s.crawl("p"+string(rune('a'+i)), "/job/senior-backend-engineer", "Senior Backend Engineer", "h1")
	}
	r1, r2 := s.runner(), s.runner()
	var wg sync.WaitGroup
	results := make([]TickResult, 2)
	for i, r := range []*Runner{r1, r2} {
		wg.Go(func() {
			res, err := r.Tick(s.ctx)
			s.NoError(err)
			results[i] = res
		})
	}
	wg.Wait()
	s.Equal(6, results[0].Claimed+results[1].Claimed, "each listing is claimed by exactly one runner")
	var merged int64
	s.Require().NoError(s.g.Raw(`SELECT count(*) FROM opportunity_destinations WHERE status = 'merged'`).Scan(&merged).Error)
	s.EqualValues(6, merged)
}

// After a merge rewrote the apply URL, a destination that turns out to be
// another job drops the hold and puts the board's apply URL back at once.
func (s *PipelineSuite) TestMismatchRestoresTheBoardApplyURL() {
	s.crawl("m1", "/job/senior-backend-engineer", "Senior Backend Engineer", "h1")
	r := s.runner()
	s.tick(r)
	o, attrs := s.opp("m1")
	s.Require().Equal("destination", attrs["destination"].(map[string]any)["fields"].(map[string]any)["apply_url"])
	s.Require().NotEqual("https://www.board.example/job/senior-backend-engineer", o.ApplyURL, "the merge rewrote it")

	s.setDest(page(fixture(s.T(), "dest_other_job.html")))
	s.due("m1")
	s.Equal(map[string]int{OutcomeMismatch: 1}, s.tick(r).Outcomes)
	o, attrs = s.opp("m1")
	s.Equal("https://www.board.example/job/senior-backend-engineer", o.ApplyURL)
	s.Empty(attrs["destination"].(map[string]any)["fields"])
}

// Listings from sources with reuse terms (link-back, no redistribution) are
// never enriched, by the source's stamp or, for rows ingested before it, by
// a board lineage on such a source.
func (s *PipelineSuite) TestRestrictedSourcesAreNeverEnriched() {
	s.crawl("ok1", "/job/senior-backend-engineer", "Senior Backend Engineer", "h1")
	s.crawl("st1", "/job/senior-backend-engineer", "Senior Backend Engineer", "h1")
	s.Require().NoError(s.g.Exec(`UPDATE opportunities SET attributes = attributes || '{"source_terms":"no_redistribution"}' WHERE canonical_id = 'st1'`).Error)
	s.crawlAt("lb1", "https://remoteok.com/remote-jobs/123", "Senior Backend Engineer", "h1")
	s.crawlAt("hm1", "https://WWW.himalayas.app/companies/acme/jobs/dev", "Senior Backend Engineer", "h1")
	s.crawlAt("hm2", "https://himalayas.app?job=dev", "Senior Backend Engineer", "h1")

	res := s.tick(s.runner())
	s.EqualValues(1, res.Seeded, "only the unrestricted listing is queued")
	s.Equal(map[string]int{OutcomeMerged: 1}, res.Outcomes)
	for _, id := range []string{"st1", "lb1", "hm1", "hm2"} {
		var n int64
		s.Require().NoError(s.g.Raw(`SELECT count(*) FROM opportunity_destinations WHERE canonical_id = ?`, id).Scan(&n).Error)
		s.Zero(n, id)
		_, attrs := s.opp(id)
		s.NotContains(attrs, "destination", id)
	}
}

// A listing enriched before its source's terms were known (stamped by a
// later crawl) is released when next claimed: its apply URL goes back to the
// board's and the destination's hold is dropped, and it is not re-read.
func (s *PipelineSuite) TestListingThatBecomesRestrictedIsReleased() {
	s.crawl("rl1", "/job/senior-backend-engineer", "Senior Backend Engineer", "h1")
	r := s.runner()
	s.tick(r)
	o, _ := s.opp("rl1")
	s.Require().NotEqual("https://www.board.example/job/senior-backend-engineer", o.ApplyURL)

	s.Require().NoError(s.g.Exec(`UPDATE opportunities SET attributes = attributes || '{"source_terms":"link_back"}' WHERE canonical_id = 'rl1'`).Error)
	s.due("rl1")
	res := s.tick(r)
	s.Empty(res.Outcomes, "a restricted listing is not enriched")
	o, attrs := s.opp("rl1")
	s.Equal("https://www.board.example/job/senior-backend-engineer", o.ApplyURL, "the link-back apply URL is restored")
	dest := attrs["destination"].(map[string]any)
	s.Equal(OutcomeRestricted, dest["status"])
	s.Empty(dest["fields"])
	s.Equal("skipped", s.state("rl1").Status)

	// The board's next crawl keeps its own apply URL: no hold is left.
	s.crawl("rl1", "/job/senior-backend-engineer", "Senior Backend Engineer", "h2")
	o, _ = s.opp("rl1")
	s.Equal("https://www.board.example/job/senior-backend-engineer", o.ApplyURL)
}

// One tick enriches at most PerHostPerTick listings of one board host; the
// rest are deferred by Interval, so a board's backlog cannot hog the host
// slot its crawl shares.
func (s *PipelineSuite) TestPerBoardHostBudgetDefersTheRest() {
	for i := range 5 {
		s.crawl("hb"+string(rune('a'+i)), "/job/senior-backend-engineer", "Senior Backend Engineer", "h1")
	}
	r := s.runnerWith(func(c *RunnerConfig) { c.PerHostPerTick = 2; c.Interval = time.Hour })
	res := s.tick(r)
	s.Equal(5, res.Claimed)
	s.Equal(3, res.Deferred)
	s.Equal(map[string]int{OutcomeMerged: 2}, res.Outcomes)

	var deferred []Record
	s.Require().NoError(s.g.Where("status = 'pending'").Find(&deferred).Error)
	s.Len(deferred, 3)
	for _, d := range deferred {
		s.Nil(d.LeaseOwner, "the lease is given back")
		s.True(d.NextCheckAt.After(time.Now().Add(50*time.Minute)), "deferred by the interval")
	}
	s.Equal(0, s.tick(r).Claimed, "nothing is due until the interval passes")
}

// When the hold drops, the listing gets back the apply URL it had before
// enrichment (the owning board's), not merely the newest board lineage.
func (s *PipelineSuite) TestMismatchRestoresTheApplyURLFromBeforeEnrichment() {
	const owner = "https://www.board.example/job/senior-backend-engineer"
	s.crawl("pa1", "/job/senior-backend-engineer", "Senior Backend Engineer", "h1")
	time.Sleep(10 * time.Millisecond) // the second board is seen later: newest lineage
	s.crawlFrom("board2", "pa1", owner+"?ref=board2", "Senior Backend Engineer", "h1")
	o, _ := s.opp("pa1")
	s.Require().Equal(owner, o.ApplyURL, "the owning board's apply URL")

	r := s.runner()
	s.tick(r)
	o, attrs := s.opp("pa1")
	dest := attrs["destination"].(map[string]any)
	s.Require().Equal(owner+"?ref=board2", dest["listing_urls"].([]any)[0], "the newest lineage comes first")
	s.Require().Equal(owner, dest["board_apply_url"], "the pre-enrichment apply URL is recorded")
	s.Require().NotEqual(owner, o.ApplyURL)

	s.setDest(page(fixture(s.T(), "dest_other_job.html")))
	s.due("pa1")
	s.Equal(map[string]int{OutcomeMismatch: 1}, s.tick(r).Outcomes)
	o, _ = s.opp("pa1")
	s.Equal(owner, o.ApplyURL)
}
