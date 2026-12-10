//go:build integration

package jobqueue_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/jobqueue"
	"github.com/stawi-opportunities/opportunities/pkg/postreview"
)

func newReviewDB(t *testing.T, moderators ...string) *postDB {
	t.Helper()
	d := newPostDB(t, nil)
	require.NoError(t, d.product.AutoMigrate(&postreview.NoticeRecord{}))
	d.store = d.store.WithPostReviewModerators(moderators)
	return d
}

func (d *postDB) notices(t *testing.T, jobID string) []postreview.NoticeRecord {
	t.Helper()
	var rows []postreview.NoticeRecord
	require.NoError(t, d.product.Where("job_id = ?", jobID).Order("created_at, contact_id").Find(&rows).Error)
	return rows
}

func TestApplyEmployerListing_HeldPostNotifiesEachModeratorOnce(t *testing.T) {
	d := newReviewDB(t, "mod-a", "mod-b")
	l := newPost("poster-new")

	res := d.apply(t, l)
	require.False(t, res.Visible)
	require.Equal(t, jobqueue.PostReviewHiddenReason, d.row(t, l.JobID).reason())

	rows := d.notices(t, l.JobID)
	require.Len(t, rows, 2, "one notice per moderator")
	for i, want := range []string{"mod-a", "mod-b"} {
		require.Equal(t, postreview.KindHeld, rows[i].Kind)
		require.Equal(t, want, rows[i].ContactID)
		require.Equal(t, l.Title, rows[i].Title)
		require.Equal(t, d.row(t, l.JobID).Slug, rows[i].Slug)
		require.Equal(t, jobqueue.PostReviewHiddenReason, rows[i].Reason)
		require.Equal(t, "pending", rows[i].Status)
	}

	// Redelivery of the same revision is skipped; the next revision of a
	// post still waiting for review is no new hold.
	again, err := d.store.ApplyEmployerListing(d.ctx, l)
	require.NoError(t, err)
	require.False(t, again.Applied)
	d.apply(t, next(l))
	require.Len(t, d.notices(t, l.JobID), 2, "a post already in the queue is not announced again")
}

func TestApplyEmployerListing_HeldNoticeSkippedWhenNotHeld(t *testing.T) {
	d := newReviewDB(t, "mod-a")
	trusted := d.approvedPost(t, "poster-trusted")
	before := d.notices(t, trusted.JobID)
	require.Len(t, before, 1, "the approved post was held when it was new")

	l := newPost("poster-trusted")
	require.True(t, d.apply(t, l).Visible)
	require.Empty(t, d.notices(t, l.JobID), "a trusted poster's post goes live without review")
}

func TestApplyEmployerListing_HeldNoticeWithoutModeratorsQueuesNothing(t *testing.T) {
	d := newReviewDB(t)
	l := newPost("poster-new")
	require.False(t, d.apply(t, l).Visible)
	require.Empty(t, d.notices(t, l.JobID))
}

func TestApplyEmployerListing_ReheldAfterReleaseNotifiesAgain(t *testing.T) {
	d := newReviewDB(t, "mod-a")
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

func TestHeldQueueStats_CountsAndOldestPerQueue(t *testing.T) {
	d := newReviewDB(t)
	fresh := newPost("p1")
	d.apply(t, fresh)
	old := newPost("p2")
	d.apply(t, old)
	d.approvedPost(t, "p3")
	since := time.Now().Add(-5 * time.Hour)
	require.NoError(t, d.product.Exec(`UPDATE opportunities SET created_at = ? WHERE canonical_id = ?`, since, old.JobID).Error)

	stats, err := jobqueue.HeldQueueStats(d.ctx, d.product)
	require.NoError(t, err)
	got := map[string]jobqueue.HeldQueueStat{}
	for _, s := range stats {
		got[s.Queue] = s
	}
	require.Equal(t, int64(2), got[jobqueue.HeldQueuePosts].Count)
	require.WithinDuration(t, since, got[jobqueue.HeldQueuePosts].Oldest, time.Second)
	require.NotContains(t, got, jobqueue.HeldQueueCrawled, "no crawled listing is held")
}
