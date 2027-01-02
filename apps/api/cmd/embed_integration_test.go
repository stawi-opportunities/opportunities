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

// TestListCompanyJobs_OnlyThatCompanysOpenHireJobs: the embed lists the
// live jobs one Hire workspace published, and nothing keyed only by a
// similar employer name.
func TestListCompanyJobs_OnlyThatCompanysOpenHireJobs(t *testing.T) {
	ctx := context.Background()
	g, err := gorm.Open(postgres.New(postgres.Config{Conn: testhelpers.PostgresContainer(t, ctx)}), &gorm.Config{})
	require.NoError(t, err)
	dbFn := func(context.Context, bool) *gorm.DB { return g }
	store := jobqueue.New(dbFn)

	companyID := "c" + xid.New().String()
	otherID := "o" + xid.New().String()
	secret := "PRIVATE-HOW-TO-APPLY-" + xid.New().String()
	tenant := "tenant-secret-" + xid.New().String()

	newer := hireListing(t, companyID, tenant, "Support Lead", "Kampala", "Stawi Labs Limited", time.Date(2026, 6, 10, 9, 0, 0, 0, time.UTC))
	newer.Company = &eventsv1.CompanyListingV1{ProfileID: "cp1", Website: "https://stawilabs.test", Verified: true}
	older := hireListing(t, companyID, tenant, "Platform Engineer", "Nairobi", "Stawi Labs Limited", time.Date(2026, 1, 2, 9, 0, 0, 0, time.UTC))
	older.Description = secret
	closed := hireListing(t, companyID, tenant, "Closed Role", "Nairobi", "Stawi Labs Limited", time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC))
	hidden := hireListing(t, companyID, tenant, "Hidden Role", "Nairobi", "Stawi", time.Date(2026, 5, 2, 0, 0, 0, 0, time.UTC))
	expired := hireListing(t, companyID, tenant, "Expired Role", "Nairobi", "Stawi", time.Date(2026, 5, 3, 0, 0, 0, 0, time.UTC))
	namesake := hireListing(t, otherID, tenant, "Namesake Role", "Nairobi", "Stawi Labs Limited", time.Date(2026, 6, 11, 0, 0, 0, 0, time.UTC))
	for _, l := range []eventsv1.EmployerListingV1{newer, older, closed, hidden, expired, namesake} {
		_, err := store.ApplyEmployerListing(ctx, l)
		require.NoError(t, err)
	}
	closed.Revision, closed.Listed, closed.Reason = 2, false, "closed"
	_, err = store.ApplyEmployerListing(ctx, closed)
	require.NoError(t, err)
	require.NoError(t, g.Exec(`UPDATE opportunities SET hidden = true, hidden_reason = 'moderator removed' WHERE canonical_id = ?`, hidden.JobID).Error)
	require.NoError(t, g.Exec(`UPDATE opportunities SET deadline = ? WHERE canonical_id = ?`, time.Now().UTC().Add(-time.Hour), expired.JobID).Error)
	// A date-only deadline (midnight UTC) is open through that day.
	require.NoError(t, g.Exec(`UPDATE opportunities SET deadline = date_trunc('day', now(), 'UTC') WHERE canonical_id = ?`, older.JobID).Error)
	require.NoError(t, g.Exec(`UPDATE opportunities SET how_to_apply = ?, employment_type = 'full_time' WHERE canonical_id = ?`, secret, newer.JobID).Error)

	crawledID := xid.New().String()
	require.NoError(t, g.Exec(`INSERT INTO opportunities
		(canonical_id, slug, kind, source_id, title, issuing_entity, apply_url, status, hidden, first_seen_at, last_seen_at)
		VALUES (?, ?, 'job', 'other-board', 'Crawled Stawi Role', 'Stawi', 'https://boards.example/crawled', 'active', false, now(), now())`,
		crawledID, "crawled-"+crawledID).Error)

	mux := http.NewServeMux()
	registerEmbed(mux, newJobsPostgres(dbFn))
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/companies/"+companyID+"/jobs", nil)
	req.Header.Set("Origin", "https://stawi.org")
	mux.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Equal(t, "*", rec.Header().Get("Access-Control-Allow-Origin"))
	require.Empty(t, rec.Header().Get("Access-Control-Allow-Credentials"))
	require.Contains(t, rec.Header().Get("Cache-Control"), "s-maxage=")

	var body companyJobsResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	require.Equal(t, companyID, body.CompanyID)
	require.Equal(t, "Stawi Labs Limited", body.Company)
	require.True(t, body.Verified)
	require.False(t, body.Truncated)
	require.Len(t, body.Jobs, 2)
	require.Equal(t, newer.JobID, body.Jobs[0].ID)
	require.Equal(t, "Support Lead", body.Jobs[0].Title)
	require.Equal(t, "Kampala", body.Jobs[0].Location)
	require.Equal(t, "Full-time", body.Jobs[0].Type)
	require.Contains(t, body.Jobs[0].URL, "https://stawicv.com/jobs/")
	require.Contains(t, body.Jobs[0].URL, "#apply")
	require.Equal(t, older.JobID, body.Jobs[1].ID)
	require.Equal(t, "Platform Engineer", body.Jobs[1].Title)

	raw := rec.Body.String()
	for _, absent := range []string{secret, tenant, "Closed Role", "Hidden Role", "Expired Role", "Namesake Role", "Crawled Stawi Role", otherID} {
		require.NotContains(t, raw, absent)
	}

	frame := httptest.NewRecorder()
	mux.ServeHTTP(frame, httptest.NewRequest(http.MethodGet, "/embed/companies/"+companyID, nil))
	require.Equal(t, http.StatusOK, frame.Code, frame.Body.String())
	require.Contains(t, frame.Header().Get("Content-Security-Policy"), "frame-ancestors *")
	require.Contains(t, frame.Body.String(), "Support Lead")
	require.Contains(t, frame.Body.String(), "Open roles at Stawi Labs Limited")
	require.Contains(t, frame.Body.String(), "verified-employer-badge")
	require.NotContains(t, frame.Body.String(), secret)
	require.NotContains(t, frame.Body.String(), "Crawled Stawi Role")
}

func hireListing(t *testing.T, partition, tenant, title, location, employer string, posted time.Time) eventsv1.EmployerListingV1 {
	t.Helper()
	return eventsv1.EmployerListingV1{
		JobID: xid.New().String(), TenantID: tenant, PartitionID: partition,
		Revision: 1, Listed: true,
		Title: title, Location: location, EmployerName: employer,
		Description:      "A public description of the role, long enough to read.",
		ApplyURLTemplate: "https://stawicv.com/jobs/{slug}/#apply",
		PublishedAt:      posted.UTC().Format(time.RFC3339),
	}
}
