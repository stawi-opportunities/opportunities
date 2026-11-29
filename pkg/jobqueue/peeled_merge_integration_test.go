//go:build integration

package jobqueue_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	eventsv1 "github.com/stawi-opportunities/opportunities/pkg/events/v1"
	"github.com/stawi-opportunities/opportunities/pkg/jobqueue"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

// With inline peel off, a recrawl brings the unpeeled description back. It
// must not overwrite a row the backfill already peeled: the full text is
// longer, so the "longer description wins" merge would put the paywalled
// application instructions back on the public description.
func TestComplete_RecrawlKeepsThePeeledDescription(t *testing.T) {
	for _, tc := range []struct {
		name, mark string
	}{
		{name: "peeled by the backfill", mark: "ok"},
		{name: "peeled inline before (no marker)", mark: ""},
	} {
		t.Run(tc.name, func(t *testing.T) { recrawlKeepsPeeled(t, tc.mark) })
	}
}

func recrawlKeepsPeeled(t *testing.T, peelMark string) {
	ctx := context.Background()
	sqlDB := testhelpers.PostgresContainerNoMigrate(t, ctx)
	db, err := gorm.Open(postgres.New(postgres.Config{Conn: sqlDB}), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.Exec(testSchema).Error)
	pool := func(context.Context, bool) *gorm.DB { return db }
	producer := jobqueue.NewProducer(pool, 100)
	consumer := jobqueue.New(pool)

	public := strings.Repeat("Build and run the platform services. ", 4)
	full := public + "To apply, email jobs@example.test with your CV."
	n := 0
	ingest := func(desc, how string) {
		t.Helper()
		n++
		variant := "variant-" + string(rune('a'+n))
		body, err := json.Marshal(eventsv1.NewEnvelope(eventsv1.TopicVariantsIngested, eventsv1.VariantIngestedV1{
			VariantID: variant, SourceID: "source-1", HardKey: "job-1", Kind: "job", Title: "Engineer", ApplyURL: "https://example.test/apply", ScrapedAt: time.Now().UTC(),
		}))
		require.NoError(t, err)
		require.NoError(t, producer.Enqueue(ctx, jobqueue.EnqueueRequest{VariantID: variant, SourceID: "source-1", IdempotencyKey: variant, Payload: body}))
		items, err := consumer.Claim(ctx, "worker", 10, time.Minute)
		require.NoError(t, err)
		require.Len(t, items, 1)
		_, err = consumer.Complete(ctx, items[0], jobqueue.Canonical{
			CandidateID: "canonical-1", HardKey: "job-1", Kind: "job", SourceID: "source-1", Title: "Engineer",
			ApplyURL: "https://example.test/apply", SeenAt: time.Now().UTC(),
			Description: desc, HowToApply: how,
			Attributes: map[string]any{"description": desc, "content_hash": "h" + variant},
		})
		require.NoError(t, err)
	}
	row := func() (desc, attrDesc, how, mark string) {
		t.Helper()
		require.NoError(t, sqlDB.QueryRow(`SELECT COALESCE(description,''), COALESCE(attributes->>'description',''),
			COALESCE(how_to_apply,''), COALESCE(attributes->>'how_to_apply_peel','') FROM opportunities WHERE canonical_id='canonical-1'`).
			Scan(&desc, &attrDesc, &how, &mark))
		return
	}

	// First crawl: unpeeled.
	ingest(full, "")
	desc, _, how, _ := row()
	require.Equal(t, full, desc)
	require.Empty(t, how)

	// It gets peeled (the backfill's write, howtoapply.writeSplit, sets the
	// marker; an earlier inline peel left none).
	_, err = sqlDB.Exec(`UPDATE opportunities SET description=$2, how_to_apply=$3,
		attributes = attributes || jsonb_build_object('description', $2::text) ||
			CASE WHEN $4::text = '' THEN '{}'::jsonb ELSE jsonb_build_object('how_to_apply_peel', $4::text) END
		WHERE canonical_id=$1`, "canonical-1", public, "To apply, email jobs@example.test with your CV.", peelMark)
	require.NoError(t, err)

	// Recrawl with the full description and no inline peel.
	ingest(full, "")
	desc, attrDesc, how, mark := row()
	require.Equal(t, public, desc, "recrawl must not restore the paywalled instructions")
	require.Equal(t, public, attrDesc, "nor in attributes.description")
	require.Equal(t, "To apply, email jobs@example.test with your CV.", how)
	require.Equal(t, peelMark, mark, "the marker is unchanged, so the backfill does not re-peel it")

	// A listing that arrives already peeled (connector or inline peel) still
	// updates as before.
	longer := public + "Now also on-call."
	ingest(longer, "Apply via the portal and email jobs@example.test.")
	desc, attrDesc, how, _ = row()
	require.Equal(t, longer, desc)
	require.Equal(t, longer, attrDesc)
	require.Equal(t, "Apply via the portal and email jobs@example.test.", how)
}
