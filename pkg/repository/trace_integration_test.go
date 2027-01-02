//go:build integration

package repository_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/dataguard"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	eventsv1 "github.com/stawi-opportunities/opportunities/pkg/events/v1"
	"github.com/stawi-opportunities/opportunities/pkg/jobqueue"
	"github.com/stawi-opportunities/opportunities/pkg/repository"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

// The trace walks crawl_jobs -> job_ingest_queue (crawl DB) -> identities and
// opportunities (product DB). In the split topology no table of one side
// exists on the other, so a cross-database join fails; the repository must
// read each side from its own database.
func TestTrace_SplitDatabases(t *testing.T) {
	ctx := context.Background()
	open := func() *gorm.DB {
		g, err := gorm.Open(postgres.New(postgres.Config{Conn: testhelpers.PostgresContainerNoMigrate(t, ctx)}), &gorm.Config{})
		require.NoError(t, err)
		return g
	}
	crawl, product := open(), open()
	require.NoError(t, crawl.AutoMigrate(&domain.Source{}, &domain.CrawlJob{}, &domain.CrawlRun{}, &jobqueue.QueueRecord{},
		&jobqueue.IngestEventRecord{}, &jobqueue.CatalogCommandRecord{}, &jobqueue.ClosedSourceParkRecord{}, &jobqueue.UnobservedListingRecord{}, &dataguard.Record{}))
	require.NoError(t, product.AutoMigrate(&jobqueue.OpportunityRecord{}, &jobqueue.OpportunityIdentityRecord{},
		&jobqueue.OpportunityDedupeKeyRecord{}, &jobqueue.OpportunityListingKeyRecord{}, &jobqueue.OpportunitySourceRecord{}, &jobqueue.SourceSweepRecord{}, &dataguard.Record{}))
	crawlDB := func(context.Context, bool) *gorm.DB { return crawl }
	productDB := func(context.Context, bool) *gorm.DB { return product }
	store := jobqueue.New(crawlDB).WithProductDB(productDB)

	require.NoError(t, crawl.Create(&domain.Source{BaseModel: domain.BaseModel{ID: "src"}, Type: domain.SourceGenericHTML,
		BaseURL: "https://src.example.com", Status: domain.SourceActive}).Error)
	ingest := func(ext, hardKey string, complete bool) {
		body, err := json.Marshal(eventsv1.NewEnvelope(eventsv1.TopicVariantsIngested, eventsv1.VariantIngestedV1{
			VariantID: "v-" + ext, SourceID: "src", ExternalID: ext, HardKey: hardKey, Kind: "job",
			Title: "Engineer", ApplyURL: "https://x.test/" + ext, ScrapedAt: time.Now().UTC()}))
		require.NoError(t, err)
		require.NoError(t, store.Enqueue(ctx, jobqueue.EnqueueRequest{VariantID: "v-" + ext, SourceID: "src", IdempotencyKey: "k-" + ext, Payload: body}))
		if !complete {
			return
		}
		items, err := store.Claim(ctx, "w", 1, time.Minute)
		require.NoError(t, err)
		require.Len(t, items, 1)
		_, err = store.Complete(ctx, items[0], jobqueue.Canonical{CandidateID: "c-" + ext, HardKey: hardKey, Kind: "job",
			SourceID: "src", ExternalID: ext, Title: "Engineer", ApplyURL: "https://x.test/" + ext,
			SeenAt: time.Now().UTC(), Attributes: map[string]any{}})
		require.NoError(t, err)
	}
	ingest("a", "hk-a", true)  // published: has a canonical and a slug
	ingest("b", "hk-b", false) // queued: no canonical yet

	var slug string
	require.NoError(t, product.Raw(`SELECT o.slug FROM opportunities o JOIN opportunity_identities oi ON oi.canonical_id = o.canonical_id
		WHERE oi.hard_key = 'hk-a'`).Scan(&slug).Error)
	require.NotEmpty(t, slug)

	repo := repository.NewTraceRepository(crawlDB).WithProductDB(productDB)

	tl, err := repo.VariantTimeline(ctx, "v-a")
	require.NoError(t, err)
	require.NotNil(t, tl)
	require.Equal(t, "hk-a", tl.HardKey)
	require.Equal(t, slug, tl.OpportunitySlug)
	require.Equal(t, repository.SourceTrace{ID: "src", Type: string(domain.SourceGenericHTML)}, tl.Source)
	require.Equal(t, "processed", tl.CurrentStage)

	tl, err = repo.VariantTimeline(ctx, "v-b")
	require.NoError(t, err)
	require.NotNil(t, tl)
	require.Empty(t, tl.OpportunitySlug, "a variant without a canonical has no slug")

	tl, err = repo.VariantTimeline(ctx, "v-missing")
	require.NoError(t, err)
	require.Nil(t, tl)

	vs, err := repo.OpportunityVariants(ctx, slug)
	require.NoError(t, err)
	require.Len(t, vs, 1)
	require.Equal(t, "v-a", vs[0].VariantID)
	require.Equal(t, "src", vs[0].Source.ID)

	vs, err = repo.OpportunityVariants(ctx, "no-such-slug")
	require.NoError(t, err)
	require.Empty(t, vs)
	require.NotNil(t, vs, "an unknown slug answers an empty list, not null")
}
