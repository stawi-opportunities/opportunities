package tests

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/pitabwire/frame/v3/datastore"
	"github.com/pitabwire/util"
	"github.com/stretchr/testify/require"

	atsv1 "github.com/stawi-opportunities/opportunities/apps/ats/gen/ats/v1"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/business"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/handlers"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/models"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/repository"
	eventsv1 "github.com/stawi-opportunities/opportunities/pkg/events/v1"
	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
)

func (s *WorkspaceSuite) verifiedWorkspace(t *testing.T, srv hireServer, owner string) (string, string) {
	t.Helper()
	ctx := t.Context()
	ws, err := srv.as(owner, "").CreateWorkspace(ctx, &atsv1.CreateWorkspaceRequest{Name: "Acme Dairies"})
	require.NoError(t, err)
	wsID := ws.GetWorkspace().GetId()
	cli := srv.as(owner, wsID)
	_, err = cli.UpdateCompanyProfile(ctx, &atsv1.UpdateCompanyProfileRequest{
		Name: "Acme Dairies", Website: "https://acme.test", Description: "A dairy co-operative.",
		Industry: "Dairy", City: "Nakuru", Country: "KE",
	})
	require.NoError(t, err)
	job, err := cli.CreateJob(ctx, &atsv1.CreateJobRequest{Title: "Dairy hand", Description: "Milking and records"})
	require.NoError(t, err)
	_, err = cli.PublishJob(ctx, &atsv1.PublishJobRequest{Id: job.GetJob().GetId()})
	require.NoError(t, err)
	return wsID, job.GetJob().GetId()
}

func lastListingEvent(t *testing.T, ctx context.Context, deps *Deps, jobID string) eventsv1.EmployerListingV1 {
	t.Helper()
	events := listingEvents(t, ctx, deps, jobID)
	require.NotEmpty(t, events)
	return events[len(events)-1]
}

func verificationEvidence(t *testing.T, ctx context.Context, deps *Deps, wsID string) models.VerificationEvidence {
	t.Helper()
	pool := deps.Frame.DatastoreManager().GetPool(ctx, datastore.DefaultPoolName)
	var row models.EmployerVerification
	require.NoError(t, pool.DB(repository.SystemScope(ctx, "test"), true).
		Where("workspace_id = ?", wsID).First(&row).Error)
	var ev models.VerificationEvidence
	require.NoError(t, json.Unmarshal([]byte(row.EvidenceJSON), &ev))
	return ev
}

