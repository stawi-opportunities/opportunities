//go:build integration

package jobqueue_test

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

// A re-crawl by the cleaning ingest sends no deadline and no placeholder
// region. The merge must not keep the stale board values the old ingest
// stored (a COALESCE would), or they outlive the data fixture: a stale
// crawl-day + 30 deadline later expires a live listing.
func TestComplete_ReCrawlClearsStoredBoardPlaceholders(t *testing.T) {
	ctx := context.Background()
	g, err := gorm.Open(postgres.New(postgres.Config{Conn: testhelpers.PostgresContainer(t, ctx)}), &gorm.Config{})
	require.NoError(t, err)
	store := jobqueue.New(func(context.Context, bool) *gorm.DB { return g })

	n := 0
	ingest := func(canonical string, seen time.Time, c jobqueue.Canonical) {
		t.Helper()
		n++
		vid := canonical + "-v" + string(rune('0'+n))
		body, mErr := json.Marshal(eventsv1.NewEnvelope(eventsv1.TopicVariantsIngested, eventsv1.VariantIngestedV1{
			VariantID: vid, SourceID: "s1", ExternalID: canonical, HardKey: "hk-" + canonical, Kind: "job",
			Title: "Role", ApplyURL: "https://x.test/" + canonical, ScrapedAt: seen,
		}))
		require.NoError(t, mErr)
		require.NoError(t, store.Enqueue(ctx, jobqueue.EnqueueRequest{VariantID: vid, SourceID: "s1", IdempotencyKey: vid, Payload: body}))
		items, cErr := store.Claim(ctx, "w", 1, time.Minute)
		require.NoError(t, cErr)
		require.Len(t, items, 1)
		c.CandidateID, c.HardKey, c.Kind, c.SourceID, c.ExternalID = canonical, "hk-"+canonical, "job", "s1", canonical
		c.Title, c.ApplyURL, c.SeenAt = "Role", "https://x.test/"+canonical, seen
		_, cErr = store.Complete(ctx, items[0], c)
		require.NoError(t, cErr)
	}
	type row struct {
		Deadline *time.Time
		Country  *string
		Region   *string
		Attrs    string
	}
	load := func(id string) (row, map[string]any) {
		t.Helper()
		var r row
		require.NoError(t, g.Raw(`SELECT deadline, country, region, attributes::text AS attrs FROM opportunities WHERE canonical_id = ?`, id).Scan(&r).Error)
		var attrs map[string]any
		require.NoError(t, json.Unmarshal([]byte(r.Attrs), &attrs))
		return r, attrs
	}

	day1 := time.Date(2026, 11, 28, 13, 0, 0, 0, time.UTC)
	day2 := day1.AddDate(0, 0, 1)
	synthetic := time.Date(2026, 12, 28, 0, 0, 0, 0, time.UTC)
	real := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)

	// Stored by the old ingest: Andorra and crawl day + 30.
	ingest("bm", day1, jobqueue.Canonical{Country: "AD", Region: "Andorra", Deadline: &synthetic,
		Attributes: map[string]any{"deadline": synthetic.Format(time.RFC3339), "region": "Andorra", "country": "AD"}})
	ingest("real", day1, jobqueue.Canonical{Country: "KE", Region: "Nairobi", Deadline: &real,
		Attributes: map[string]any{"deadline": real.Format(time.RFC3339), "region": "Nairobi"}})

	// Re-crawled by the cleaning ingest the next day.
	ingest("bm", day2, jobqueue.Canonical{Country: "KE", BoardDefaultDeadline: true, Attributes: map[string]any{"country": "KE"}})
	ingest("real", day2, jobqueue.Canonical{Country: "KE", BoardDefaultDeadline: true, Attributes: map[string]any{}})
	// Another board's matching date is not touched: the rule is per source.
	ingest("other", day1, jobqueue.Canonical{Country: "KE", Deadline: &synthetic, Attributes: map[string]any{"deadline": synthetic.Format(time.RFC3339)}})
	ingest("other", day2, jobqueue.Canonical{Country: "KE", Attributes: map[string]any{}})

	bm, bmAttrs := load("bm")
	require.Nil(t, bm.Deadline, "the stored board default is cleared")
	require.NotContains(t, bmAttrs, "deadline")
	require.Equal(t, "KE", *bm.Country)
	require.Nil(t, bm.Region, "a placeholder region is not kept once the country is real")
	require.NotContains(t, bmAttrs, "region")

	o, oAttrs := load("other")
	require.NotNil(t, o.Deadline, "a source that does not stamp defaults keeps its deadline")
	require.Equal(t, synthetic.Format(time.RFC3339), oAttrs["deadline"])

	r, rAttrs := load("real")
	require.NotNil(t, r.Deadline, "a real deadline survives a crawl that omits it")
	require.True(t, real.Equal(*r.Deadline))
	require.Equal(t, real.Format(time.RFC3339), rAttrs["deadline"])
	require.Equal(t, "Nairobi", *r.Region)
}
