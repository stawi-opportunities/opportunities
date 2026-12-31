package v1_test

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	v1 "github.com/stawi-opportunities/opportunities/apps/matching/service/http/v1"
	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
	"github.com/stawi-opportunities/opportunities/pkg/matching"
)

type recordingRecommendationReleaser struct {
	calls []struct{ candidate, opportunity, status, reason string }
}

func (r *recordingRecommendationReleaser) ReleasePendingForOpportunity(_ context.Context, candidateID, opportunityID, status, reason string) error {
	r.calls = append(r.calls, struct{ candidate, opportunity, status, reason string }{candidateID, opportunityID, status, reason})
	return nil
}

func TestSavedJobsHandler_ProgressAndReleaseClearPendingRecommendation(t *testing.T) {
	t.Parallel()
	rel := &recordingRecommendationReleaser{}
	h := httpmw.NewCandidateAuth(nil)(v1.SavedJobsHandler(v1.SavedJobsDeps{
		Store: &fakeSaver{}, Recommendations: rel,
	}))

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/me/saved-jobs", bytes.NewBufferString(`{"opportunity_id":"opp_1"}`))
	req.Header.Set("X-Candidate-ID", "cand_1")
	h.ServeHTTP(rec, req)
	require.Equal(t, http.StatusNoContent, rec.Code)
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodDelete, "/me/saved-jobs/opp_1", nil)
	req.Header.Set("X-Candidate-ID", "cand_1")
	req.SetPathValue("opportunity_id", "opp_1")
	h.ServeHTTP(rec, req)
	require.Equal(t, http.StatusNoContent, rec.Code)

	require.Equal(t, []struct{ candidate, opportunity, status, reason string }{
		{"cand_1", "opp_1", matching.RecommendationProgressed, "saved"},
		{"cand_1", "opp_1", matching.RecommendationReleased, "archived"},
	}, rel.calls)
}

func TestApplicationsHandler_ApplyClearsPendingRecommendation(t *testing.T) {
	t.Parallel()
	rel := &recordingRecommendationReleaser{}
	st := &fakeStarter{appID: "app_1", appliedAt: time.Now()}
	h := httpmw.NewCandidateAuth(nil)(v1.ApplicationsHandler(v1.ApplicationsDeps{
		Starter: st, Recommendations: rel,
	}))
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/me/applications", bytes.NewBufferString(`{"opportunity_id":"opp_2"}`))
	req.Header.Set("X-Candidate-ID", "cand_2")
	h.ServeHTTP(rec, req)
	require.Equal(t, http.StatusCreated, rec.Code)
	require.Equal(t, []struct{ candidate, opportunity, status, reason string }{
		{"cand_2", "opp_2", matching.RecommendationProgressed, "applied"},
	}, rel.calls)
}

func TestMatchFeedbackHandler_NotForMeClearsPendingRecommendation(t *testing.T) {
	t.Parallel()
	rel := &recordingRecommendationReleaser{}
	h := httpmw.NewCandidateAuth(nil)(v1.MatchFeedbackHandler(v1.MatchFeedbackDeps{
		Store: &fakeFeedback{}, Recommendations: rel,
	}))
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/me/match-feedback/opp_3", bytes.NewBufferString(`{"vote":"not_for_me"}`))
	req.Header.Set("X-Candidate-ID", "cand_3")
	req.SetPathValue("opportunity_id", "opp_3")
	h.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Equal(t, []struct{ candidate, opportunity, status, reason string }{
		{"cand_3", "opp_3", matching.RecommendationReleased, "not_for_me"},
	}, rel.calls)

	// A positive vote is not a release.
	rel.calls = nil
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPut, "/me/match-feedback/opp_3", bytes.NewBufferString(`{"vote":"good"}`))
	req.Header.Set("X-Candidate-ID", "cand_3")
	req.SetPathValue("opportunity_id", "opp_3")
	h.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Empty(t, rel.calls)
}
