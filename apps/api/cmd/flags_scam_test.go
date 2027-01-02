package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/adminaudit"
	"github.com/stawi-opportunities/opportunities/pkg/crawlaccept"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/jobqueue"
	"github.com/stawi-opportunities/opportunities/pkg/moderation"
)

type scamFlagRepo struct {
	*fakeFlagRepo
	count    int
	flag     *domain.OpportunityFlag
	resolved bool
}

func (f *scamFlagRepo) CountUnresolvedByOpportunity(context.Context, string) (int, error) {
	return f.count, nil
}
func (f *scamFlagRepo) GetByID(context.Context, string) (*domain.OpportunityFlag, error) {
	return f.flag, nil
}
func (f *scamFlagRepo) Resolve(context.Context, string, string, domain.FlagResolutionAction) error {
	f.resolved = true
	return nil
}

type fakeScamModeration struct {
	available  bool
	evalResult moderation.ScamActionResult
	evalErr    error
	evalSlug   string
	opResult   moderation.ScamActionResult
	opErr      error
	opSlug     string
	opReason   string
	opActor    string
}

func (f *fakeScamModeration) Available() bool { return f.available }
func (f *fakeScamModeration) EvaluateAndAct(_ context.Context, slug string) (moderation.ScamActionResult, error) {
	f.evalSlug = slug
	return f.evalResult, f.evalErr
}
func (f *fakeScamModeration) RecordOperatorRemoval(_ context.Context, slug, reason, actor string) (moderation.ScamActionResult, error) {
	f.opSlug, f.opReason, f.opActor = slug, reason, actor
	return f.opResult, f.opErr
}

type countingHider struct {
	calls int
	slug  string
	last  string
}

func (h *countingHider) Hide(_ context.Context, slug, reason string) error {
	h.calls++
	h.slug, h.last = slug, reason
	return nil
}

func TestHandleUserFlag_UsesScamClassifierRemovalAndKeepsInternalsPrivate(t *testing.T) {
	live := &job{Slug: "live", Kind: "job", Visibility: visibilityLive}
	seconds := int64(0)
	assessment := crawlaccept.ScamAssessment{
		Score: 95, Verdict: crawlaccept.ScamVerdictRemove, HoldReason: crawlaccept.HoldFee,
		Reasons: []crawlaccept.ScamReason{{Code: crawlaccept.ScamReasonFee, Detail: "asks the applicant to pay", Points: 60}},
	}
	scam := &fakeScamModeration{
		available: true,
		evalResult: moderation.ScamActionResult{
			Slug: "live", Action: moderation.ScamActionRemoved,
			HiddenReason: "moderation: scam classifier (score=95; fee,user_flags:1,source_informal)",
			HandledBy:    moderation.ScamHandledByClassifier, HandlingSeconds: &seconds,
			Evaluation: moderation.ScamEvaluation{Slug: "live", FlagCount: 1, Assessment: assessment},
		},
	}
	repo := &scamFlagRepo{fakeFlagRepo: &fakeFlagRepo{}, count: 1}
	a := &flagsAdmin{repo: repo, jobs: fakeJobsLookup{"live": live}, scam: scam}
	h := userFlagRoute(stubAuthenticator{subject: "profile-1"}, http.HandlerFunc(a.handleUserFlag))
	req := httptest.NewRequest(http.MethodPost, "/opportunities/live/flag", strings.NewReader(`{"reason":"scam"}`))
	req.SetPathValue("slug", "live")
	req.Header.Set("Authorization", "Bearer token")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	require.Equal(t, "live", scam.evalSlug, "the classifier evaluates the reported slug")
	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	require.Equal(t, true, body["auto_actioned"])
	require.NotContains(t, body, "hidden_reason", "moderation internals stay off the reporter response")
	require.NotContains(t, body, "scam_assessment")
}

func TestHandleUserFlag_ClassifierErrorFallsBackToFlagThreshold(t *testing.T) {
	live := &job{Slug: "live", Kind: "job", Visibility: visibilityLive}
	scam := &fakeScamModeration{available: true, evalErr: errors.New("db down")}
	hider := &countingHider{}
	repo := &scamFlagRepo{fakeFlagRepo: &fakeFlagRepo{}, count: domain.FlagAutoActionThreshold}
	a := &flagsAdmin{repo: repo, jobs: fakeJobsLookup{"live": live}, scam: scam, hider: hider}
	h := userFlagRoute(stubAuthenticator{subject: "profile-1"}, http.HandlerFunc(a.handleUserFlag))
	req := httptest.NewRequest(http.MethodPost, "/opportunities/live/flag", strings.NewReader(`{"reason":"scam"}`))
	req.SetPathValue("slug", "live")
	req.Header.Set("Authorization", "Bearer token")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	require.Equal(t, http.StatusCreated, rec.Code)
	require.Equal(t, 1, hider.calls)
	require.Equal(t, "live", hider.slug)
	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	require.Equal(t, true, body["auto_actioned"])
}