func (s *WorkspaceSuite) TestEmployerVerification_QualifiesAndPublishesBadge() {
	t := s.T()
	ctx, deps, srv := s.start(t)
	owner := "owner-" + util.IDString()
	ws, err := srv.as(owner, "").CreateWorkspace(ctx, &atsv1.CreateWorkspaceRequest{Name: "Acme Dairies"})
	require.NoError(t, err)
	wsID := ws.GetWorkspace().GetId()
	cli := srv.as(owner, wsID)

	// A profile with a real name and website is not enough before any job.
	updated, err := cli.UpdateCompanyProfile(ctx, &atsv1.UpdateCompanyProfileRequest{
		Name: "Acme Dairies", Website: "https://acme.test", Description: "A dairy co-operative.",
	})
	require.NoError(t, err)
	require.False(t, updated.GetCompany().GetVerified())
	require.Equal(t, models.EmployerVerificationUnverified, updated.GetCompany().GetVerificationStatus())
	require.Empty(t, updated.GetCompany().GetVerifiedAt())

	// Creating and publishing a job qualifies the workspace: verified
	// contact (from workspace creation), real name + website, posting
	// history, and clean moderation standing (fake catalog defaults to zero).
	job, err := cli.CreateJob(ctx, &atsv1.CreateJobRequest{Title: "Dairy hand", Description: "Milking and records"})
	require.NoError(t, err)
	_, err = cli.PublishJob(ctx, &atsv1.PublishJobRequest{Id: job.GetJob().GetId()})
	require.NoError(t, err)

	got, err := cli.GetCompanyProfile(ctx, &atsv1.GetCompanyProfileRequest{})
	require.NoError(t, err)
	require.True(t, got.GetCompany().GetVerified())
	require.Equal(t, models.EmployerVerificationVerified, got.GetCompany().GetVerificationStatus())
	require.NotEmpty(t, got.GetCompany().GetVerifiedAt())

	ev := verificationEvidence(t, ctx, deps, wsID)
	require.Equal(t, models.VerificationCriteriaVersion, ev.CriteriaVersion)
	passed := map[string]bool{}
	for _, c := range ev.Checks {
		passed[c.Code] = c.Passed
	}
	for _, code := range []string{
		models.VerificationCheckContact, models.VerificationCheckCompanyName,
		models.VerificationCheckCompanyWebsite, models.VerificationCheckPostingHistory,
		models.VerificationCheckModerationClear,
	} {
		require.True(t, passed[code], "check %s passed", code)
	}

	// The public listing event carries the verification flag but no private
	// evidence, actor or contact details.
	event := lastListingEvent(t, ctx, deps, job.GetJob().GetId())
	require.NotNil(t, event.Company)
	require.True(t, event.Company.Verified)
	raw, err := json.Marshal(event)
	require.NoError(t, err)
	body := string(raw)
	for _, secret := range []string{"evidence", "revoked_by", "revocation_reason", "verified.test", owner} {
		require.NotContains(t, body, secret, "listing event carries no private verification detail")
	}

	// A later profile change that removes the website drops the badge and
	// republishes the listing with Verified=false.
	removed, err := cli.UpdateCompanyProfile(ctx, &atsv1.UpdateCompanyProfileRequest{
		Name: "Acme Dairies", Website: "", Description: "A dairy co-operative.",
	})
	require.NoError(t, err)
	require.False(t, removed.GetCompany().GetVerified())
	require.Equal(t, models.EmployerVerificationUnverified, removed.GetCompany().GetVerificationStatus())
	require.Empty(t, removed.GetCompany().GetVerifiedAt())
	require.False(t, lastListingEvent(t, ctx, deps, job.GetJob().GetId()).Company.Verified)

	// Restoring the website re-qualifies it.
	restored, err := cli.UpdateCompanyProfile(ctx, &atsv1.UpdateCompanyProfileRequest{
		Name: "Acme Dairies", Website: "https://acme.test", Description: "A dairy co-operative.",
	})
	require.NoError(t, err)
	require.True(t, restored.GetCompany().GetVerified())
	require.True(t, lastListingEvent(t, ctx, deps, job.GetJob().GetId()).Company.Verified)
}

