//go:build integration

package service

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/dataguard"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	eventsv1 "github.com/stawi-opportunities/opportunities/pkg/events/v1"
	"github.com/stawi-opportunities/opportunities/pkg/jobqueue"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

// The ingest item is durably enqueued whatever the inline peel does: with
// peeling off (the default) and when the model errors, the listing lands in
// job_ingest_queue with its full description and no how_to_apply, and the
// crawl message succeeds (no redelivery).
func TestCrawlRequest_PeelNeverBlocksTheIngestItem(t *testing.T) {
	ctx := context.Background()
	g, err := gorm.Open(postgres.New(postgres.Config{Conn: testhelpers.PostgresContainerNoMigrate(t, ctx)}), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, g.AutoMigrate(&jobqueue.QueueRecord{}, &jobqueue.IngestEventRecord{}, &dataguard.Record{}))
	queue := jobqueue.NewProducer(func(context.Context, bool) *gorm.DB { return g }, 1000)

	cases := []struct {
		name      string
		inline    bool
		peelErr   error
		wantCalls int32
		wantHow   string
	}{
		{name: "inline off", inline: false, wantCalls: 0},
		{name: "inline on, model error", inline: true, peelErr: errors.New("inference timeout"), wantCalls: 1},
		{name: "inline on, model ok", inline: true, wantCalls: 1, wantHow: "Email apply@example.test"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.NoError(t, g.Exec(`TRUNCATE job_ingest_queue, job_ingest_events`).Error)
			peeler := &countingPeeler{err: tc.peelErr}
			listing := peelTestListing()
			err := runPeelCrawl(t, CrawlRequestDeps{IngestQueue: queue, HowToApply: peeler, HowToApplyInline: tc.inline},
				[]domain.ExternalOpportunity{listing})
			require.NoError(t, err, "the crawl message must not fail")
			require.Equal(t, tc.wantCalls, peeler.calls.Load())

			var payloads []string
			require.NoError(t, g.Raw(`SELECT payload::text FROM job_ingest_queue`).Scan(&payloads).Error)
			require.Len(t, payloads, 1, "the listing is enqueued exactly once")
			var env eventsv1.Envelope[eventsv1.VariantIngestedV1]
			require.NoError(t, json.Unmarshal([]byte(payloads[0]), &env))
			require.Equal(t, tc.wantHow, env.Payload.HowToApply)
			desc, _ := env.Payload.Attributes["description"].(string)
			if tc.wantHow == "" {
				require.Contains(t, desc, "apply@example.test", "unpeeled listings keep the full description for the backfill")
			} else {
				require.Equal(t, "Public details only", desc)
			}
		})
	}
}
