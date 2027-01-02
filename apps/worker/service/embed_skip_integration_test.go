//go:build integration

package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/suite"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/crawlaccept"
	"github.com/stawi-opportunities/opportunities/pkg/dataguard"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	eventsv1 "github.com/stawi-opportunities/opportunities/pkg/events/v1"
	"github.com/stawi-opportunities/opportunities/pkg/jobqueue"
	"github.com/stawi-opportunities/opportunities/pkg/opportunity"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

type recordingEmbeds struct {
	mu   sync.Mutex
	jobs []eventsv1.OpportunityEmbedV1
	fail bool
}

func (r *recordingEmbeds) PublishEmbed(_ context.Context, job eventsv1.OpportunityEmbedV1) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.fail {
		return errors.New("queue unavailable")
	}
	r.jobs = append(r.jobs, job)
	return nil
}

func (r *recordingEmbeds) take() []eventsv1.OpportunityEmbedV1 {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := r.jobs
	r.jobs = nil
	return out
}

// EmbedSkipSuite covers when a re-observed listing is re-embedded (and so
// re-fanned-out to matching) and when it is not.
type EmbedSkipSuite struct {
	suite.Suite
	ctx            context.Context
	crawl, product *gorm.DB
	store          *jobqueue.Store
	embeds         *recordingEmbeds
	proc           *PostgresProcessor
	seq            int
}

func TestEmbedSkipSuite(t *testing.T) { suite.Run(t, new(EmbedSkipSuite)) }

func (s *EmbedSkipSuite) SetupSuite() {
	s.ctx = context.Background()
	open := func() *gorm.DB {
		g, err := gorm.Open(postgres.New(postgres.Config{Conn: testhelpers.PostgresContainerNoMigrate(s.T(), s.ctx)}), &gorm.Config{})
		s.Require().NoError(err)
		return g
	}
	s.crawl, s.product = open(), open()
	s.Require().NoError(s.crawl.AutoMigrate(&domain.Source{}, &jobqueue.QueueRecord{}, &jobqueue.IngestEventRecord{}, &jobqueue.CatalogCommandRecord{}, &dataguard.Record{}))
	s.Require().NoError(s.product.AutoMigrate(&jobqueue.OpportunityRecord{}, &jobqueue.OpportunityIdentityRecord{}, &jobqueue.OpportunityDedupeKeyRecord{}, &jobqueue.OpportunityListingKeyRecord{}, &jobqueue.OpportunitySourceRecord{}, &jobqueue.SourceSweepRecord{}, &dataguard.Record{}))
	s.store = jobqueue.New(func(context.Context, bool) *gorm.DB { return s.crawl }).
		WithProductDB(func(context.Context, bool) *gorm.DB { return s.product })
	for _, id := range []string{"s1", "s2"} {
		s.Require().NoError(s.crawl.Create(&domain.Source{
			BaseModel: domain.BaseModel{ID: id}, Type: domain.SourceGenericHTML,
			BaseURL: "https://" + id + ".example.com", Status: domain.SourceActive,
		}).Error)
	}
}

func (s *EmbedSkipSuite) SetupTest() {
	s.Require().NoError(s.product.Exec(`TRUNCATE opportunities, opportunity_identities, opportunity_sources CASCADE`).Error)
	s.Require().NoError(s.crawl.Exec(`TRUNCATE job_ingest_queue, job_ingest_events`).Error)
	s.embeds = &recordingEmbeds{}
	s.proc = NewPostgresProcessor(s.store, "w", 10, 1, time.Second, time.Minute, 3).WithEmbedPublisher(s.embeds)
}

// observe queues one crawl observation of the listing and drains it.
func (s *EmbedSkipSuite) observe(source, hash, description string) {
	s.enqueue(source, hash, description)
	s.Require().NoError(s.proc.drain(s.ctx))
}

func (s *EmbedSkipSuite) enqueue(source, hash, description string) {
	s.enqueueWith(source, hash, description, "job", "")
}

func (s *EmbedSkipSuite) enqueueWith(source, hash, description, kind, country string) {
	s.seq++
	variant := fmt.Sprintf("v%d", s.seq)
	attrs := map[string]any{"description": description}
	if hash != "" {
		attrs["content_hash"] = hash
	}
	body, err := json.Marshal(eventsv1.NewEnvelope(eventsv1.TopicVariantsIngested, eventsv1.VariantIngestedV1{
		VariantID: variant, SourceID: source, ExternalID: "e1", HardKey: "job-1",
		Kind: kind, AnchorCountry: country, Title: "Engineer", ApplyURL: "https://x.test/e1", ScrapedAt: time.Now().UTC(),
		Attributes: attrs,
	}))
	s.Require().NoError(err)
	s.Require().NoError(s.store.Enqueue(s.ctx, jobqueue.EnqueueRequest{
		VariantID: variant, SourceID: source, IdempotencyKey: variant, Payload: body,
	}))
}

