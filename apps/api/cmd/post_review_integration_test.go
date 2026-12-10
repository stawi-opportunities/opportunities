//go:build integration

package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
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
	return &reviewFixture{g: g, admin: &jobsAdmin{db: func(context.Context, bool) *gorm.DB { return g }}}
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

func TestReject_LiveListingOrCrawledListingTellsNoPoster(t *testing.T) {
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
