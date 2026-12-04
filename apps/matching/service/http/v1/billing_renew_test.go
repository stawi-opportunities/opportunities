package v1_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	v1 "github.com/stawi-opportunities/opportunities/apps/matching/service/http/v1"
	"github.com/stawi-opportunities/opportunities/pkg/billing"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
)

// fakeRenewer is the billing renewal boundary.
type fakeRenewer struct {
	res    billing.RenewResult
	err    error
	called []billing.RenewTarget
}

func (f *fakeRenewer) Renew(_ context.Context, t billing.RenewTarget) (billing.RenewResult, error) {
	f.called = append(f.called, t)
	return f.res, f.err
}

func pausedCandidate() *domain.CandidateProfile {
	c := &domain.CandidateProfile{ProfileID: "cand_1", Subscription: domain.SubscriptionPastDue,
		PlanID: "starter", BillingSubscriptionID: "sub_1"}
	c.ID = "cand_1"
	return c
}

func renewCall(t *testing.T, deps v1.RenewDeps, method string) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(method, "/billing/renew", nil)
	req.Header.Set("X-Candidate-ID", "cand_1")
	rec := httptest.NewRecorder()
	httpmw.NewCandidateAuth(nil)(v1.RenewHandler(deps)).ServeHTTP(rec, req)
	body := map[string]any{}
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	return rec, body
}

func TestRenewHandler_Refusals(t *testing.T) {
	t.Parallel()
	active := pausedCandidate()
	active.Subscription = domain.SubscriptionPaid
	noSub := pausedCandidate()
	noSub.BillingSubscriptionID = ""
	tests := []struct {
		name     string
		method   string
		cand     *domain.CandidateProfile
		readErr  error
		renewer  *fakeRenewer
		wantCode int
		wantBody string
	}{
		{"GET is not allowed", http.MethodGet, pausedCandidate(), nil, &fakeRenewer{}, http.StatusMethodNotAllowed, "method_not_allowed"},
		{"no renewer wired", http.MethodPost, pausedCandidate(), nil, nil, http.StatusServiceUnavailable, "billing_unavailable"},
		{"candidate lookup fails", http.MethodPost, nil, errors.New("db down"), &fakeRenewer{}, http.StatusBadGateway, "candidate_lookup_failed"},
		{"no candidate", http.MethodPost, nil, nil, &fakeRenewer{}, http.StatusConflict, "not_paused"},
		{"active plan", http.MethodPost, active, nil, &fakeRenewer{}, http.StatusConflict, "not_paused"},
		{"paused without a billing subscription", http.MethodPost, noSub, nil, &fakeRenewer{}, http.StatusConflict, "not_paused"},
		{"in flight", http.MethodPost, pausedCandidate(), nil,
			&fakeRenewer{err: billing.ErrRenewalInFlight}, http.StatusConflict, "payment_in_progress"},
		{"nothing to pay", http.MethodPost, pausedCandidate(), nil,
			&fakeRenewer{err: billing.ErrNoOutstandingRenewal}, http.StatusConflict, "no_outstanding_invoice"},
		{"plan ended", http.MethodPost, pausedCandidate(), nil,
			&fakeRenewer{err: billing.ErrPlanEnded}, http.StatusConflict, "plan_ended"},
		{"billing not configured", http.MethodPost, pausedCandidate(), nil,
			&fakeRenewer{err: billing.ErrGatewayUnavailable}, http.StatusServiceUnavailable, "billing_unavailable"},
		{"billing error", http.MethodPost, pausedCandidate(), nil,
			&fakeRenewer{err: errors.New("boom")}, http.StatusBadGateway, "renew_failed"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			deps := v1.RenewDeps{Candidates: &fakeCandidateReader{candidate: tc.cand, err: tc.readErr}}
			if tc.renewer != nil {
				deps.Renewer = tc.renewer
			}
			rec, _ := renewCall(t, deps, tc.method)
			require.Equal(t, tc.wantCode, rec.Code, rec.Body.String())
			require.Contains(t, rec.Body.String(), tc.wantBody)
		})
	}
}

func TestRenewHandler_Outcomes(t *testing.T) {
	t.Parallel()
	end := time.Date(2027, 2, 3, 10, 0, 0, 0, time.UTC)
	tests := []struct {
		name string
		res  billing.RenewResult
		want map[string]any
	}{
		{"redirect to the renewal pay page",
			billing.RenewResult{Status: billing.RenewRedirect, PageURL: "https://pay.test/c/r", SessionRef: "sess_r"},
			map[string]any{"status": "redirect", "redirect_url": "https://pay.test/c/r", "prompt_id": "sess_r"}},
		{"already restored",
			billing.RenewResult{Status: billing.RenewActive, PeriodEnd: end},
			map[string]any{"status": "active", "access_until": "2027-02-03T10:00:00Z"}},
		{"billing confirming", billing.RenewResult{Status: billing.RenewConfirming}, map[string]any{"status": "confirming"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := &fakeRenewer{res: tc.res}
			rec, body := renewCall(t, v1.RenewDeps{Candidates: &fakeCandidateReader{candidate: pausedCandidate()}, Renewer: r},
				http.MethodPost)
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			require.Equal(t, tc.want, body)
			require.Equal(t, []billing.RenewTarget{{CandidateID: "cand_1", PlanID: "starter", BillingSubscriptionID: "sub_1"}}, r.called)
		})
	}
}

