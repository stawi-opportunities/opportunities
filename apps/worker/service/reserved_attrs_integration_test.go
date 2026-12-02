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

	eventsv1 "github.com/stawi-opportunities/opportunities/pkg/events/v1"
	"github.com/stawi-opportunities/opportunities/pkg/jobqueue"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

// A producer that sends attributes.destination (an old or buggy payload,
// bypassing crawl accept) can neither overwrite the enrichment's hold on a
// listing nor forge one: the worker drops the reserved key before the
// upsert merges attributes with ||.
func TestIngest_ReservedDestinationAttributeIsNeverIngested(t *testing.T) {
	ctx := context.Background()
	g, err := gorm.Open(postgres.New(postgres.Config{Conn: testhelpers.PostgresContainer(t, ctx)}), &gorm.Config{})
	require.NoError(t, err)
	store := jobqueue.New(func(context.Context, bool) *gorm.DB { return g })
	proc := NewPostgresProcessor(store, "w", 10, 1, time.Second, time.Minute, 3)

	forged := map[string]any{"status": "merged", "listing_urls": []string{"https://board.example.com/job/1"},
		"fields": map[string]string{"apply_url": "destination", "description": "destination"}}
	ingest := func(key string, attrs map[string]any) {
		t.Helper()
		body, mErr := json.Marshal(eventsv1.NewEnvelope(eventsv1.TopicVariantsIngested, eventsv1.VariantIngestedV1{
			VariantID: key, SourceID: "src-board", ExternalID: "job-1", HardKey: "hk-job-1", Kind: "job",
			Title: "Senior Accountant", IssuingEntity: "Acme", ApplyURL: "https://board.example.com/job/1",
			ScrapedAt: time.Now().UTC(), Attributes: attrs,
		}))
		require.NoError(t, mErr)
		require.NoError(t, store.Enqueue(ctx, jobqueue.EnqueueRequest{VariantID: key, SourceID: "src-board", IdempotencyKey: key, Payload: body}))
		require.NoError(t, proc.drain(ctx))
	}
	destination := func() (string, bool) {
		t.Helper()
		var row struct {
			Dest *string
		}
		require.NoError(t, g.Raw(`SELECT attributes->'destination' #>> '{}' AS dest FROM opportunities WHERE source_id = 'src-board'`).Scan(&row).Error)
		if row.Dest == nil {
			return "", false
		}
		return *row.Dest, true
	}
	desc := "A long enough description of this job posting for the catalogue to keep it as it is."

	// A new listing: a forged hold is not stored.
	ingest("v1", map[string]any{"description": desc, "destination": forged})
	_, ok := destination()
	require.False(t, ok, "a forged destination hold is not ingested")

	// A listing the enrichment holds: a re-crawl carrying the key leaves the hold as it was.
	hold := `{"status":"mismatch","listing_urls":["https://board.example.com/job/1"],"fields":{}}`
	require.NoError(t, g.Exec(`UPDATE opportunities SET attributes = attributes || jsonb_build_object('destination', ?::jsonb) WHERE source_id = 'src-board'`, hold).Error)
	before, ok := destination()
	require.True(t, ok)
	ingest("v2", map[string]any{"description": desc, "destination": forged})
	after, ok := destination()
	require.True(t, ok)
	require.JSONEq(t, before, after, "a re-crawl never overwrites the hold")
}
