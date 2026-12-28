package tests

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/apps/ats/service/handlers"
)

// TestBrowserWireShapes drives the Connect JSON API exactly as the Hire web
// app does (POST, snake_case request bodies, dev identity headers): an
// employer posts and lists a job, a candidate applies from their own
// tenancy (consent, cover note) and sees it in ListMyApplications, and the
// employer works the pipeline. It checks
// the response shapes the app has to read: protojson camelCase keys with
// zero values left out, and Connect error bodies carrying a code.
//
// With HIRE_RECORD_OUT=<file> it also writes every response body to that
// file; ui/e2e/fixtures/hire-recorded.json is produced this way and the
// Hire e2e mock is checked against it.
func (s *ConnectSuite) TestBrowserWireShapes() {
	t := s.T()
	ctx, deps := s.CreateService(t)

	mux, err := handlers.NewConnectMux(ctx, deps.Svc, handlers.ConnectOptions{
		AllowDevHeaders: true,
		Idempotency:     deps.Idempotency,
	})
	require.NoError(t, err)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	recorded := map[string]json.RawMessage{}
	// who: an identity (tenant, partition, profile) as the dev headers carry
	// it, and the company workspace an employer call acts in (X-Workspace-Id).
	type who struct{ tenant, partition, profile, workspace string }
	rec := who{"t1", "p1", "rec-1", ""}
	cand := who{"t-cand", "p-cand", "cand-1", ""}
	call := func(as who, method string, body any, wantStatus int) map[string]any {
		t.Helper()
		raw, mErr := json.Marshal(body)
		require.NoError(t, mErr)
		req, rErr := http.NewRequestWithContext(t.Context(), http.MethodPost,
			srv.URL+"/ats.v1.AtsService/"+method, bytes.NewReader(raw))
		require.NoError(t, rErr)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Connect-Protocol-Version", "1")
		req.Header.Set("X-Profile-ID", as.profile)
		req.Header.Set("X-Tenant-ID", as.tenant)
		req.Header.Set("X-Partition-ID", as.partition)
		if as.workspace != "" {
			req.Header.Set(handlers.WorkspaceHeader, as.workspace)
		}
		res, dErr := srv.Client().Do(req)
		require.NoError(t, dErr)
		defer func() { _ = res.Body.Close() }()
		var buf bytes.Buffer
		_, cErr := buf.ReadFrom(res.Body)
		require.NoError(t, cErr)
		require.Equal(t, wantStatus, res.StatusCode, "%s: %s", method, buf.String())
		key := method
		if wantStatus != http.StatusOK {
			key = method + ":error"
		}
		recorded[key] = json.RawMessage(bytes.Clone(buf.Bytes()))
		out := map[string]any{}
		require.NoError(t, json.Unmarshal(buf.Bytes(), &out), method)
		return out
	}
	obj := func(m map[string]any, k string) map[string]any {
		t.Helper()
		v, ok := m[k].(map[string]any)
		require.True(t, ok, "missing object %q in %v", k, m)
		return v
	}
	first := func(m map[string]any, k string) map[string]any {
		t.Helper()
		v, ok := m[k].([]any)
		require.True(t, ok, "missing list %q in %v", k, m)
		require.NotEmpty(t, v, k)
		o, ok := v[0].(map[string]any)
		require.True(t, ok)
		return o
	}
	camel := func(o map[string]any, keys ...string) {
		t.Helper()
		for _, k := range keys {
			require.Contains(t, o, k)
			if sk := snake(k); sk != k {
				require.NotContains(t, o, sk, "snake_case key on the wire")
			}
		}
	}

	rules := []map[string]any{}
	for wd := 0; wd < 7; wd++ {
		rules = append(rules, map[string]any{"weekday": wd, "start": "00:00", "end": "23:59"})
	}
	// The employer's company workspace: every employer call below acts in it.
	ws := obj(call(rec, "CreateWorkspace", map[string]any{"name": "Acme Dairies"}, http.StatusOK), "workspace")
	camel(ws, "id", "name", "partitionId", "role")
	rec.workspace, _ = ws["id"].(string)
	first(call(rec, "ListMyWorkspaces", map[string]any{}, http.StatusOK), "workspaces")
	company := obj(call(rec, "GetCompanyProfile", map[string]any{}, http.StatusOK), "company")
	camel(company, "profileId", "name")
	require.Equal(t, "Acme Dairies", company["name"])
	updatedCompany := obj(call(rec, "UpdateCompanyProfile", map[string]any{
		"name": "Acme Dairies", "logo_url": "https://cdn.acme.test/logo.png",
		"description": "A farmer-owned dairy.", "website": "https://acme.test",
		"industry": "Dairy", "country": "KE", "city": "Nakuru",
	}, http.StatusOK), "company")
	camel(updatedCompany, "profileId", "name", "logoUrl", "description", "website", "industry", "country", "city")
	require.True(t, strings.HasPrefix(updatedCompany["logoUrl"].(string), "https://files.test/files/v1/public/media/service_file/logo-"))
	uploadedCompany := obj(call(rec, "UploadCompanyLogo", map[string]any{
		"filename": "logo.png", "content_type": "image/png",
		"data": base64.StdEncoding.EncodeToString(fakeLogoPNG()),
	}, http.StatusOK), "company")
	camel(uploadedCompany, "logoUrl")
	require.True(t, strings.HasPrefix(uploadedCompany["logoUrl"].(string), "https://files.test/files/v1/public/media/service_file/logo-"))
	member := first(call(rec, "ListMembers", map[string]any{}, http.StatusOK), "members")
	camel(member, "profileId", "role")
	invite := call(rec, "InviteMember", map[string]any{"email": "mate@example.com", "role": "recruiter"}, http.StatusOK)
	require.NotEmpty(t, invite["inviteUrl"])
	camel(obj(invite, "invite"), "id", "email", "role", "status", "expiresAt")
	first(call(rec, "ListInvites", map[string]any{}, http.StatusOK), "invites")

	call(rec, "SetMyAvailability", map[string]any{"timezone": "UTC", "rules": rules}, http.StatusOK)
	avail := obj(call(rec, "GetMyAvailability", map[string]any{}, http.StatusOK), "availability")
	camel(avail, "profileId", "timezone", "rules")

	call(rec, "GetDashboard", map[string]any{}, http.StatusOK)
	job := obj(call(rec, "CreateJob", map[string]any{
		"title": "Wire Role", "description": "Shapes", "location": "Nairobi", "status": "open",
		"employer_name": "Acme Dairies",
	}, http.StatusOK), "job")
	camel(job, "id", "tenantId", "partitionId", "createdAt", "employerName")
	require.NotContains(t, job, "opportunityId", "zero values are left out")
	jobID, _ := job["id"].(string)
	// A second job, so one-per-page listing has a next page.
	call(rec, "CreateJob", map[string]any{
		"title": "Second Role", "description": "More shapes", "location": "Kisumu", "employer_name": "Acme Dairies",
	}, http.StatusOK)
	jobs := call(rec, "ListJobs", map[string]any{"status": "", "page_size": 1}, http.StatusOK)
	require.NotEmpty(t, jobs["nextPageToken"], "a page token when more jobs follow")

	pub := obj(call(rec, "PublishJob", map[string]any{"id": jobID}, http.StatusOK), "job")
	camel(pub, "opportunityId", "publishedAt")
	require.Equal(t, "published", pub["visibility"])
	require.Equal(t, jobID, pub["opportunityId"], "the listing id is the job id")

	// The candidate applies from their own account (any tenancy).
	applied := obj(call(cand, "ApplyToJob", map[string]any{
		"job_id": jobID, "consent": true, "cover_note": "Keen to join the dairy team.",
	}, http.StatusOK), "application")
	camel(applied, "jobId", "profileId", "coverNote", "consentAt")
	mine := first(call(cand, "ListMyApplications", map[string]any{}, http.StatusOK), "applications")
	camel(mine, "jobTitle", "employerName")
	require.Equal(t, "Acme Dairies", mine["employerName"])

	// The candidate sees the interview proposed on their own application and
	// books it themselves (no workspace). (Before the hand-added profile, so the
	// recorded AdvanceApplication is that one, with its summary.)
	appliedID, _ := applied["id"].(string)
	call(rec, "AdvanceApplication", map[string]any{"id": appliedID, "to_stage": "screen"}, http.StatusOK)
	candIV := obj(call(rec, "ProposeInterview", map[string]any{
		"application_id": appliedID, "duration_min": 30, "type": "screen",
	}, http.StatusOK), "interview")
	candIVID, _ := candIV["id"].(string)
	myIV := first(call(cand, "ListMyInterviews", map[string]any{"application_id": appliedID}, http.StatusOK), "interviews")
	require.NotContains(t, myIV, "panel", "the panel is the employer's")
	mySlot := first(call(cand, "ListMyInterviewSlots", map[string]any{
		"application_id": appliedID, "interview_id": candIVID,
	}, http.StatusOK), "slots")
	camel(obj(call(cand, "BookMyInterview", map[string]any{
		"application_id": appliedID, "interview_id": candIVID, "start": mySlot["start"], "end": mySlot["end"],
	}, http.StatusOK), "interview"), "slotStart", "slotEnd")

	// The employer adds another profile by hand.
	app := obj(call(rec, "CreateApplication", map[string]any{
		"job_id": jobID, "profile_id": "prof_jane_doe", "summary": "Strong fit",
	}, http.StatusOK), "application")
	camel(app, "jobId", "profileId")
	appID, _ := app["id"].(string)
	apps := call(rec, "ListApplications", map[string]any{"job_id": jobID}, http.StatusOK)
	list, _ := apps["applications"].([]any)
	require.Len(t, list, 2)
	var sawCover bool
	for _, a := range list {
		if m, _ := a.(map[string]any); m["coverNote"] != nil {
			camel(m, "coverNote", "consentAt", "source")
			require.Equal(t, "apply_form", m["source"])
			sawCover = true
		}
	}
	require.True(t, sawCover, "the employer sees the candidate's cover note and consent time")

	call(rec, "AdvanceApplication", map[string]any{"id": appID, "to_stage": "screen"}, http.StatusOK)
	call(rec, "ListTalent", map[string]any{"job_id": jobID, "limit": 20}, http.StatusOK)

	iv := obj(call(rec, "ProposeInterview", map[string]any{
		"application_id": appID, "duration_min": 30, "type": "screen",
	}, http.StatusOK), "interview")
	camel(iv, "applicationId", "durationMin")
	ivID, _ := iv["id"].(string)
	call(rec, "ListInterviews", map[string]any{"application_id": appID}, http.StatusOK)
	slot := first(call(rec, "ListInterviewSlots", map[string]any{"interview_id": ivID}, http.StatusOK), "slots")
	booked := obj(call(rec, "BookInterview", map[string]any{
		"interview_id": ivID, "start": slot["start"], "end": slot["end"],
	}, http.StatusOK), "interview")
	camel(booked, "slotStart", "slotEnd")
	call(rec, "GetInterviewICS", map[string]any{"interview_id": ivID}, http.StatusOK)

	call(rec, "UnpublishJob", map[string]any{"id": jobID}, http.StatusOK)
	call(rec, "CloseJob", map[string]any{"id": jobID}, http.StatusOK)

	// Errors: Connect JSON {code, message}.
	bad := call(rec, "CreateJob", map[string]any{"title": ""}, http.StatusBadRequest)
	require.Equal(t, "invalid_argument", bad["code"])
	require.NotEmpty(t, bad["message"])
	missing := call(rec, "CloseJob", map[string]any{"id": "no-such-job"}, http.StatusNotFound)
	require.Equal(t, "not_found", missing["code"])
	noWS := call(who{rec.tenant, rec.partition, rec.profile, ""}, "ListJobs", map[string]any{}, http.StatusForbidden)
	require.Equal(t, "permission_denied", noWS["code"], "an employer call names its workspace")

	if out := os.Getenv("HIRE_RECORD_OUT"); out != "" {
		data, mErr := json.MarshalIndent(recorded, "", "  ")
		require.NoError(t, mErr)
		require.NoError(t, os.WriteFile(out, append(data, '\n'), 0o600))
	}
}

// snake turns a camelCase protojson key back into its proto field name.
func snake(k string) string {
	var b strings.Builder
	for _, r := range k {
		if r >= 'A' && r <= 'Z' {
			b.WriteByte('_')
			b.WriteRune(r + ('a' - 'A'))
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}