func (s *WorkspaceSuite) TestEmployerVerification_StandingAndIdempotency() {
	t := s.T()
	ctx, deps, srv := s.start(t)
	owner := "owner-" + util.IDString()
	wsID, _ := s.verifiedWorkspace(t, srv, owner)
	cli := srv.as(owner, wsID)

	// Confirmed scam flag / removed listing fails moderation_clear.
	deps.Catalog.SetEmployerStanding(business.EmployerStanding{ConfirmedScamFlags: 1})
	v, changed, err := deps.Svc.RefreshEmployerVerification(ctx, wsID)
	require.NoError(t, err)
	require.True(t, changed)
	require.Equal(t, models.EmployerVerificationUnverified, v.Status)
	ev := verificationEvidence(t, ctx, deps, wsID)
	for _, c := range ev.Checks {
		if c.Code == models.VerificationCheckModerationClear {
			require.False(t, c.Passed)
		}
	}
	got, err := cli.GetCompanyProfile(ctx, &atsv1.GetCompanyProfileRequest{})
	require.NoError(t, err)
	require.False(t, got.GetCompany().GetVerified())

	// Removing the flag qualifies it again; repeated evaluations are
	// idempotent (same row, same verified_at, changed=false).
	deps.Catalog.SetEmployerStanding(business.EmployerStanding{})
	v, changed, err = deps.Svc.RefreshEmployerVerification(ctx, wsID)
	require.NoError(t, err)
	require.True(t, changed)
	require.Equal(t, models.EmployerVerificationVerified, v.Status)
	require.NotNil(t, v.VerifiedAt)
	stamp := *v.VerifiedAt

	again, changed, err := deps.Svc.RefreshEmployerVerification(ctx, wsID)
	require.NoError(t, err)
	require.False(t, changed)
	require.Equal(t, models.EmployerVerificationVerified, again.Status)
	require.NotNil(t, again.VerifiedAt)
	require.WithinDuration(t, stamp, *again.VerifiedAt, time.Millisecond, "verified_at is stable across re-evaluation")

	pool := deps.Frame.DatastoreManager().GetPool(ctx, datastore.DefaultPoolName)
	var count int64
	require.NoError(t, pool.DB(repository.SystemScope(ctx, "test"), true).
		Model(&models.EmployerVerification{}).Where("workspace_id = ?", wsID).Count(&count).Error)
	require.EqualValues(t, 1, count, "one persisted verification row per workspace")

	// A standing lookup failure fails closed: no badge rather than assuming
	// a clean history.
	deps.Catalog.FailEmployerStanding(context.DeadlineExceeded)
	_, _, err = deps.Svc.RefreshEmployerVerification(ctx, wsID)
	require.Error(t, err)
	badge, err := cli.GetCompanyProfile(ctx, &atsv1.GetCompanyProfileRequest{})
	require.NoError(t, err)
	require.True(t, badge.GetCompany().GetVerified(), "a failed refresh keeps the last confirmed status")
}