func (s *EmbedSkipSuite) canonicalID() string {
	var id string
	s.Require().NoError(s.product.Raw(`SELECT canonical_id FROM opportunities`).Scan(&id).Error)
	return id
}

// storeEmbedding writes the vector the way the embed handler does, with the
// freshness key its job carried.
func (s *EmbedSkipSuite) storeEmbedding(job eventsv1.OpportunityEmbedV1) {
	vec := make([]float32, 1024)
	vec[0] = 1
	s.Require().NoError(s.store.SetEmbedding(s.ctx, s.canonicalID(), vec, job.ContentHash))
}

// firstLive publishes the listing and stores its embedding, as the embed
// handler would.
func (s *EmbedSkipSuite) firstLive() {
	s.observe("s1", "h1", "Build things.")
	jobs := s.embeds.take()
	s.Require().Len(jobs, 1, "a new listing is embedded")
	s.Require().NotEmpty(jobs[0].ContentHash)
	s.storeEmbedding(jobs[0])
}

func (s *EmbedSkipSuite) TestUnchangedObservationIsNotReEmbedded() {
	s.firstLive()
	s.observe("s1", "h1", "Build things.")
	s.observe("s1", "h1", "Build things.")
	s.Empty(s.embeds.take(), "same content hash, embedding stored, listing live: no embed and no fan-out")
	var activeLineage int64
	s.Require().NoError(s.product.Raw(`SELECT count(*) FROM opportunity_sources WHERE active`).Scan(&activeLineage).Error)
	s.EqualValues(1, activeLineage, "the observation is still merged")
}

func (s *EmbedSkipSuite) TestChangedContentIsReEmbedded() {
	s.firstLive()
	s.observe("s1", "h2", "Build better things.")
	jobs := s.embeds.take()
	s.Require().Len(jobs, 1)
	s.Equal("Build better things.", jobs[0].Description)
	s.storeEmbedding(jobs[0])
	s.observe("s1", "h2", "Build better things.")
	s.Empty(s.embeds.take(), "the changed content is embedded once")
}

func (s *EmbedSkipSuite) TestMissingEmbeddingIsEmbedded() {
	s.observe("s1", "h1", "Build things.")
	s.Require().Len(s.embeds.take(), 1)
	// The embed failed or the provider returned nothing: no embedding stored.
	s.observe("s1", "h1", "Build things.")
	s.Len(s.embeds.take(), 1, "the next observation retries the missing embedding")
}

func (s *EmbedSkipSuite) TestReactivatedListingIsReEmbedded() {
	s.firstLive()
	// A full crawl did not see it: lineage deactivated, listing hidden.
	s.Require().NoError(s.store.ReconcileSource(s.ctx, "s1", time.Now().UTC(), time.Now().UTC().Add(time.Minute)))
	var hidden bool
	s.Require().NoError(s.product.Raw(`SELECT hidden FROM opportunities`).Scan(&hidden).Error)
	s.Require().True(hidden, "precondition: reconcile hid it")
	s.observe("s1", "h1", "Build things.")
	s.Len(s.embeds.take(), 1, "a listing back from hidden is fanned out again")
	s.Require().NoError(s.product.Raw(`SELECT hidden FROM opportunities`).Scan(&hidden).Error)
	s.False(hidden)
}

func (s *EmbedSkipSuite) TestModeratedHiddenListingIsReEmbeddedWhenShownAgain() {
	s.firstLive()
	s.Require().NoError(s.product.Exec(`UPDATE opportunities SET status='expired'`).Error)
	s.observe("s1", "h1", "Build things.")
	s.Len(s.embeds.take(), 1, "an expired listing seen again is active again")
}

