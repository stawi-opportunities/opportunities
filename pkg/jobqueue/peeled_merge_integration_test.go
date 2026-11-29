//go:build integration

package jobqueue_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	eventsv1 "github.com/stawi-opportunities/opportunities/pkg/events/v1"
	"github.com/stawi-opportunities/opportunities/pkg/howtoapply"
	"github.com/stawi-opportunities/opportunities/pkg/jobqueue"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

type peelHarness struct {
	t        *testing.T
	sqlDB    *sql.DB
	producer *jobqueue.Store
	consumer *jobqueue.Store
	n        int
}

func newPeelHarness(t *testing.T, mode jobqueue.UnpeeledMode) *peelHarness {
	t.Helper()
	ctx := context.Background()
	sqlDB := testhelpers.PostgresContainerNoMigrate(t, ctx)
	db, err := gorm.Open(postgres.New(postgres.Config{Conn: sqlDB}), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.Exec(testSchema).Error)
	pool := func(context.Context, bool) *gorm.DB { return db }
	return &peelHarness{t: t, sqlDB: sqlDB, producer: jobqueue.NewProducer(pool, 100),
		consumer: jobqueue.New(pool).WithUnpeeledMode(mode)}
}

// ingest delivers one crawl of the listing from source-1 with content hash.
func (h *peelHarness) ingest(desc, how, hash string) {
	t := h.t
	t.Helper()
	ctx := context.Background()
	h.n++
	variant := fmt.Sprintf("variant-%02d", h.n)
	body, err := json.Marshal(eventsv1.NewEnvelope(eventsv1.TopicVariantsIngested, eventsv1.VariantIngestedV1{
		VariantID: variant, SourceID: "source-1", HardKey: "job-1", Kind: "job", Title: "Engineer", ApplyURL: "https://example.test/apply", ScrapedAt: time.Now().UTC(),
	}))
	require.NoError(t, err)
	require.NoError(t, h.producer.Enqueue(ctx, jobqueue.EnqueueRequest{VariantID: variant, SourceID: "source-1", IdempotencyKey: variant, Payload: body}))
	items, err := h.consumer.Claim(ctx, "worker", 10, time.Minute)
	require.NoError(t, err)
	require.Len(t, items, 1)
	_, err = h.consumer.Complete(ctx, items[0], jobqueue.Canonical{
		CandidateID: "canonical-1", HardKey: "job-1", Kind: "job", SourceID: "source-1", ExternalID: "ext-1", Title: "Engineer",
		ApplyURL: "https://example.test/apply", SeenAt: time.Now().UTC(),
		Description: desc, HowToApply: how,
		Attributes: map[string]any{"description": desc, "content_hash": hash},
	})
	require.NoError(t, err)
}

type peelRow struct{ desc, attrDesc, how, raw, mark string }

func (h *peelHarness) row() peelRow {
	h.t.Helper()
	var r peelRow
	require.NoError(h.t, h.sqlDB.QueryRow(`SELECT COALESCE(description,''), COALESCE(attributes->>'description',''),
		COALESCE(how_to_apply,''), COALESCE(description_raw,''), COALESCE(attributes->>'how_to_apply_peel','')
		FROM opportunities WHERE canonical_id='canonical-1'`).Scan(&r.desc, &r.attrDesc, &r.how, &r.raw, &r.mark))
	return r
}

// peel applies what the backfill writes on success (howtoapply.writeSplit).
func (h *peelHarness) peel(public, how string) {
	h.t.Helper()
	_, err := h.sqlDB.Exec(`UPDATE opportunities SET description=$2, how_to_apply=$3, description_raw=NULL,
		attributes = attributes || jsonb_build_object('description', $2::text, 'how_to_apply_peel', 'ok')
		WHERE canonical_id=$1`, "canonical-1", public, how)
	require.NoError(h.t, err)
}

const (
	public    = "<p>Build and run the platform services.</p>"
	instr     = "To apply, email jobs@example.test with your CV."
	full      = public + "<p>" + instr + "</p>"
	edited    = "<p>Build and run the platform services, now fully remote.</p><p>To apply, email hr@example.test.</p>"
	newPublic = "<p>Build and run the platform services, now fully remote.</p>"
)