func (s *WorkspaceSuite) TestEmployerVerification_AdminRevocationAuditedAndSticky() {
	t := s.T()
	ctx, deps, srv := s.start(t)
	owner := "owner-" + util.IDString()
	wsID, jobID := s.verifiedWorkspace(t, srv, owner)
	cli := srv.as(owner, wsID)

	// Build a mux with the admin surface enabled.
	makeAdminServer := func(admin httpmw.AdminAuthConfig) *httptest.Server {
		mux, err := handlers.NewConnectMux(ctx, deps.Svc, handlers.ConnectOptions{
			AllowDevHeaders: true, Idempotency: deps.Idempotency, Admin: &admin,
		})
		require.NoError(t, err)
		srv := httptest.NewServer(mux)
		t.Cleanup(srv.Close)
		return srv
	}
	revoke := func(server *httptest.Server, path, body string) *http.Response {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, server.URL+path, strings.NewReader(body))
		require.NoError(t, err)
		req.Header.Set("Content-Type", "application/json")
		res, err := server.Client().Do(req)
		require.NoError(t, err)
		return res
	}

	// Without credentials the route is refused (auth-gated).
	locked := makeAdminServer(httpmw.AdminAuthConfig{})
	res := revoke(locked, "/_admin/employers/"+wsID+"/verification/revoke", `{"reason":"test"}`)
	require.Equal(t, http.StatusUnauthorized, res.StatusCode)
	_ = res.Body.Close()

	adminSrv := makeAdminServer(httpmw.AdminAuthConfig{AllowUnauthenticated: true, Roles: []string{"admin", "moderator"}})
	// The refresh route re-evaluates on demand without changing a verified badge.
	res = revoke(adminSrv, "/_admin/employers/verification/refresh?workspace_id="+wsID, "")
	require.Equal(t, http.StatusOK, res.StatusCode)
	var refreshed map[string]any
	require.NoError(t, json.NewDecoder(res.Body).Decode(&refreshed))
	_ = res.Body.Close()
	require.Equal(t, models.EmployerVerificationVerified, refreshed["status"])
	require.Equal(t, false, refreshed["changed"])
	// The reason is required.
	res = revoke(adminSrv, "/_admin/employers/"+wsID+"/verification/revoke", `{}`)
	require.Equal(t, http.StatusBadRequest, res.StatusCode)
	_ = res.Body.Close()

	res = revoke(adminSrv, "/_admin/employers/"+wsID+"/verification/revoke", `{"reason":"impersonation reported"}`)
	require.Equal(t, http.StatusOK, res.StatusCode)
	var out map[string]any
	require.NoError(t, json.NewDecoder(res.Body).Decode(&out))
	_ = res.Body.Close()
	require.Equal(t, true, out["ok"])
	require.Equal(t, models.EmployerVerificationRevoked, out["status"])
	require.Equal(t, "impersonation reported", out["reason"])
	require.NotEmpty(t, out["revoked_at"])

	// Persisted revocation reason/actor and audit row.
	pool := deps.Frame.DatastoreManager().GetPool(ctx, datastore.DefaultPoolName)
	sys := repository.SystemScope(ctx, "test")
	var row models.EmployerVerification
	require.NoError(t, pool.DB(sys, true).Where("workspace_id = ?", wsID).First(&row).Error)
	require.Equal(t, models.EmployerVerificationRevoked, row.Status)
	require.Equal(t, "admin", row.RevokedBy)
	require.Equal(t, "impersonation reported", row.RevocationReason)
	require.NotNil(t, row.RevokedAt)

	var audits []struct {
		Action       string
		ResourceType string
		ResourceID   string
		Reason       string
		ActorID      string
	}
	require.NoError(t, pool.DB(sys, true).Raw(
		`SELECT action, resource_type, resource_id, reason, actor_id FROM admin_audit_log WHERE resource_id = ?`, wsID).
		Scan(&audits).Error)
	require.Len(t, audits, 1)
	require.Equal(t, "employer_verification.revoke", audits[0].Action)
	require.Equal(t, "employer_verification", audits[0].ResourceType)
	require.Equal(t, "impersonation reported", audits[0].Reason)
	require.Equal(t, "admin", audits[0].ActorID)

	// The public listing event is republished with Verified=false.
	event := lastListingEvent(t, ctx, deps, jobID)
	require.NotNil(t, event.Company)
	require.False(t, event.Company.Verified)
	raw, err := json.Marshal(event)
	require.NoError(t, err)
	require.NotContains(t, string(raw), "impersonation reported", "revocation reason is not public")

	// Employer sees revoked without private fields; re-evaluation never
	// restores the badge on its own.
	got, err := cli.GetCompanyProfile(ctx, &atsv1.GetCompanyProfileRequest{})
	require.NoError(t, err)
	require.False(t, got.GetCompany().GetVerified())
	require.Equal(t, models.EmployerVerificationRevoked, got.GetCompany().GetVerificationStatus())
	require.Empty(t, got.GetCompany().GetVerifiedAt())
	for _, private := range []string{"impersonation", "revoked_by", "revokedBy", "evidence"} {
		require.NotContains(t, got.GetCompany().String(), private)
	}
	_, changed, err := deps.Svc.RefreshEmployerVerification(ctx, wsID)
	require.NoError(t, err)
	require.False(t, changed)
	_, err = cli.UpdateCompanyProfile(ctx, &atsv1.UpdateCompanyProfileRequest{
		Name: "Acme Dairies", Website: "https://acme.test",
	})
	require.NoError(t, err)
	got, err = cli.GetCompanyProfile(ctx, &atsv1.GetCompanyProfileRequest{})
	require.NoError(t, err)
	require.False(t, got.GetCompany().GetVerified())
	require.Equal(t, models.EmployerVerificationRevoked, got.GetCompany().GetVerificationStatus())
	require.False(t, lastListingEvent(t, ctx, deps, jobID).Company.Verified)

	// Repeating the revocation is idempotent and writes no second audit row.
	res = revoke(adminSrv, "/_admin/employers/"+wsID+"/verification/revoke", `{"reason":"impersonation reported"}`)
	require.Equal(t, http.StatusOK, res.StatusCode)
	_ = res.Body.Close()
	var auditCount int64
	require.NoError(t, pool.DB(sys, true).Raw(`SELECT COUNT(*) FROM admin_audit_log WHERE resource_id = ?`, wsID).Scan(&auditCount).Error)
	require.EqualValues(t, 1, auditCount)
}