// A moderator's takedown survives the crawl, and a hidden listing is neither
// embedded nor fanned out to candidates, even when its content changed.
func (s *EmbedSkipSuite) TestModeratorHiddenListingIsNotFannedOut() {
	s.firstLive()
	s.Require().NoError(s.product.Exec(`UPDATE opportunities SET hidden=true, hidden_reason='operator_removed'`).Error)
	s.observe("s1", "h2", "Build other things.")
	s.Empty(s.embeds.take(), "a moderated listing is not fanned out")
	var hidden bool
	s.Require().NoError(s.product.Raw(`SELECT hidden FROM opportunities`).Scan(&hidden).Error)
	s.True(hidden, "the crawl keeps the moderator's hide")

	// Shown again by the moderator: the next observation embeds it.
	s.Require().NoError(s.product.Exec(`UPDATE opportunities SET hidden=false, hidden_reason=NULL`).Error)
	s.observe("s1", "h2", "Build other things.")
	s.Len(s.embeds.take(), 1, "a listing shown again is embedded and fanned out")
}

func (s *EmbedSkipSuite) TestNewSourceLineageIsEmbedded() {
	s.firstLive()
	s.observe("s2", "h1", "Build things.")
	s.Len(s.embeds.take(), 1, "a source with no stored hash for this listing")
}

func (s *EmbedSkipSuite) TestObservationWithoutHashIsEmbedded() {
	s.observe("s1", "", "Build things.")
	jobs := s.embeds.take()
	s.Require().Len(jobs, 1)
	s.storeEmbedding(jobs[0])
	s.observe("s1", "", "Build things.")
	s.Len(s.embeds.take(), 1, "no content hash: change cannot be ruled out")
}

// A committed change whose queue ack fails is embedded now: the redelivery
// sees the new hash as stored and would skip it.
func (s *EmbedSkipSuite) TestCommittedChangeWithFailedAckIsEmbedded() {
	s.firstLive()
	s.enqueue("s1", "h2", "Build better things.")
	items, err := s.store.Claim(s.ctx, "w", 1, time.Minute)
	s.Require().NoError(err)
	s.Require().Len(items, 1)
	// Another worker took the row over: this worker's ack is fenced out.
	s.Require().NoError(s.crawl.Exec(`UPDATE job_ingest_queue SET claimed_by='other'`).Error)
	s.Require().Error(s.proc.process(s.ctx, items[0]))
	jobs := s.embeds.take()
	s.Require().Len(jobs, 1, "the committed change is embedded despite the failed ack")
	s.Equal("Build better things.", jobs[0].Description)
}

// The lineage hash commits with the catalog write, before the embed job is
// published. If the publish fails, the next observation must still embed: the
// listing's embedding is for the old content.
func (s *EmbedSkipSuite) TestFailedPublishIsReEmbeddedOnNextObservation() {
	s.firstLive()
	s.embeds.fail = true
	s.observe("s1", "h2", "Build better things.")
	s.Empty(s.embeds.take(), "the publish failed")
	s.embeds.fail = false
	s.observe("s1", "h2", "Build better things.")
	jobs := s.embeds.take()
	s.Require().Len(jobs, 1, "the changed listing is still stale, so the recrawl embeds it")
	s.Equal("Build better things.", jobs[0].Description)
	s.storeEmbedding(jobs[0])
	s.observe("s1", "h2", "Build better things.")
	s.Empty(s.embeds.take(), "once the embed is stored the recrawl skips")
}

// An embed job that never ran (queue lost it, handler exhausted retries)
// leaves the old embedding behind; the recrawl re-embeds until one lands.
func (s *EmbedSkipSuite) TestUnstoredEmbedKeepsReEmbedding() {
	s.firstLive()
	s.observe("s1", "h2", "Build better things.")
	s.Require().Len(s.embeds.take(), 1)
	// handler never stored it
	s.observe("s1", "h2", "Build better things.")
	s.Len(s.embeds.take(), 1)
}

func (s *EmbedSkipSuite) TestFanOutFieldChangeIsReEmbedded() {
	s.firstLive()
	s.enqueueWith("s1", "h1", "Build things.", "job", "KE")
	s.Require().NoError(s.proc.drain(s.ctx))
	jobs := s.embeds.take()
	s.Require().Len(jobs, 1, "country changed with the same content hash: fan-out must be redone")
	s.storeEmbedding(jobs[0])
	s.enqueueWith("s1", "h1", "Build things.", "job", "KE")
	s.Require().NoError(s.proc.drain(s.ctx))
	s.Empty(s.embeds.take())
}

