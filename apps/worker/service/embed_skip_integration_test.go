//go:build integration

package service

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/suite"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
	eventsv1 "github.com/stawi-opportunities/opportunities/pkg/events/v1"
	"github.com/stawi-opportunities/opportunities/pkg/jobqueue"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

type recordingEmbeds struct {
	mu   sync.Mutex
	jobs []eventsv1.OpportunityEmbedV1
}

func (r *recordingEmbeds) PublishEmbed(_ context.Context, job eventsv1.OpportunityEmbedV1) error {
	r.mu.Lock()
	defer r.mu.Unlock()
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
	s.Require().NoError(s.crawl.AutoMigrate(&domain.Source{}, &jobqueue.QueueRecord{}, &jobqueue.IngestEventRecord{}, &jobqueue.CatalogCommandRecord{}))
	s.Require().NoError(s.product.AutoMigrate(&jobqueue.OpportunityRecord{}, &jobqueue.OpportunityIdentityRecord{}, &jobqueue.OpportunitySourceRecord{}))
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
	s.seq++
	variant := fmt.Sprintf("v%d", s.seq)
	attrs := map[string]any{"description": description}
	if hash != "" {
		attrs["content_hash"] = hash
	}
	body, err := json.Marshal(eventsv1.NewEnvelope(eventsv1.TopicVariantsIngested, eventsv1.VariantIngestedV1{
		VariantID: variant, SourceID: source, ExternalID: "e1", HardKey: "job-1",
		Kind: "job", Title: "Engineer", ApplyURL: "https://x.test/e1", ScrapedAt: time.Now().UTC(),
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

func (s *EmbedSkipSuite) storeEmbedding() {
	vec := make([]float32, 1024)
	vec[0] = 1
	s.Require().NoError(s.store.SetEmbedding(s.ctx, s.canonicalID(), vec))
}

// firstLive publishes the listing and stores its embedding, as the embed
// handler would.
func (s *EmbedSkipSuite) firstLive() {
	s.observe("s1", "h1", "Build things.")
	s.Require().Len(s.embeds.take(), 1, "a new listing is embedded")
	s.storeEmbedding()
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

func (s *EmbedSkipSuite) TestNewSourceLineageIsEmbedded() {
	s.firstLive()
	s.observe("s2", "h1", "Build things.")
	s.Len(s.embeds.take(), 1, "a source with no stored hash for this listing")
}

func (s *EmbedSkipSuite) TestObservationWithoutHashIsEmbedded() {
	s.observe("s1", "", "Build things.")
	s.Require().Len(s.embeds.take(), 1)
	s.storeEmbedding()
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
