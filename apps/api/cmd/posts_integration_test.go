//go:build integration

package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/rs/xid"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	eventsv1 "github.com/stawi-opportunities/opportunities/pkg/events/v1"
	"github.com/stawi-opportunities/opportunities/pkg/jobqueue"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

// A held post is listed under held=true, labelled as a post, released by
// the admin unhide (which stamps the approval and queues its embed), and
// only then reveals its contact number to a signed-in seeker.
func TestHeldPostApprovalAndContactReveal(t *testing.T) {
	ctx := context.Background()
	g, err := gorm.Open(postgres.New(postgres.Config{Conn: testhelpers.PostgresContainer(t, ctx)}), &gorm.Config{})
	require.NoError(t, err)
	dbFn := func(context.Context, bool) *gorm.DB { return g }
	store := jobqueue.New(dbFn)

	l := eventsv1.EmployerListingV1{
		JobID: xid.New().String(), TenantID: "t", PartitionID: "p", Revision: 1, Listed: true,
		Title: "Watchman needed", Description: "Night shift watchman for a home in Karen.",
		ApplyURLTemplate: "https://stawi.test/jobs/{slug}/",
		Post: &eventsv1.PostListingV1{
			PosterProfileID: "poster-1", Country: "KE", City: "Nairobi",
			ExpiresAt:    time.Now().UTC().Add(14 * 24 * time.Hour).Format(time.RFC3339),
			ContactPhone: "+254712345678", ContactMethod: eventsv1.PostContactCall, ContentHash: "h",
		},
	}
	res, err := store.ApplyEmployerListing(ctx, l)
	require.NoError(t, err)
	require.False(t, res.Visible)
	var slug string
	require.NoError(t, g.Raw(`SELECT slug FROM opportunities WHERE canonical_id = ?`, l.JobID).Scan(&slug).Error)

	admin := &jobsAdmin{db: dbFn}
	list := httptest.NewRecorder()
	admin.handleList(list, httptest.NewRequest(http.MethodGet, "/admin/opportunities?held=true&source_id=stawi-hire", nil))
	require.Equal(t, http.StatusOK, list.Code, list.Body.String())
	var page struct {
		Opportunities []adminOpportunity `json:"opportunities"`
	}
	require.NoError(t, json.Unmarshal(list.Body.Bytes(), &page))
	require.Len(t, page.Opportunities, 1)
	require.True(t, page.Opportunities[0].IsPost)
	require.Equal(t, jobqueue.PostReviewHiddenReason, page.Opportunities[0].HiddenReason)
	require.NotContains(t, list.Body.String(), "712345678", "the admin list never shows the number")

	routes := &postRoutes{store: store, revealsPerDay: 30}
	reveal := func() *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/opportunities/"+slug+"/contact", nil)
		req.SetPathValue("slug", slug)
		req.Header.Set("Authorization", "Bearer token")
		signedInRoute(stubAuthenticator{subject: "seeker-1"}, http.HandlerFunc(routes.handleContact)).ServeHTTP(rec, req)
		return rec
	}
	require.Equal(t, http.StatusNotFound, reveal().Code, "a held post reveals nothing")

	unhide := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/admin/opportunities/"+slug+"/unhide", nil)
	req.SetPathValue("slug", slug)
	admin.handleUnhide(unhide, req)
	require.Equal(t, http.StatusOK, unhide.Code, unhide.Body.String())

	var rec jobqueue.EmployerListingRecord
	require.NoError(t, g.Where("job_id = ?", l.JobID).First(&rec).Error)
	require.NotNil(t, rec.ApprovedAt)
	require.True(t, rec.EmbedPending)
	pending, err := store.ClaimPendingEmployerEmbeds(ctx, 10)
	require.NoError(t, err)
	require.Len(t, pending, 1)

	got := reveal()
	require.Equal(t, http.StatusOK, got.Code, got.Body.String())
	require.Equal(t, "no-store", got.Header().Get("Cache-Control"))
	require.JSONEq(t, `{"phone":"+254712345678","method":"call","tel_url":"tel:+254712345678"}`, got.Body.String())

	status := httptest.NewRecorder()
	sreq := httptest.NewRequest(http.MethodGet, "/posts/status?ids="+l.JobID, nil)
	sreq.Header.Set("Authorization", "Bearer token")
	signedInRoute(stubAuthenticator{subject: "poster-1"}, http.HandlerFunc(routes.handleStatus)).ServeHTTP(status, sreq)
	require.Equal(t, http.StatusOK, status.Code)
	require.JSONEq(t, `{"posts":[{"id":"`+l.JobID+`","slug":"`+slug+`","state":"live","reveals":1}]}`, status.Body.String())

	// The poster closes it: an operator cannot put it back up.
	closed := l
	closed.Revision, closed.Listed, closed.Reason = 2, false, "closed"
	_, err = store.ApplyEmployerListing(ctx, closed)
	require.NoError(t, err)
	again := httptest.NewRecorder()
	admin.handleUnhide(again, req)
	require.Equal(t, http.StatusConflict, again.Code, again.Body.String())
	var hidden bool
	require.NoError(t, g.Raw(`SELECT hidden FROM opportunities WHERE canonical_id = ?`, l.JobID).Scan(&hidden).Error)
	require.True(t, hidden, "the refused unhide rolled back")
}
