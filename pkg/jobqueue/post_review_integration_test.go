//go:build integration

package jobqueue_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"buf.build/gen/go/antinvestor/notification/connectrpc/go/v2/notification/v1/notificationv1connect"
	notificationv1 "buf.build/gen/go/antinvestor/notification/protocolbuffers/go/notification/v1"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	eventsv1 "github.com/stawi-opportunities/opportunities/pkg/events/v1"
	"github.com/stawi-opportunities/opportunities/pkg/jobqueue"
	"github.com/stawi-opportunities/opportunities/pkg/postreview"
)

func newReviewDB(t *testing.T) *postDB {
	t.Helper()
	return newPostDB(t, nil)
}

func (d *postDB) notices(t *testing.T, jobID string) []postreview.NoticeRecord {
	t.Helper()
	var rows []postreview.NoticeRecord
	require.NoError(t, d.product.Where("job_id = ?", jobID).Order("created_at, contact_id").Find(&rows).Error)
	return rows
}

func (d *postDB) heldAt(t *testing.T, jobID string) *time.Time {
	t.Helper()
	var row struct{ HeldAt *time.Time }
	res := d.product.Raw(`SELECT held_at FROM opportunities WHERE canonical_id = ?`, jobID).Scan(&row)
	require.NoError(t, res.Error)
	require.EqualValues(t, 1, res.RowsAffected)
	return row.HeldAt
}

// recordingNotify is a notification client that records what it is sent.
type recordingNotify struct {
	notificationv1connect.NotificationServiceClient
	mu  sync.Mutex
	got []*notificationv1.Notification
}

func (r *recordingNotify) Send(_ context.Context, req *notificationv1.SendRequest) (notificationv1connect.NotificationServiceSendClientStream, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.got = append(r.got, req.GetData()...)
	return notificationv1connect.NotificationServiceSendClientStream{}, nil
}

func (d *postDB) sender(moderators ...string) (*postreview.Sender, *recordingNotify) {
	rec := &recordingNotify{}
	return &postreview.Sender{
		DB:         func(context.Context, bool) *gorm.DB { return d.product },
		Notify:     rec,
		SiteURL:    "https://stawicv.test",
		Moderators: moderators,
	}, rec
}

// drainAll drains until nothing more is due.
func drainAll(t *testing.T, s *postreview.Sender) {
	t.Helper()
	for range 5 {
		res, err := s.Drain(context.Background(), 50)
		require.NoError(t, err)
		if res.Claimed == 0 {
			return
		}
	}
	t.Fatal("the outbox never ran dry")
}

func TestApplyEmployerListing_HeldPostQueuesOneNoticeKeyedOnTheHold(t *testing.T) {
	d := newReviewDB(t)
	l := newPost("poster-new")

	res := d.apply(t, l)
	require.False(t, res.Visible)
	require.Equal(t, jobqueue.PostReviewHiddenReason, d.row(t, l.JobID).reason())
	heldAt := d.heldAt(t, l.JobID)
	require.NotNil(t, heldAt, "the trigger stamps the hold")

	rows := d.notices(t, l.JobID)
	require.Len(t, rows, 1, "one notice per hold, addressed when it is sent")
	require.Equal(t, postreview.KindHeld, rows[0].Kind)
	require.Empty(t, rows[0].ContactID)
	require.Equal(t, postreview.HeldDedupeKey(l.JobID, heldAt, 0), rows[0].DedupeKey)
	require.Equal(t, l.Title, rows[0].Title)
	require.Equal(t, d.row(t, l.JobID).Slug, rows[0].Slug)
	require.Equal(t, jobqueue.PostReviewHiddenReason, rows[0].Reason)
	require.Equal(t, "pending", rows[0].Status)

	// Redelivery of the same revision is skipped; the next revision of a
	// post still waiting for review is the same hold.
	again, err := d.store.ApplyEmployerListing(d.ctx, l)
	require.NoError(t, err)
	require.False(t, again.Applied)
	d.apply(t, next(l))
	require.Equal(t, heldAt, d.heldAt(t, l.JobID), "a post that stays held keeps its held_at")
	require.Len(t, d.notices(t, l.JobID), 1, "a post already in the queue is not announced again")
}

// A still-held post redelivered at another revision, its content changed
// into a scam hold, is the same hold: no second notice.
func TestApplyEmployerListing_StillHeldAtANewRevisionDoesNotDuplicate(t *testing.T) {
	d := newReviewDB(t)
	l := newPost("poster-new")
	d.apply(t, l)
	heldAt := d.heldAt(t, l.JobID)

	n := next(next(l))
	n.Post.ContentHash = "h2"
	n.Post.HoldReason = "asks for a fee"
	require.False(t, d.apply(t, n).Visible)
	require.Equal(t, jobqueue.HeldHiddenReason("asks for a fee"), d.row(t, l.JobID).reason())
	require.Equal(t, heldAt, d.heldAt(t, l.JobID))
	require.Len(t, d.notices(t, l.JobID), 1)
}

