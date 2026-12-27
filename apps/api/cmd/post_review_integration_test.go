//go:build integration

package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/rs/xid"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	eventsv1 "github.com/stawi-opportunities/opportunities/pkg/events/v1"
	"github.com/stawi-opportunities/opportunities/pkg/jobqueue"
	"github.com/stawi-opportunities/opportunities/pkg/postreview"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

type reviewFixture struct {
	g     *gorm.DB
	admin *jobsAdmin
}

func newReviewFixture(t *testing.T) *reviewFixture {
	t.Helper()
	ctx := context.Background()
	g, err := gorm.Open(postgres.New(postgres.Config{Conn: testhelpers.PostgresContainer(t, ctx)}), &gorm.Config{})
	require.NoError(t, err)
	return &reviewFixture{g: g, admin: &jobsAdmin{db: func(context.Context, bool) *gorm.DB { return g }, crawlDB: func(context.Context, bool) *gorm.DB { return g }}}
}

// heldPost publishes a new poster's post (held for review) and returns its
// job id and slug.
func (f *reviewFixture) heldPost(t *testing.T, poster string) (string, string) {
	t.Helper()
	ctx := context.Background()
	store := jobqueue.New(func(context.Context, bool) *gorm.DB { return f.g })
	l := eventsv1.EmployerListingV1{
		JobID: xid.New().String(), TenantID: "t", PartitionID: "p", Revision: 1, Listed: true,
		Title: "Cook needed", Description: "Cook for a family in Westlands.",
		ApplyURLTemplate: "https://stawi.test/jobs/{slug}/",
		Post: &eventsv1.PostListingV1{
			PosterProfileID: poster, Country: "KE", City: "Nairobi",
			ExpiresAt:   time.Now().UTC().Add(14 * 24 * time.Hour).Format(time.RFC3339),
			ContentHash: "h",
		},
	}
	res, err := store.ApplyEmployerListing(ctx, l)
	require.NoError(t, err)
	require.False(t, res.Visible)
	var slug string
	require.NoError(t, f.g.Raw(`SELECT slug FROM opportunities WHERE canonical_id = ?`, l.JobID).Scan(&slug).Error)
	return l.JobID, slug
}

func (f *reviewFixture) unhide(t *testing.T, slug string) int {
	t.Helper()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/admin/opportunities/"+slug+"/unhide", nil)
	req.SetPathValue("slug", slug)
	f.admin.handleUnhide(rec, req)
	return rec.Code
}

func (f *reviewFixture) reject(t *testing.T, slug, reason string) int {
	t.Helper()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodDelete, "/admin/opportunities/"+slug+"?reason="+url.QueryEscape(reason), nil)
	req.SetPathValue("slug", slug)
	f.admin.handleDelete(rec, req)
	return rec.Code
}

func (f *reviewFixture) posterNotices(t *testing.T, jobID string) []postreview.NoticeRecord {
	t.Helper()
	var rows []postreview.NoticeRecord
	require.NoError(t, f.g.Where("job_id = ? AND kind <> ?", jobID, postreview.KindHeld).Order("created_at").Find(&rows).Error)
	return rows
}

func TestUnhide_ReleasedPostTellsThePosterOnce(t *testing.T) {
	f := newReviewFixture(t)
	jobID, slug := f.heldPost(t, "poster-1")

	require.Equal(t, http.StatusOK, f.unhide(t, slug))
	rows := f.posterNotices(t, jobID)
	require.Len(t, rows, 1)
	require.Equal(t, postreview.KindReleased, rows[0].Kind)
	require.Equal(t, "poster-1", rows[0].ProfileID)
	require.Equal(t, slug, rows[0].Slug)
	require.Equal(t, "Cook needed", rows[0].Title)

	// A second unhide of a live post changes nothing and tells no one.
	require.Equal(t, http.StatusOK, f.unhide(t, slug))
	require.Len(t, f.posterNotices(t, jobID), 1)
}

func TestReject_HeldPostTellsThePosterWhy(t *testing.T) {
	f := newReviewFixture(t)
	jobID, slug := f.heldPost(t, "poster-2")

	require.Equal(t, http.StatusOK, f.reject(t, slug, "rejected: asks applicants for a fee"))
	rows := f.posterNotices(t, jobID)
	require.Len(t, rows, 1)
	require.Equal(t, postreview.KindRejected, rows[0].Kind)
	require.Equal(t, "poster-2", rows[0].ProfileID)
	require.Equal(t, "rejected: asks applicants for a fee", rows[0].Reason)

	// Repeating the same rejection is no new decision.
	require.Equal(t, http.StatusOK, f.reject(t, slug, "rejected: asks applicants for a fee"))
	require.Len(t, f.posterNotices(t, jobID), 1)
}

