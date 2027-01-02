//go:build integration

package service

import (
	"context"
	"encoding/json"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/crawlaccept"
	"github.com/stawi-opportunities/opportunities/pkg/dataguard"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	eventsv1 "github.com/stawi-opportunities/opportunities/pkg/events/v1"
	"github.com/stawi-opportunities/opportunities/pkg/geocode"
	"github.com/stawi-opportunities/opportunities/pkg/jobqueue"
	"github.com/stawi-opportunities/opportunities/pkg/normalize"
	"github.com/stawi-opportunities/opportunities/pkg/opportunity"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

// Informal ads with no employer, a one-line text and a phone number go
// crawler accept → crawl queue → worker → product catalog against the real
// kind definitions, and land as live, categorised listings.
func TestIngest_InformalJobsWithoutEmployerReachTheCatalog(t *testing.T) {
	ctx := context.Background()
	open := func() *gorm.DB {
		g, err := gorm.Open(postgres.New(postgres.Config{Conn: testhelpers.PostgresContainerNoMigrate(t, ctx)}), &gorm.Config{})
		require.NoError(t, err)
		return g
	}
	crawl, product := open(), open()
	require.NoError(t, crawl.AutoMigrate(&domain.Source{}, &jobqueue.QueueRecord{}, &jobqueue.IngestEventRecord{}, &jobqueue.CatalogCommandRecord{}, &dataguard.Record{}))
	require.NoError(t, product.AutoMigrate(&jobqueue.OpportunityRecord{}, &jobqueue.OpportunityIdentityRecord{}, &jobqueue.OpportunityDedupeKeyRecord{}, &jobqueue.OpportunityListingKeyRecord{}, &jobqueue.OpportunitySourceRecord{}, &jobqueue.SourceSweepRecord{}, &dataguard.Record{}))
	store := jobqueue.New(func(context.Context, bool) *gorm.DB { return crawl }).
		WithProductDB(func(context.Context, bool) *gorm.DB { return product })

	_, file, _, ok := runtime.Caller(0)
	require.True(t, ok)
	kinds, err := opportunity.LoadFromDir(filepath.Join(filepath.Dir(file), "..", "..", "..", "definitions", "opportunity-kinds"))
	require.NoError(t, err)

	src := &domain.Source{BaseModel: domain.BaseModel{ID: "classifieds-ke"}, Type: domain.SourceGenericHTML,
		BaseURL: "https://classifieds.example.com", Status: domain.SourceActive, Country: "KE", Language: "en", Kinds: []string{"job"}}
	require.NoError(t, crawl.Create(src).Error)
	normalizer := normalize.New(geocode.New())

	for _, opp := range []domain.ExternalOpportunity{
		{Kind: "job", Title: "Mpishi anahitajika", Description: "Tunatafuta mpishi Nairobi, mshahara 15,000, piga 0712345678",
			SourceURL: "https://classifieds.example.com/ads/1", AnchorLocation: &domain.Location{City: "Nairobi", Country: "KE"},
			AmountMin: 15000, AmountMax: 15000, Currency: "Ksh"},
		{Kind: "job", Title: "Watchman", Description: "Watchman needed, night shift, Kisumu",
			SourceURL: "https://classifieds.example.com/ads/2", AnchorLocation: &domain.Location{City: "Kisumu", Country: "KE"}},
	} {
		res := crawlaccept.Accept(crawlaccept.Input{Opp: opp, Source: src, Kinds: kinds, Normalizer: normalizer})
		require.Nil(t, res.Rejected, "%s rejected: %+v", opp.Title, res.Rejected)
		id := res.Accepted.VariantID
		body, err := json.Marshal(eventsv1.NewEnvelope(eventsv1.TopicVariantsIngested, *res.Accepted))
		require.NoError(t, err)
		require.NoError(t, store.Enqueue(ctx, jobqueue.EnqueueRequest{VariantID: id, SourceID: src.ID, IdempotencyKey: id, Payload: body}))
	}

	proc := NewPostgresProcessor(store, "w", 10, 1, time.Second, time.Minute, 3)
	require.NoError(t, proc.drain(ctx))

	type row struct {
		Title, Country, Status, Category, Currency string
		Employer                                   *string
		Hidden                                     bool
		AmountMin                                  float64
	}
	var rows []row
	require.NoError(t, product.Raw(`SELECT title, country, status, hidden, issuing_entity AS employer,
			coalesce(currency, '') AS currency, coalesce(amount_min, 0) AS amount_min,
			coalesce(attributes->'categories'->>0, '') AS category
		FROM opportunities ORDER BY title`).Scan(&rows).Error)
	require.Len(t, rows, 2)

	require.Equal(t, "Mpishi anahitajika", rows[0].Title)
	require.Equal(t, "hospitality", rows[0].Category)
	require.Equal(t, "KES", rows[0].Currency)
	require.InDelta(t, 15000, rows[0].AmountMin, 1e-9)

	require.Equal(t, "Watchman", rows[1].Title)
	require.Equal(t, "security", rows[1].Category)
	for _, r := range rows {
		require.Nil(t, r.Employer, "%s: no employer is stored as none", r.Title)
		require.Equal(t, "KE", r.Country)
		require.Equal(t, "active", r.Status)
		require.False(t, r.Hidden, "%s is live", r.Title)
	}
}

// A suspected scam is stored held (hidden, with the reason), stays held on
// the next crawl, and once a moderator releases it later crawls leave it
// live.
func TestIngest_SuspectedScamIsHeldUntilReleased(t *testing.T) {
	ctx := context.Background()
	open := func() *gorm.DB {
		g, err := gorm.Open(postgres.New(postgres.Config{Conn: testhelpers.PostgresContainerNoMigrate(t, ctx)}), &gorm.Config{})
		require.NoError(t, err)
		return g
	}
	crawl, product := open(), open()
	require.NoError(t, crawl.AutoMigrate(&domain.Source{}, &jobqueue.QueueRecord{}, &jobqueue.IngestEventRecord{}, &jobqueue.CatalogCommandRecord{}, &dataguard.Record{}))
	require.NoError(t, product.AutoMigrate(&jobqueue.OpportunityRecord{}, &jobqueue.OpportunityIdentityRecord{}, &jobqueue.OpportunityDedupeKeyRecord{}, &jobqueue.OpportunityListingKeyRecord{}, &jobqueue.OpportunitySourceRecord{}, &jobqueue.SourceSweepRecord{}, &dataguard.Record{}))
	store := jobqueue.New(func(context.Context, bool) *gorm.DB { return crawl }).
		WithProductDB(func(context.Context, bool) *gorm.DB { return product })
	_, file, _, ok := runtime.Caller(0)
	require.True(t, ok)
	kinds, err := opportunity.LoadFromDir(filepath.Join(filepath.Dir(file), "..", "..", "..", "definitions", "opportunity-kinds"))
	require.NoError(t, err)
	src := &domain.Source{BaseModel: domain.BaseModel{ID: "classifieds-ke"}, Type: domain.SourceGenericHTML,
		BaseURL: "https://classifieds.example.com", Status: domain.SourceActive, Country: "KE", Language: "en", Kinds: []string{"job"}}
	require.NoError(t, crawl.Create(src).Error)
	normalizer := normalize.New(geocode.New())
	proc := NewPostgresProcessor(store, "w", 10, 1, time.Second, time.Minute, 3)

	crawlOnce := func() {
		t.Helper()
		res := crawlaccept.Accept(crawlaccept.Input{Opp: domain.ExternalOpportunity{
			Kind: "job", Title: "House help needed", ExternalID: "scam-1",
			Description: "House help needed in Kileleshwa, good pay. Registration fee Ksh 500 on interview day.",
			SourceURL:   "https://classifieds.example.com/ads/scam-1", AnchorLocation: &domain.Location{City: "Nairobi", Country: "KE"},
		}, Source: src, Kinds: kinds, Normalizer: normalizer})
		require.Nil(t, res.Rejected)
		id := res.Accepted.VariantID
		body, err := json.Marshal(eventsv1.NewEnvelope(eventsv1.TopicVariantsIngested, *res.Accepted))
		require.NoError(t, err)
		require.NoError(t, store.Enqueue(ctx, jobqueue.EnqueueRequest{VariantID: id, SourceID: src.ID, IdempotencyKey: id, Payload: body}))
		require.NoError(t, proc.drain(ctx))
	}
	state := func() (bool, string) {
		t.Helper()
		var row struct {
			Hidden       bool
			HiddenReason *string
		}
		require.NoError(t, product.Raw(`SELECT hidden, hidden_reason FROM opportunities`).Scan(&row).Error)
		if row.HiddenReason == nil {
			return row.Hidden, ""
		}
		return row.Hidden, *row.HiddenReason
	}

	crawlOnce()
	hidden, reason := state()
	require.True(t, hidden, "a suspected scam is not published")
	require.Equal(t, "held: suspected scam (fee)", reason)

	crawlOnce()
	hidden, _ = state()
	require.True(t, hidden, "a crawl does not release a held listing")

	// The moderator's unhide (apps/api jobs_admin) releases it for good.
	require.NoError(t, product.Exec(`UPDATE opportunities SET hidden=false, hidden_reason=NULL`).Error)
	crawlOnce()
	hidden, reason = state()
	require.False(t, hidden, "a released listing stays live: %s", reason)
}