// The default mode: a new unpeeled listing never publishes its raw text, a
// peeled row keeps its peeled description across recrawls, and a source edit
// is stored privately and queued for a re-peel instead of being frozen out.
func TestComplete_PeelLifecycle(t *testing.T) {
	h := newPeelHarness(t, "")

	h.ingest(full, "", "h1")
	r := h.row()
	require.Equal(t, jobqueue.HeldPlaceholder, r.desc, "a new unpeeled listing is held")
	require.Equal(t, jobqueue.HeldPlaceholder, r.attrDesc, "in attributes too")
	require.Equal(t, full, r.raw, "the raw text waits privately")
	require.Equal(t, jobqueue.PeelPending, r.mark)

	h.ingest(full, "", "h1")
	require.Equal(t, jobqueue.HeldPlaceholder, h.row().desc, "a recrawl does not publish a held listing")

	h.peel(public, instr)
	h.ingest(full, "", "h1")
	r = h.row()
	require.Equal(t, public, r.desc, "an unchanged recrawl keeps the peeled description")
	require.Equal(t, public, r.attrDesc)
	require.Equal(t, instr, r.how)
	require.Empty(t, r.raw)
	require.Equal(t, jobqueue.PeelOK, r.mark, "and is not re-peeled")

	h.ingest(edited, "", "h2")
	r = h.row()
	require.Equal(t, public, r.desc, "an edit does not publish the unpeeled text")
	require.Equal(t, public, r.attrDesc)
	require.Equal(t, edited, r.raw, "the edited text waits privately")
	require.Equal(t, jobqueue.PeelStale, r.mark, "and is queued for a re-peel")
	require.Equal(t, instr, r.how, "the old instructions serve members until then")

	h.peel(newPublic, "To apply, email hr@example.test.")
	r = h.row()
	require.Equal(t, newPublic, r.desc, "the re-peel publishes the edit")
	require.Equal(t, jobqueue.PeelOK, r.mark)

	// A listing that arrives peeled (connector) merges as usual.
	longer := newPublic + "<p>On-call one week a month.</p>"
	h.ingest(longer, "Apply via the portal.", "h3")
	r = h.row()
	require.Equal(t, longer, r.desc)
	require.Equal(t, "Apply via the portal.", r.how)
}

func TestComplete_PublishModePublishesUnpeeledText(t *testing.T) {
	h := newPeelHarness(t, jobqueue.UnpeeledPublish)
	h.ingest(full, "", "h1")
	r := h.row()
	require.Equal(t, full, r.desc)
	require.Empty(t, r.raw)
	require.Empty(t, r.mark)
}

func TestComplete_ExcerptModePublishesTheOpening(t *testing.T) {
	h := newPeelHarness(t, jobqueue.UnpeeledExcerpt)
	long := "<p>" + strings.Repeat("Build and run the platform services. ", 20) + "</p><p>" + instr + "</p>"
	h.ingest(long, "", "h1")
	r := h.row()
	require.NotContains(t, r.desc, "jobs@example.test")
	require.True(t, strings.HasPrefix(r.desc, "<p>Build and run"), r.desc)
	require.Equal(t, long, r.raw)
	require.Equal(t, jobqueue.PeelPending, r.mark)
}

// A source edit gives the row a fresh start with the backfill: the failure
// count and cooldown, and the unavailable stamp and count, all go, so the new
// text is peeled promptly and is not converted to a failure by results about
// the old text. An unchanged recrawl leaves them alone.
func TestComplete_EditResetsPeelFailureState(t *testing.T) {
	h := newPeelHarness(t, "")
	h.ingest(full, "", "h1")
	_, err := h.sqlDB.Exec(`UPDATE opportunities SET attributes = attributes || jsonb_build_object(
		'how_to_apply_peel_attempts', 2, 'how_to_apply_peel_failed_at', '2026-01-01T00:00:00Z',
		'how_to_apply_peel_unavailable_at', '2026-01-01T00:00:00Z', 'how_to_apply_peel_unavailable_count', 7)
		WHERE canonical_id='canonical-1'`)
	require.NoError(t, err)
	failureKeys := func() int {
		var n int
		require.NoError(t, h.sqlDB.QueryRow(`SELECT
			(attributes ? 'how_to_apply_peel_attempts')::int + (attributes ? 'how_to_apply_peel_failed_at')::int +
			(attributes ? 'how_to_apply_peel_unavailable_at')::int + (attributes ? 'how_to_apply_peel_unavailable_count')::int
			FROM opportunities WHERE canonical_id='canonical-1'`).Scan(&n))
		return n
	}

	h.ingest(full, "", "h1")
	require.Equal(t, 4, failureKeys(), "an unchanged recrawl keeps the failure state")

	h.ingest(edited, "", "h2")
	require.Zero(t, failureKeys(), "an edit clears attempts, cooldown and unavailable state")
	r := h.row()
	require.Equal(t, edited, r.raw)
	require.Equal(t, jobqueue.PeelPending, r.mark)
}