// A row embedded before the freshness key existed has no key and is embedded
// once, then skipped.
func (s *EmbedSkipSuite) TestRowWithoutStoredKeyIsEmbeddedOnce() {
	s.firstLive()
	s.Require().NoError(s.product.Exec(`UPDATE opportunities SET embedded_content_hash=NULL`).Error)
	s.observe("s1", "h1", "Build things.")
	jobs := s.embeds.take()
	s.Require().Len(jobs, 1)
	s.storeEmbedding(jobs[0])
	s.observe("s1", "h1", "Build things.")
	s.Empty(s.embeds.take())
}

// A payload without a key (queued before the column existed) stores the
// vector and leaves the stored key unchanged.
func (s *EmbedSkipSuite) TestSetEmbeddingWithoutKeyKeepsStoredKey() {
	s.firstLive()
	var before string
	s.Require().NoError(s.product.Raw(`SELECT embedded_content_hash FROM opportunities`).Scan(&before).Error)
	s.Require().NotEmpty(before)
	vec := make([]float32, 1024)
	vec[1] = 1
	s.Require().NoError(s.store.SetEmbedding(s.ctx, s.canonicalID(), vec, ""))
	var after string
	s.Require().NoError(s.product.Raw(`SELECT embedded_content_hash FROM opportunities`).Scan(&after).Error)
	s.Equal(before, after)
}

// acceptFutureDated runs one crawl of a board that dates its listing in the
// future through the crawler's accept step, as of now, and queues it.
func (s *EmbedSkipSuite) acceptFutureDated(now time.Time) {
	_, file, _, ok := runtime.Caller(0)
	s.Require().True(ok)
	kinds, err := opportunity.LoadFromDir(filepath.Join(filepath.Dir(file), "..", "..", "..", "definitions", "opportunity-kinds"))
	s.Require().NoError(err)
	future := time.Date(2027, 11, 30, 0, 0, 0, 0, time.UTC)
	src := &domain.Source{Type: domain.SourceAPI, Country: "KE", Language: "en", Kinds: []string{"job"}, BaseURL: "https://s1.example.com/"}
	src.ID = "s1"
	res := crawlaccept.Accept(crawlaccept.Input{
		Opp: domain.ExternalOpportunity{
			Kind: "job", Title: "Backend Engineer", IssuingEntity: "Acme", ExternalID: "e1",
			Description: "This is a long enough description for the verify gate to accept the job posting fully.",
			ApplyURL:    "https://jobs.example.com/postings/1", LocationText: "Nairobi", PostedAt: &future,
		},
		Source: src, Kinds: kinds, Now: func() time.Time { return now },
	})
	s.Require().Nil(res.Rejected)
	s.Require().NotNil(res.Accepted)
	s.seq++
	variant := fmt.Sprintf("v%d", s.seq)
	res.Accepted.VariantID = variant
	body, err := json.Marshal(eventsv1.NewEnvelope(eventsv1.TopicVariantsIngested, *res.Accepted))
	s.Require().NoError(err)
	s.Require().NoError(s.store.Enqueue(s.ctx, jobqueue.EnqueueRequest{
		VariantID: variant, SourceID: "s1", IdempotencyKey: variant, Payload: body,
	}))
	s.Require().NoError(s.proc.drain(s.ctx))
}

// A board that keeps dating its listing in the future: crawled on two
// days, the crawler's accept and the worker's merge store the first read
// time and keep it, and the second day's crawl is not re-embedded.
func (s *EmbedSkipSuite) TestFutureDatedListingKeepsItsDateAndEmbedding() {
	day1 := time.Now().UTC().Add(-48 * time.Hour).Truncate(time.Second)
	s.acceptFutureDated(day1)
	jobs := s.embeds.take()
	s.Require().Len(jobs, 1, "a new listing is embedded")
	s.storeEmbedding(jobs[0])
	posted := func() (col time.Time, attr string) {
		s.Require().NoError(s.product.Raw(`SELECT posted_at FROM opportunities`).Scan(&col).Error)
		s.Require().NoError(s.product.Raw(`SELECT attributes->>'posted_at' FROM opportunities`).Scan(&attr).Error)
		return col.UTC(), attr
	}
	col, attr := posted()
	s.True(day1.Equal(col), "the future date is clamped to the first read time, got %s", col)
	s.Equal(day1.Format(time.RFC3339), attr)

	s.acceptFutureDated(day1.Add(24 * time.Hour))
	s.Empty(s.embeds.take(), "the next day's crawl changes nothing embedded")
	col, attr = posted()
	s.True(day1.Equal(col), "the stored date does not move forward, got %s", col)
	s.Equal(day1.Format(time.RFC3339), attr, "the attribute agrees with the column")
}