type recordingAudit struct {
	changes []adminaudit.Change
}

func (r *recordingAudit) Record(_ context.Context, c adminaudit.Change) error {
	r.changes = append(r.changes, c)
	return nil
}

func TestHandleResolve_HideRecordsHandlingTimeAndAuditVisibility(t *testing.T) {
	prev := adminAudit
	audit := &recordingAudit{}
	adminAudit = audit
	t.Cleanup(func() { adminAudit = prev })

	flag := &domain.OpportunityFlag{OpportunitySlug: "scam-slug", Reason: domain.FlagScam}
	repo := &scamFlagRepo{fakeFlagRepo: &fakeFlagRepo{}, flag: flag}
	hider := &countingHider{}
	seconds := int64(3600)
	scam := &fakeScamModeration{
		available: true,
		opResult: moderation.ScamActionResult{
			Slug: "scam-slug", Action: moderation.ScamActionRemoved, HandledBy: moderation.ScamHandledByOperator,
			HandlingSeconds: &seconds,
			Evaluation: moderation.ScamEvaluation{Slug: "scam-slug", Assessment: crawlaccept.ScamAssessment{
				Score: 95, Verdict: crawlaccept.ScamVerdictRemove,
				Reasons: []crawlaccept.ScamReason{{Code: crawlaccept.ScamReasonFee, Points: 60}},
			}},
		},
	}
	a := &flagsAdmin{repo: repo, hider: hider, scam: scam}
	req := withClaims(httptest.NewRequest(http.MethodPost, "/admin/flags/f1/resolve",
		strings.NewReader(`{"action":"hide","note":"confirmed scam"}`)), "admin")
	req.SetPathValue("id", "f1")
	rec := httptest.NewRecorder()
	a.handleResolve(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.True(t, repo.resolved)
	require.Equal(t, 1, hider.calls)
	require.Equal(t, "flag_resolved_hide: confirmed scam", hider.last)
	require.Equal(t, "scam-slug", scam.opSlug)
	require.Equal(t, "flag_resolved_hide: confirmed scam", scam.opReason)
	require.Equal(t, "p1", scam.opActor)

	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	require.Equal(t, true, body["hidden"])
	require.EqualValues(t, 3600, body["handling_seconds"])
	require.EqualValues(t, 95, body["scam_score"])
	require.NotEmpty(t, body["scam_reasons"])

	// The audit outcome carries the handling time for operators.
	require.NotEmpty(t, audit.changes)
	var outcome adminaudit.Change
	for _, c := range audit.changes {
		if c.Action == "flag.resolve" && c.Phase == adminaudit.PhaseOutcome {
			outcome = c
		}
	}
	require.NotNil(t, outcome.After)
	b, err := json.Marshal(outcome.After)
	require.NoError(t, err)
	require.Contains(t, string(b), `"handling_seconds":3600`)
	require.Contains(t, string(b), `"hidden":true`)
}

func TestHandleResolve_NonScamHideDoesNotRecordScamRemoval(t *testing.T) {
	flag := &domain.OpportunityFlag{OpportunitySlug: "spam-slug", Reason: domain.FlagSpam}
	repo := &scamFlagRepo{fakeFlagRepo: &fakeFlagRepo{}, flag: flag}
	hider := &countingHider{}
	scam := &fakeScamModeration{available: true}
	a := &flagsAdmin{repo: repo, hider: hider, scam: scam}
	req := withClaims(httptest.NewRequest(http.MethodPost, "/admin/flags/f1/resolve",
		strings.NewReader(`{"action":"hide","note":"spam"}`)), "admin")
	req.SetPathValue("id", "f1")
	rec := httptest.NewRecorder()
	a.handleResolve(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Equal(t, 1, hider.calls)
	require.Empty(t, scam.opSlug, "a non-scam hide is not a confirmed scam removal")
}

func TestModerationVisibility_PublicStripsAdminShows(t *testing.T) {
	attrs := map[string]any{
		"categories": []any{"cleaning"},
		"moderation": map[string]any{"assessment": map[string]any{"score": 95}},
	}
	require.NotContains(t, publicAttributes(attrs), "moderation")
	require.Equal(t, []any{"cleaning"}, publicAttributes(attrs)["categories"])

	raw, err := json.Marshal(attrs)
	require.NoError(t, err)
	rec := &jobqueue.OpportunityRecord{Slug: "held", Kind: "job", Title: "Cleaner", Attributes: raw}
	out := toAdminOpportunity(rec)
	require.Contains(t, out.Attributes, "moderation", "moderators see the classifier record in admin detail")
}