// Once a row is peeled, no later merge puts the how-to-apply text into the
// public description column or attributes.description: an unchanged recrawl,
// a source edit, a short edit and a re-peel all keep it in description_raw
// (private) or how_to_apply (paywalled) only. In hold mode, which is the
// target, that is true of unpeeled rows too; publish mode deliberately shows
// unpeeled text until the backlog drains and is covered separately.
func TestComplete_PeeledRowNeverPublishesInstructions(t *testing.T) {
	secrets := []string{"jobs@example.test", "hr@example.test", "To apply"}
	assertPublicClean := func(t *testing.T, step string, r peelRow) {
		t.Helper()
		for _, s := range secrets {
			require.NotContains(t, r.desc, s, "%s: description column", step)
			require.NotContains(t, r.attrDesc, s, "%s: attributes.description", step)
		}
	}
	h := newPeelHarness(t, "")
	h.ingest(full, "", "h1")
	assertPublicClean(t, "held", h.row())

	h.peel(public, instr)
	assertPublicClean(t, "peeled", h.row())

	h.ingest(full, "", "h1")
	assertPublicClean(t, "unchanged recrawl", h.row())

	h.ingest(edited, "", "h2")
	r := h.row()
	assertPublicClean(t, "source edit", r)
	require.Equal(t, edited, r.raw, "the edit waits privately")

	short := "<p>To apply, email x@example.test.</p>"
	h.ingest(short, "", "h3")
	r = h.row()
	require.Equal(t, jobqueue.PeelNone, r.mark, "a short edit is published whole (nothing to peel)")

	h.peel(newPublic, "To apply, email hr@example.test.")
	h.ingest(edited, "", "h4")
	assertPublicClean(t, "edit after re-peel", h.row())
}

// Publish mode shows unpeeled text on purpose while the backlog drains, but a
// row that was already peeled keeps its clean description through an edit
// only until the edit is queued (the edit itself is published, by design).
func TestComplete_PublishModeUnpeeledTextIsDeliberatelyPublic(t *testing.T) {
	h := newPeelHarness(t, jobqueue.UnpeeledPublish)
	h.ingest(full, "", "h1")
	require.Contains(t, h.row().desc, instr, "publish mode: unpeeled text is public by design")
	h.peel(public, instr)
	h.ingest(full, "", "h1")
	r := h.row()
	require.Equal(t, public, r.desc, "a peeled row stays clean on an unchanged recrawl")
	require.NotContains(t, r.attrDesc, instr)
}

// splitAtApply is a peeler that splits at "<p>To apply".
type splitAtApply struct{ calls int }

func (p *splitAtApply) PeelHowToApply(_ context.Context, _, _, desc string) (string, string, error) {
	p.calls++
	i := strings.Index(desc, "<p>To apply")
	if i < 0 {
		return desc, "", nil
	}
	return desc[:i], desc[i:], nil
}

// Review repro (prod: hundreds of rows turned stale at once): a recrawl that
// moves the content hash for another field, with the same text, must not
// queue a re-peel. The backfill records which text it peeled; only a real
// text edit is stale.
func TestComplete_SameTextUnderANewHashIsNotRepeeled(t *testing.T) {
	h := newPeelHarness(t, jobqueue.UnpeeledHold)
	ctx := context.Background()
	peeler := &splitAtApply{}

	h.ingest(full, "", "h1")
	res, err := howtoapply.Run(ctx, h.sqlDB, peeler, howtoapply.BackfillOptions{Limit: 5})
	require.NoError(t, err)
	require.Equal(t, 1, res.Peeled)
	r := h.row()
	require.Equal(t, public, r.desc)
	require.Equal(t, jobqueue.PeelOK, r.mark)

	h.ingest(full, "", "h2")
	r = h.row()
	require.Equal(t, jobqueue.PeelOK, r.mark, "same text under a new hash stays peeled")
	require.Empty(t, r.raw)
	require.Equal(t, public, r.desc)
	backlog, err := howtoapply.CountBacklog(ctx, h.sqlDB)
	require.NoError(t, err)
	require.Zero(t, backlog.Total(), "nothing is queued")

	h.ingest(edited, "", "h3")
	r = h.row()
	require.Equal(t, jobqueue.PeelStale, r.mark, "a real edit is still re-peeled")
	require.Equal(t, edited, r.raw)
	res, err = howtoapply.Run(ctx, h.sqlDB, peeler, howtoapply.BackfillOptions{Limit: 5})
	require.NoError(t, err)
	require.Equal(t, 1, res.Peeled)
	require.Equal(t, 2, peeler.calls)
	r = h.row()
	require.Equal(t, newPublic, r.desc)
	require.Equal(t, jobqueue.PeelOK, r.mark)

	// Publish mode, same text under a new hash: the peeled description stays.
	h.consumer = h.consumer.WithUnpeeledMode(jobqueue.UnpeeledPublish)
	h.ingest(edited, "", "h4")
	r = h.row()
	require.Equal(t, newPublic, r.desc, "publish mode keeps the peel result for unchanged text")
	require.Equal(t, jobqueue.PeelOK, r.mark)
}
