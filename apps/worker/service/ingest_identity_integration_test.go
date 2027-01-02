//go:build integration

package service

import (
	"context"
	"encoding/json"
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
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

// Crawler accept → crawl queue → worker → product catalog, as deployed: a
// board without a country of its own stores the country its location text
// names, a country name is stored as its code, and the same listing on two
// boards is one canonical with two lineage rows.
func TestIngest_CountryAndCrossSourceIdentity(t *testing.T) {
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

	sources := map[string]*domain.Source{}
	for id, country := range map[string]string{"global": "", "board-ke": "KE", "board-za": "ZA"} {
		src := &domain.Source{BaseModel: domain.BaseModel{ID: id}, Type: domain.SourceGenericHTML,
			BaseURL: "https://" + id + ".example.com", Status: domain.SourceActive, Country: country, Language: "en"}
		require.NoError(t, crawl.Create(src).Error)
		sources[id] = src
	}
	normalizer := normalize.New(geocode.New())
	ingest := func(source string, opp domain.ExternalOpportunity) {
		t.Helper()
		opp.Kind = "job"
		opp.Description = "A long enough description of the role and what it involves."
		res := crawlaccept.Accept(crawlaccept.Input{Opp: opp, Source: sources[source], Normalizer: normalizer})
		require.NotNil(t, res.Accepted)
		id := res.Accepted.VariantID
		body, err := json.Marshal(eventsv1.NewEnvelope(eventsv1.TopicVariantsIngested, *res.Accepted))
		require.NoError(t, err)
		require.NoError(t, store.Enqueue(ctx, jobqueue.EnqueueRequest{
			VariantID: id, SourceID: source, IdempotencyKey: id, Payload: body,
		}))
	}

	ingest("global", domain.ExternalOpportunity{ExternalID: "g1", Title: "Data Engineer (m/w/d)", IssuingEntity: "Zalando SE",
		LocationText: "Berlin", ApplyURL: "https://global.example.com/jobs/g1"})
	ingest("board-ke", domain.ExternalOpportunity{ExternalID: "k1", Title: "Data Engineer (f/m/x)", IssuingEntity: "Zalando",
		LocationText: "Berlin, Germany", ApplyURL: "https://board-ke.example.com/jobs/k1"})
	ingest("board-za", domain.ExternalOpportunity{ExternalID: "z1", Title: "Teller", IssuingEntity: "Bank",
		LocationText: "Johannesburg", AnchorLocation: &domain.Location{Country: "SOUTH AFRICA"},
		ApplyURL: "https://board-za.example.com/jobs/z1"})
	// The same opening posted twice on one board (same employer, title and
	// place) is shown once.
	ingest("board-za", domain.ExternalOpportunity{ExternalID: "z2", Title: "Teller", IssuingEntity: "Bank",
		LocationText: "Johannesburg", ApplyURL: "https://board-za.example.com/jobs/z2"})

	proc := NewPostgresProcessor(store, "w", 10, 1, time.Second, time.Minute, 3)
	require.NoError(t, proc.drain(ctx))

	type row struct {
		CanonicalID, Title, Country string
		City                        *string
		Sources                     int
	}
	var rows []row
	require.NoError(t, product.Raw(`SELECT o.canonical_id, o.title, o.country, o.city,
			(SELECT count(*) FROM opportunity_sources os WHERE os.canonical_id = o.canonical_id) AS sources
		FROM opportunities o ORDER BY o.title, o.canonical_id`).Scan(&rows).Error)
	require.Len(t, rows, 2, "the Berlin listing on two boards is one canonical; the teller posted twice is one")
	require.Equal(t, "DE", rows[0].Country)
	require.NotNil(t, rows[0].City)
	require.Equal(t, "Berlin", *rows[0].City)
	require.Equal(t, 2, rows[0].Sources)
	require.Equal(t, "Teller", rows[1].Title)
	require.Equal(t, "ZA", rows[1].Country)
	require.Equal(t, 2, rows[1].Sources)
}