func TestApplyEmployerListing_HeldNoticeSkippedWhenNotHeld(t *testing.T) {
	d := newReviewDB(t)
	trusted := d.approvedPost(t, "poster-trusted")
	require.Len(t, d.notices(t, trusted.JobID), 1, "the approved post was held when it was new")
	require.Nil(t, d.heldAt(t, trusted.JobID), "released: no held_at")

	l := newPost("poster-trusted")
	require.True(t, d.apply(t, l).Visible)
	require.Empty(t, d.notices(t, l.JobID), "a trusted poster's post goes live without review")
	require.Nil(t, d.heldAt(t, l.JobID))
}

func TestApplyEmployerListing_ReheldAfterReleaseNotifiesAgain(t *testing.T) {
	d := newReviewDB(t)
	l := newPost("poster-new")
	d.apply(t, l)
	d.approve(t, l.JobID)

	// The released post is edited into a scam hold: a new hold.
	n := next(l)
	n.Post.ContentHash = "h2"
	n.Post.HoldReason = "asks for a fee"
	require.False(t, d.apply(t, n).Visible)
	rows := d.notices(t, l.JobID)
	require.Len(t, rows, 2)
	require.Equal(t, jobqueue.PostReviewHiddenReason, rows[0].Reason)
	require.Equal(t, jobqueue.HeldHiddenReason("asks for a fee"), rows[1].Reason)
	require.NotEqual(t, rows[0].DedupeKey, rows[1].DedupeKey)
}

// A post held, released and held again at the same revision (the ATS
// revision reset) is a new hold: keyed on the revision, the second notice
// would have collided with the first and never been sent.
func TestApplyEmployerListing_ReheldAtTheSameRevisionNotifiesAgain(t *testing.T) {
	d := newReviewDB(t)
	l := newPost("poster-new")
	d.apply(t, l)
	first := d.heldAt(t, l.JobID)
	d.approve(t, l.JobID)
	require.NoError(t, d.product.Exec(`UPDATE employer_listings SET revision = 0 WHERE job_id = ?`, l.JobID).Error)

	again := l // revision 1 again
	p := *l.Post
	p.ContentHash = "h2"
	p.HoldReason = "asks for a fee"
	again.Post = &p
	require.False(t, d.apply(t, again).Visible)
	second := d.heldAt(t, l.JobID)
	require.NotNil(t, second)
	require.True(t, second.After(*first), "held again: a new held_at")

	rows := d.notices(t, l.JobID)
	require.Len(t, rows, 2, "the second hold is announced too")
	require.Equal(t, postreview.HeldDedupeKey(l.JobID, second, 0), rows[1].DedupeKey)
}

// Concurrent deliveries of one post (each its own transaction) queue one
// hold, which reaches each moderator once.
func TestApplyEmployerListing_ConcurrentHoldsNotifyEachModeratorOnce(t *testing.T) {
	cases := []struct {
		name string
		msgs func(l eventsv1.EmployerListingV1) []eventsv1.EmployerListingV1
	}{
		{"the same new post twice", func(l eventsv1.EmployerListingV1) []eventsv1.EmployerListingV1 {
			return []eventsv1.EmployerListingV1{l, l}
		}},
		{"two revisions of a new post", func(l eventsv1.EmployerListingV1) []eventsv1.EmployerListingV1 {
			return []eventsv1.EmployerListingV1{l, next(l)}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := newReviewDB(t)
			l := newPost("poster-new")
			msgs := tc.msgs(l)
			start := make(chan struct{})
			errs := make([]error, len(msgs))
			var wg sync.WaitGroup
			for i, m := range msgs {
				wg.Go(func() {
					<-start
					_, errs[i] = d.store.ApplyEmployerListing(d.ctx, m)
				})
			}
			close(start)
			wg.Wait()
			for _, err := range errs {
				require.NoError(t, err)
			}
			require.Len(t, d.notices(t, l.JobID), 1, "one hold")

			s, rec := d.sender("mod-a", "mod-b")
			drainAll(t, s)
			require.Len(t, rec.got, 2, "each moderator told once")
			contacts := map[string]bool{}
			for _, n := range rec.got {
				contacts[n.GetRecipient().GetContactId()] = true
			}
			require.Equal(t, map[string]bool{"mod-a": true, "mod-b": true}, contacts)
			require.Len(t, d.notices(t, l.JobID), 3, "the hold and one notice per moderator")
		})
	}
}

func TestHeldQueueStats_CountsAndOldestHoldPerQueue(t *testing.T) {
	d := newReviewDB(t)
	fresh := newPost("p1")
	d.apply(t, fresh)
	old := newPost("p2")
	d.apply(t, old)
	d.approvedPost(t, "p3")
	// Created long ago, held 5 hours ago: the queue age is the hold's.
	heldSince := time.Now().Add(-5 * time.Hour)
	require.NoError(t, d.product.Exec(`ALTER TABLE opportunities DISABLE TRIGGER opportunities_held_at`).Error)
	require.NoError(t, d.product.Exec(`UPDATE opportunities SET created_at = ?, held_at = ? WHERE canonical_id = ?`,
		time.Now().Add(-30*24*time.Hour), heldSince, old.JobID).Error)
	require.NoError(t, d.product.Exec(`ALTER TABLE opportunities ENABLE TRIGGER opportunities_held_at`).Error)

	stats, err := jobqueue.HeldQueueStats(d.ctx, d.product)
	require.NoError(t, err)
	got := map[string]jobqueue.HeldQueueStat{}
	for _, s := range stats {
		got[s.Queue] = s
	}
	require.Equal(t, int64(2), got[jobqueue.HeldQueuePosts].Count)
	require.WithinDuration(t, heldSince, got[jobqueue.HeldQueuePosts].Oldest, time.Second)
	require.NotContains(t, got, jobqueue.HeldQueueCrawled, "no crawled listing is held")
}