// seqCandidateReader answers each lookup with the next row (the last repeats).
type seqCandidateReader struct{ rows []*domain.CandidateProfile }

func (r *seqCandidateReader) ResolveByProfileID(context.Context, string) (*domain.CandidateProfile, error) {
	c := r.rows[0]
	if len(r.rows) > 1 {
		r.rows = r.rows[1:]
	}
	return c, nil
}

// A plan billing ended, but restored meanwhile (a payment landed), is
// answered active from the stored row, not plan_ended.
func TestRenewHandler_PlanEndedButRestoredIsActive(t *testing.T) {
	t.Parallel()
	end := time.Date(2027, 3, 1, 9, 0, 0, 0, time.UTC)
	restored := pausedCandidate()
	restored.Subscription, restored.CurrentPeriodEnd = domain.SubscriptionPaid, &end
	rec, body := renewCall(t, v1.RenewDeps{
		Candidates: &seqCandidateReader{rows: []*domain.CandidateProfile{pausedCandidate(), restored}},
		Renewer:    &fakeRenewer{err: billing.ErrPlanEnded},
	}, http.MethodPost)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Equal(t, map[string]any{"status": "active", "access_until": "2027-03-01T09:00:00Z"}, body)
}

// fakeLifecycleCandidates is the candidate store of /billing/cancel.
type fakeLifecycleCandidates struct {
	cand     *domain.CandidateProfile
	applyErr error
	changes  []billing.SubscriptionChange
}

func (f *fakeLifecycleCandidates) ResolveByProfileID(context.Context, string) (*domain.CandidateProfile, error) {
	return f.cand, nil
}

func (f *fakeLifecycleCandidates) ScheduleCancelAtPeriodEnd(context.Context, string) (time.Time, error) {
	return time.Time{}, errors.New("not a pass")
}

func (f *fakeLifecycleCandidates) ApplySubscriptionChange(_ context.Context, ch billing.SubscriptionChange) (bool, error) {
	f.changes = append(f.changes, ch)
	return f.applyErr == nil, f.applyErr
}

func (f *fakeLifecycleCandidates) ChangePlan(context.Context, string, string, bool) error { return nil }

// cancelCollection is billing's CancelSubscription boundary.
type cancelCollection struct {
	billing.NopCollectionClient
	err error
}

func (c cancelCollection) CancelSubscription(context.Context, string) (billing.CancelSubscriptionResult, error) {
	return billing.CancelSubscriptionResult{}, c.err
}

func TestCancelHandler_PausedPlan(t *testing.T) {
	t.Parallel()
	lost := fmt.Errorf("billing: cancel subscription sub_1: %w", billing.ErrSubscriptionNotFound)
	tests := []struct {
		name     string
		cand     func() *domain.CandidateProfile
		cancel   error
		applyErr error
		wantCode int
		wantKind billing.ChangeKind
	}{
		{"cancelled in billing: ended now", pausedCandidate, nil, nil, http.StatusOK, billing.ChangeCancelled},
		{"billing no longer has it: released", pausedCandidate, lost, nil, http.StatusOK, billing.ChangeGone},
		{"ended in billing but not locally: an error, not success", pausedCandidate, nil, errors.New("db down"),
			http.StatusBadGateway, billing.ChangeCancelled},
		{"billing failing: nothing changed", pausedCandidate, errors.New("unavailable"), nil, http.StatusBadGateway, ""},
		{"a paid plan billing cannot find: an error", func() *domain.CandidateProfile {
			c := pausedCandidate()
			c.Subscription = domain.SubscriptionPaid
			return c
		}, lost, nil, http.StatusBadGateway, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			store := &fakeLifecycleCandidates{cand: tc.cand(), applyErr: tc.applyErr}
			req := httptest.NewRequest(http.MethodPost, "/billing/cancel", nil)
			req.Header.Set("X-Candidate-ID", "cand_1")
			rec := httptest.NewRecorder()
			httpmw.NewCandidateAuth(nil)(v1.CancelHandler(v1.BillingLifecycleDeps{
				Candidates: store, Collection: cancelCollection{err: tc.cancel},
			})).ServeHTTP(rec, req)
			require.Equal(t, tc.wantCode, rec.Code, rec.Body.String())
			if tc.wantKind == "" {
				require.Empty(t, store.changes)
				return
			}
			require.Len(t, store.changes, 1)
			require.Equal(t, tc.wantKind, store.changes[0].Kind)
			require.Equal(t, "sub_1", store.changes[0].SubscriptionID)
		})
	}
}