func TestReject_TakedownOfALiveListingTellsNoPoster(t *testing.T) {
	f := newReviewFixture(t)
	jobID, slug := f.heldPost(t, "poster-3")
	require.Equal(t, http.StatusOK, f.unhide(t, slug))
	// Hiding a live post is a takedown, not a review decision on a held
	// post: the poster's status view shows it, no message is sent.
	require.Equal(t, http.StatusOK, f.reject(t, slug, "operator_removed"))
	rows := f.posterNotices(t, jobID)
	require.Len(t, rows, 1, "only the release")
	require.Equal(t, postreview.KindReleased, rows[0].Kind)
}

func TestReleaseOrReject_HeldCrawledListingTellsNoPoster(t *testing.T) {
	cases := []struct {
		name   string
		decide func(f *reviewFixture, t *testing.T, slug string) int
		hidden bool
	}{
		{"released", func(f *reviewFixture, t *testing.T, slug string) int { return f.unhide(t, slug) }, false},
		{"rejected", func(f *reviewFixture, t *testing.T, slug string) int { return f.reject(t, slug, "rejected: spam") }, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newReviewFixture(t)
			// A crawled listing held by a rule: no employer_listings row, so
			// no poster.
			id := xid.New().String()
			require.NoError(t, f.g.Exec(`INSERT INTO opportunities (canonical_id, slug, kind, title, apply_url, status, hidden, hidden_reason)
				VALUES (?, ?, 'job', 'Crawled cook', 'https://x.test/cook', 'active', true, 'held: x')`, id, id).Error)

			require.Equal(t, http.StatusOK, tc.decide(f, t, id))
			require.Empty(t, f.posterNotices(t, id))
			var hidden bool
			require.NoError(t, f.g.Raw(`SELECT hidden FROM opportunities WHERE canonical_id = ?`, id).Scan(&hidden).Error)
			require.Equal(t, tc.hidden, hidden)
		})
	}
}

func TestReject_ReasonIsCappedInTheListingAndTheNotice(t *testing.T) {
	f := newReviewFixture(t)
	jobID, slug := f.heldPost(t, "poster-4")
	long := strings.Repeat("x", 3*postreview.MaxReasonRunes)

	require.Equal(t, http.StatusOK, f.reject(t, slug, "rejected: "+long))
	var reason string
	require.NoError(t, f.g.Raw(`SELECT hidden_reason FROM opportunities WHERE canonical_id = ?`, jobID).Scan(&reason).Error)
	require.Len(t, []rune(reason), postreview.MaxReasonRunes, "the stored reason is capped")
	rows := f.posterNotices(t, jobID)
	require.Len(t, rows, 1)
	msg, ok := postreview.Message(rows[0], "https://s.test")
	require.True(t, ok)
	require.LessOrEqual(t, len([]rune(msg.Variables["reason"].(string))), postreview.MaxReasonRunes)
}

// decision is a moderator's release (hide false) or rejection of slug.
type decision struct {
	hide   bool
	reason string
}

// applyInTx runs d the way the admin handler does, in tx.
func applyInTx(ctx context.Context, tx *gorm.DB, slug string, d decision) error {
	ch, err := jobqueue.SetListingVisibilityDB(ctx, tx, slug, d.hide, d.reason)
	if err != nil {
		return err
	}
	if !d.hide {
		if err := jobqueue.MarkEmployerListingApprovedDB(ctx, tx, ch.CanonicalID); err != nil {
			return err
		}
	}
	return jobqueue.NotifyPosterDB(ctx, tx, ch)
}

func (f *reviewFixture) send(t *testing.T, slug string, d decision) int {
	t.Helper()
	if d.hide {
		return f.reject(t, slug, d.reason)
	}
	return f.unhide(t, slug)
}

