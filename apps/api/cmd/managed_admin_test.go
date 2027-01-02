package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/adminaudit"
)

type managedProxyCall struct {
	method, path, query, auth, body string
}

func managedProxyServer(t *testing.T, status int, response string, calls *[]managedProxyCall, mu *sync.Mutex) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		*calls = append(*calls, managedProxyCall{
			method: r.Method, path: r.URL.Path, query: r.URL.RawQuery,
			auth: r.Header.Get("Authorization"), body: string(body),
		})
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(response))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestManagedAdmin_AdminOnly(t *testing.T) {
	var calls []managedProxyCall
	var mu sync.Mutex
	srv := managedProxyServer(t, http.StatusOK, `{"items":[]}`, &calls, &mu)
	mux := http.NewServeMux()
	registerManagedAdmin(mux, newMatchingAdminProxy(context.Background(), srv.URL))

	req := httptest.NewRequest(http.MethodGet, "/admin/managed/queue", nil)
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, req)
	require.Equal(t, http.StatusUnauthorized, rr.Code)

	req = asVerified(httptest.NewRequest(http.MethodGet, "/admin/managed/queue", nil), operatorClaims("candidate"))
	rr = httptest.NewRecorder()
	mux.ServeHTTP(rr, req)
	require.Equal(t, http.StatusForbidden, rr.Code)

	req = asVerified(httptest.NewRequest(http.MethodPost, "/admin/managed/subscribers/prof_1/applications",
		strings.NewReader(`{"job_title":"Cook"}`)), operatorClaims("member"))
	rr = httptest.NewRecorder()
	mux.ServeHTTP(rr, req)
	require.Equal(t, http.StatusForbidden, rr.Code)
	require.Empty(t, calls, "unauthorized calls must never reach matching")
}

func TestManagedAdmin_QueueProxiesQueryAndReturnsJSON(t *testing.T) {
	var calls []managedProxyCall
	var mu sync.Mutex
	srv := managedProxyServer(t, http.StatusOK, `{"items":[{"candidate_id":"prof_1"}],"filter":"all","count":1}`, &calls, &mu)
	rec := &fakeRecorder{}
	prev := adminAudit
	adminAudit = rec
	t.Cleanup(func() { adminAudit = prev })

	mux := http.NewServeMux()
	registerManagedAdmin(mux, newMatchingAdminProxy(context.Background(), srv.URL))
	req := asVerified(httptest.NewRequest(http.MethodGet, "/admin/managed/queue?status=all&limit=10&offset=2&ignored=x", nil), operatorClaims("admin"))
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, req)
	require.Equal(t, http.StatusOK, rr.Code)
	require.Equal(t, "no-store", rr.Header().Get("Cache-Control"))
	require.JSONEq(t, `{"items":[{"candidate_id":"prof_1"}],"filter":"all","count":1}`, rr.Body.String())
	require.Len(t, calls, 1)
	require.Equal(t, http.MethodGet, calls[0].method)
	require.Equal(t, "/_admin/managed/queue", calls[0].path)
	require.Equal(t, "limit=10&offset=2&status=all", calls[0].query)
	require.Equal(t, "Bearer x.y.z", calls[0].auth)
	require.Empty(t, rec.changes, "reads are not audited")
}