// The held_at trigger: stamped when a row turns held, kept while it stays
// held (whatever the hold reason), cleared on release, and the backfill
// gives a hold from before the column its creation time.
func TestHeldAtTrigger_FollowsTheHold(t *testing.T) {
	d := newReviewDB(t)
	l := newPost("poster-new")
	d.apply(t, l)
	first := d.heldAt(t, l.JobID)
	require.NotNil(t, first)

	require.NoError(t, d.product.Exec(`UPDATE opportunities SET hidden_reason = 'held: other' WHERE canonical_id = ?`, l.JobID).Error)
	require.Equal(t, first, d.heldAt(t, l.JobID), "still held: kept")
	require.NoError(t, d.product.Exec(`UPDATE opportunities SET held_at = now() - interval '1 day' WHERE canonical_id = ?`, l.JobID).Error)
	require.Equal(t, first, d.heldAt(t, l.JobID), "a direct write cannot move a hold")

	require.NoError(t, d.product.Exec(`UPDATE opportunities SET hidden = false, hidden_reason = NULL WHERE canonical_id = ?`, l.JobID).Error)
	require.Nil(t, d.heldAt(t, l.JobID), "released")
	require.NoError(t, d.product.Exec(`UPDATE opportunities SET hidden = true, hidden_reason = 'operator_removed' WHERE canonical_id = ?`, l.JobID).Error)
	require.Nil(t, d.heldAt(t, l.JobID), "a moderator's hide is not a hold")

	// A hold from before held_at existed (the trigger off, as an old
	// database was): the backfill gives it its creation time, once.
	require.NoError(t, d.product.Exec(`ALTER TABLE opportunities DISABLE TRIGGER opportunities_held_at`).Error)
	require.NoError(t, d.product.Exec(`UPDATE opportunities SET hidden_reason = 'held: legacy', held_at = NULL WHERE canonical_id = ?`, l.JobID).Error)
	require.NoError(t, d.product.Exec(`ALTER TABLE opportunities ENABLE TRIGGER opportunities_held_at`).Error)
	require.NoError(t, jobqueue.EnsureHeldAt(d.product))
	require.NoError(t, jobqueue.BackfillHeldAt(d.ctx, d.product))
	var created time.Time
	require.NoError(t, d.product.Raw(`SELECT created_at FROM opportunities WHERE canonical_id = ?`, l.JobID).Scan(&created).Error)
	backfilled := d.heldAt(t, l.JobID)
	require.NotNil(t, backfilled)
	require.WithinDuration(t, created, *backfilled, time.Microsecond)
	require.NoError(t, jobqueue.EnsureHeldAt(d.product), "re-applying is a no-op")
	require.NoError(t, jobqueue.BackfillHeldAt(d.ctx, d.product))
	require.Equal(t, backfilled, d.heldAt(t, l.JobID))
}

// The backfill runs in bounded statements until every legacy hold has a
// held_at, however many there are.
func TestBackfillHeldAt_FillsEveryHoldInBatches(t *testing.T) {
	d := newReviewDB(t)
	n := jobqueue.HeldAtBackfillBatch*2 + 7
	require.NoError(t, d.product.Exec(`ALTER TABLE opportunities DISABLE TRIGGER opportunities_held_at`).Error)
	require.NoError(t, d.product.Exec(`INSERT INTO opportunities (canonical_id, slug, kind, source_id, title, apply_url, hidden, hidden_reason, created_at)
		SELECT 'legacy-' || g, 'legacy-' || g, 'job', 'board', 't', 'https://x.test', true, 'held: legacy', now() - g * interval '1 minute'
		FROM generate_series(1, ?) g`, n).Error)
	require.NoError(t, d.product.Exec(`ALTER TABLE opportunities ENABLE TRIGGER opportunities_held_at`).Error)

	require.NoError(t, jobqueue.BackfillHeldAt(d.ctx, d.product))
	var missing, wrong int64
	require.NoError(t, d.product.Raw(`SELECT count(*) FROM opportunities WHERE canonical_id LIKE 'legacy-%' AND held_at IS NULL`).Scan(&missing).Error)
	require.NoError(t, d.product.Raw(`SELECT count(*) FROM opportunities WHERE canonical_id LIKE 'legacy-%' AND held_at <> created_at`).Scan(&wrong).Error)
	require.Zero(t, missing)
	require.Zero(t, wrong)
}