// TestDecision_ConcurrentReviewsOfOneHeldPost races two moderators on one
// held post. The first decision runs in an open transaction that has
// already updated the row; the second (the real handler, its own
// transaction) reads the post still held and blocks on the row; only then
// does the first commit. Exactly one notice is queued, matching the final
// state, and the loser is told the post changed unless it asked for the
// same outcome.
func TestDecision_ConcurrentReviewsOfOneHeldPost(t *testing.T) {
	release := decision{}
	reject := decision{hide: true, reason: "rejected: asks for a fee"}
	cases := []struct {
		name         string
		first        decision
		second       decision
		secondStatus int
		wantKind     string
		wantHidden   bool
	}{
		{"two releases", release, release, http.StatusOK, postreview.KindReleased, false},
		{"release then rejection", release, reject, http.StatusConflict, postreview.KindReleased, false},
		{"rejection then release", reject, release, http.StatusConflict, postreview.KindRejected, true},
		{"two identical rejections", reject, reject, http.StatusOK, postreview.KindRejected, true},
		{"two different rejections", reject, decision{hide: true, reason: "rejected: not a job"}, http.StatusConflict, postreview.KindRejected, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			f := newReviewFixture(t)
			jobID, slug := f.heldPost(t, "poster-race")

			first := f.g.WithContext(ctx).Begin()
			require.NoError(t, first.Error)
			require.NoError(t, applyInTx(ctx, first, slug, tc.first))

			status := make(chan int, 1)
			go func() { status <- f.send(t, slug, tc.second) }()
			// Barrier: the second request has read the post as held and
			// waits on the row the first request updated.
			f.waitForRowWaiter(t)
			require.NoError(t, first.Commit().Error)

			select {
			case got := <-status:
				require.Equal(t, tc.secondStatus, got)
			case <-time.After(30 * time.Second):
				t.Fatal("second request did not finish")
			}

			rows := f.posterNotices(t, jobID)
			require.Len(t, rows, 1, "exactly one notice")
			require.Equal(t, tc.wantKind, rows[0].Kind)
			if tc.wantKind == postreview.KindRejected {
				require.Equal(t, tc.first.reason, rows[0].Reason)
			}
			var hidden bool
			var reason *string
			require.NoError(t, f.g.Raw(`SELECT hidden FROM opportunities WHERE canonical_id = ?`, jobID).Scan(&hidden).Error)
			require.NoError(t, f.g.Raw(`SELECT hidden_reason FROM opportunities WHERE canonical_id = ?`, jobID).Scan(&reason).Error)
			require.Equal(t, tc.wantHidden, hidden, "the notice matches the final state")
			if tc.wantHidden {
				require.NotNil(t, reason)
				require.Equal(t, tc.first.reason, *reason)
			}
		})
	}
}

// TestDecision_TakedownRacingANewHoldIsAConflict: a live post is held
// again (the worker, here an open transaction) while a moderator takes it
// down. The takedown read the post live, so it may not overwrite the hold
// it never saw.
func TestDecision_TakedownRacingANewHoldIsAConflict(t *testing.T) {
	ctx := context.Background()
	f := newReviewFixture(t)
	jobID, slug := f.heldPost(t, "poster-rehold")
	require.Equal(t, http.StatusOK, f.unhide(t, slug))

	hold := f.g.WithContext(ctx).Begin()
	require.NoError(t, hold.Error)
	require.NoError(t, hold.Exec(`UPDATE opportunities SET hidden = true, hidden_reason = 'held: edited' WHERE slug = ?`, slug).Error)

	status := make(chan int, 1)
	go func() { status <- f.reject(t, slug, "operator_removed") }()
	f.waitForRowWaiter(t)
	require.NoError(t, hold.Commit().Error)

	select {
	case got := <-status:
		require.Equal(t, http.StatusConflict, got)
	case <-time.After(30 * time.Second):
		t.Fatal("takedown did not finish")
	}
	var reason string
	require.NoError(t, f.g.Raw(`SELECT hidden_reason FROM opportunities WHERE canonical_id = ?`, jobID).Scan(&reason).Error)
	require.Equal(t, "held: edited", reason, "the hold stands")
}

// waitForRowWaiter returns once one session of the test database waits on
// a row lock (a request blocked behind an open transaction).
func (f *reviewFixture) waitForRowWaiter(t *testing.T) {
	t.Helper()
	require.Eventually(t, func() bool {
		var n int64
		return f.g.Raw(`SELECT count(*) FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock'`).Scan(&n).Error == nil && n == 1
	}, 30*time.Second, 20*time.Millisecond, "a request blocks on the row")
}