func TestManagedAdmin_RecordApplicationAuditsAndForwards(t *testing.T) {
	var calls []managedProxyCall
	var mu sync.Mutex
	response := `{"application_id":"app_1","opportunity_id":"opp_1","candidate_id":"prof_1","created":true,"recorded_by":{"type":"staff","id":"p1","recorded_at":"2027-01-01T00:00:00Z"}}`
	srv := managedProxyServer(t, http.StatusCreated, response, &calls, &mu)
	rec := &fakeRecorder{}
	prev := adminAudit
	adminAudit = rec
	t.Cleanup(func() { adminAudit = prev })

	mux := http.NewServeMux()
	registerManagedAdmin(mux, newMatchingAdminProxy(context.Background(), srv.URL))
	req := asVerified(httptest.NewRequest(http.MethodPost, "/admin/managed/subscribers/prof_1/applications",
		strings.NewReader(`{"job_title":"Cook","reason":"called the seeker"}`)), operatorClaims("admin"))
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, req)
	require.Equal(t, http.StatusCreated, rr.Code)
	require.JSONEq(t, response, rr.Body.String())
	require.Len(t, calls, 1)
	require.Equal(t, http.MethodPost, calls[0].method)
	require.Equal(t, "/_admin/managed/subscribers/prof_1/applications", calls[0].path)
	require.JSONEq(t, `{"job_title":"Cook"}`, calls[0].body)
	require.Equal(t, "Bearer x.y.z", calls[0].auth)

	require.Len(t, rec.changes, 2)
	require.Equal(t, adminaudit.PhaseIntent, rec.changes[0].Phase)
	require.Equal(t, adminaudit.PhaseOutcome, rec.changes[1].Phase)
	for _, c := range rec.changes {
		require.Equal(t, "p1", c.ActorID)
		require.Equal(t, "managed.application.record", c.Action)
		require.Equal(t, "managed_application", c.ResourceType)
		require.Equal(t, "prof_1", c.ResourceID)
		require.Equal(t, "called the seeker", c.Reason)
	}
	afterRaw, err := json.Marshal(rec.changes[1].After)
	require.NoError(t, err)
	var after map[string]any
	require.NoError(t, json.Unmarshal(afterRaw, &after))
	require.Equal(t, "app_1", after["application_id"])
	require.Equal(t, true, after["created"])
}

func TestManagedAdmin_RecordOutcomeAuditsAndPreservesErrorStatus(t *testing.T) {
	var calls []managedProxyCall
	var mu sync.Mutex
	srv := managedProxyServer(t, http.StatusConflict, `{"error":{"code":"not_managed","message":"candidate is not an active Managed subscriber"}}`, &calls, &mu)
	rec := &fakeRecorder{}
	prev := adminAudit
	adminAudit = rec
	t.Cleanup(func() { adminAudit = prev })

	mux := http.NewServeMux()
	registerManagedAdmin(mux, newMatchingAdminProxy(context.Background(), srv.URL))
	req := asVerified(httptest.NewRequest(http.MethodPost,
		"/admin/managed/subscribers/prof_1/applications/app_1/outcomes",
		strings.NewReader(`{"stage":"interview","reason":"phone screen"}`)), operatorClaims("admin"))
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, req)
	require.Equal(t, http.StatusConflict, rr.Code)
	require.Contains(t, rr.Body.String(), "not_managed")
	require.Len(t, calls, 1)
	require.Equal(t, "/_admin/managed/subscribers/prof_1/applications/app_1/outcomes", calls[0].path)
	require.JSONEq(t, `{"stage":"interview"}`, calls[0].body)
	require.Len(t, rec.changes, 2)
	require.Equal(t, adminaudit.PhaseIntent, rec.changes[0].Phase)
	require.Equal(t, adminaudit.PhaseOutcome, rec.changes[1].Phase)
	require.Equal(t, "managed.application.outcome", rec.changes[1].Action)
	require.Equal(t, "app_1", rec.changes[1].ResourceID)
	afterRaw, err := json.Marshal(rec.changes[1].After)
	require.NoError(t, err)
	var after map[string]any
	require.NoError(t, json.Unmarshal(afterRaw, &after))
	require.Equal(t, float64(http.StatusConflict), after["status"])
}

func TestManagedAdmin_UnavailableWithoutMatchingProxy(t *testing.T) {
	mux := http.NewServeMux()
	registerManagedAdmin(mux, nil)
	req := asVerified(httptest.NewRequest(http.MethodGet, "/admin/managed/queue", nil), operatorClaims("admin"))
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, req)
	require.Equal(t, http.StatusServiceUnavailable, rr.Code)
	require.Contains(t, rr.Body.String(), "matching_unavailable")
}
