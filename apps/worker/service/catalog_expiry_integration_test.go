//go:build integration

package service

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/pitabwire/frame/v3"
	"github.com/pitabwire/frame/v3/frametests"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/background"
	"github.com/stawi-opportunities/opportunities/pkg/dataguard"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	eventsv1 "github.com/stawi-opportunities/opportunities/pkg/events/v1"
	"github.com/stawi-opportunities/opportunities/pkg/jobqueue"
	"github.com/stawi-opportunities/opportunities/pkg/repository"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

// H7: registered the way cmd/main.go registers it, the worker's expiry loop
// takes down a listing its source stopped showing (no complete pass, so no
// reconcile, ever covers it), while the source's fresh listings stay.
func TestBackgroundLoops_ExpiryHidesAVanishedListing(t *testing.T) {
	ctx := context.Background()
	open := func() *gorm.DB {
		g, err := gorm.Open(postgres.New(postgres.Config{Conn: testhelpers.PostgresContainerNoMigrate(t, ctx)}), &gorm.Config{})
		require.NoError(t, err)
		return g
	}
	crawl, product := open(), open()
	require.NoError(t, crawl.AutoMigrate(&domain.Source{}, &domain.CrawlRun{}, &jobqueue.QueueRecord{}, &jobqueue.IngestEventRecord{}, &jobqueue.CatalogCommandRecord{}, &jobqueue.ClosedSourceParkRecord{}, &jobqueue.UnobservedListingRecord{}, &repository.SeedRetirement{}, &dataguard.Record{}))
	require.NoError(t, product.AutoMigrate(&jobqueue.OpportunityRecord{}, &jobqueue.OpportunityIdentityRecord{}, &jobqueue.OpportunityDedupeKeyRecord{}, &jobqueue.OpportunityListingKeyRecord{}, &jobqueue.OpportunitySourceRecord{}, &jobqueue.SourceSweepRecord{}, &dataguard.Record{}))
	store := jobqueue.New(func(context.Context, bool) *gorm.DB { return crawl }).
		WithProductDB(func(context.Context, bool) *gorm.DB { return product })
	require.NoError(t, crawl.Create(&domain.Source{
		BaseModel: domain.BaseModel{ID: "s1"}, Type: domain.SourceGenericHTML,
		BaseURL: "https://s1.example.com", Status: domain.SourceActive,
	}).Error)

	now := time.Now().UTC()
	observe := func(key string, seenAt time.Time) {
		body, err := json.Marshal(eventsv1.NewEnvelope(eventsv1.TopicVariantsIngested, eventsv1.VariantIngestedV1{
			VariantID: "v-" + key, SourceID: "s1", ExternalID: key, HardKey: "hk-" + key,
			Kind: "job", Title: "Engineer " + key, ApplyURL: "https://x.test/" + key, ScrapedAt: seenAt,
		}))
		require.NoError(t, err)
		require.NoError(t, store.Enqueue(ctx, jobqueue.EnqueueRequest{
			VariantID: "v-" + key, SourceID: "s1", IdempotencyKey: "k-" + key, Payload: body,
		}))
		items, err := store.Claim(ctx, "seed", 1, time.Minute)
		require.NoError(t, err)
		require.Len(t, items, 1)
		_, err = store.Complete(ctx, items[0], jobqueue.Canonical{
			CandidateID: "c-" + key, HardKey: "hk-" + key, Kind: "job", SourceID: "s1", ExternalID: key,
			Title: "Engineer " + key, ApplyURL: "https://x.test/" + key, SeenAt: seenAt, Attributes: map[string]any{},
		})
		require.NoError(t, err)
	}
	observe("closed", now.Add(-9*24*time.Hour))
	for _, k := range []string{"a", "b", "c", "d"} {
		observe(k, now.Add(-time.Hour))
	}
	for _, started := range []time.Time{now.Add(-4 * 24 * time.Hour), now.Add(-2 * time.Hour)} {
		require.NoError(t, crawl.Exec(`INSERT INTO crawl_runs (id, source_id, status, started_at, completed_at, jobs_found)
			VALUES (?, 's1', 'completed', ?, ?, 4)`, "run-"+started.Format("150405.000"), started, started.Add(time.Minute)).Error)
	}

	t.Setenv("OTEL_TRACES_EXPORTER", "none")
	runCtx, cancel := context.WithCancel(ctx)
	t.Cleanup(cancel)
	runCtx, svc := frame.NewServiceWithContext(runCtx, frame.WithName("worker-expiry-test"), frametests.WithNoopDriver())
	t.Cleanup(func() { svc.Stop(runCtx) })
	proc := NewPostgresProcessor(store, "w", 10, 2, 50*time.Millisecond, time.Minute, 3).WithService(svc)
	commands := NewCatalogCommandRunner(store, 50*time.Millisecond)
	expiry := NewCatalogExpiry(store, jobqueue.DefaultExpiryPolicy(), 50*time.Millisecond)
	expiry.firstDelay = func(time.Duration) time.Duration { return 0 }
	loops := BackgroundLoops(proc, commands, expiry, nil)
	require.Equal(t, []string{"ingest-drain", "catalog-commands", "catalog-expiry"}, background.Names(loops...))
	svc.Init(runCtx, background.Option(loops...))
	go func() { _ = svc.Run(runCtx, "") }()

	require.Eventually(t, func() bool {
		var visible []string
		if err := product.Raw(`SELECT canonical_id FROM opportunities WHERE hidden=false ORDER BY canonical_id`).Scan(&visible).Error; err != nil {
			return false
		}
		return len(visible) == 4 && visible[0] == "c-a"
	}, 20*time.Second, 50*time.Millisecond, "the expiry loop hides the closed listing and only it")
	var reason string
	require.NoError(t, product.Raw(`SELECT hidden_reason FROM opportunities WHERE canonical_id='c-closed'`).Scan(&reason).Error)
	require.Equal(t, "not seen on its source for too long", reason)
}
