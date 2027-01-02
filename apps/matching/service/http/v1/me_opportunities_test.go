package v1_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	v1 "github.com/stawi-opportunities/opportunities/apps/matching/service/http/v1"
	"github.com/stawi-opportunities/opportunities/pkg/freetier"
	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
	"github.com/stawi-opportunities/opportunities/pkg/matching"
)

type fakeFeedStore struct {
	page     matching.ListOpportunitiesPage
	err      error
	lastArgs matching.ListOpportunitiesParams
}

func (f *fakeFeedStore) ListOpportunitiesForCandidate(_ context.Context, p matching.ListOpportunitiesParams) (matching.ListOpportunitiesPage, error) {
	f.lastArgs = p
	return f.page, f.err
}

func TestOpportunitiesHandler_DefaultFilter(t *testing.T) {
	t.Parallel()
	store := &fakeFeedStore{page: matching.ListOpportunitiesPage{
		Items: []matching.OpportunityFeedItem{
			{MatchID: "m_a", OpportunityID: "opp_a", ApplyURL: "https://example.test/apply/a", Score: 0.9, Starred: true, CreatedAt: time.Unix(1, 0)},
			{OpportunityID: "opp_b", ApplyURL: "https://example.test/apply/b", Score: 0.6, Application: &matching.ApplicationSummary{
				Status: "applied", AppliedAt: time.Unix(2, 0), Method: "manual",
			}, CreatedAt: time.Unix(2, 0)},
		},
		NextCursor: "next-cur",
	}}
	h := httpmw.NewCandidateAuth(nil)(v1.OpportunitiesHandler(v1.OpportunitiesDeps{Store: store, FreeTier: freetier.AllPaid()}))

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/me/opportunities", nil)
	req.Header.Set("X-Candidate-ID", "cand_y")
	h.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	var body struct {
		Items []struct {
			MatchID       string  `json:"match_id,omitempty"`
			OpportunityID string  `json:"opportunity_id"`
			ApplyURL      string  `json:"apply_url"`
			Score         float64 `json:"score,omitempty"`
			Starred       bool    `json:"starred"`
			Application   *struct {
				Status string `json:"status"`
			} `json:"application,omitempty"`
		} `json:"items"`
		NextCursor string `json:"next_cursor,omitempty"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	require.Len(t, body.Items, 2)
	require.Equal(t, "m_a", body.Items[0].MatchID)
	require.Equal(t, "opp_a", body.Items[0].OpportunityID)
	require.Equal(t, "https://example.test/apply/a", body.Items[0].ApplyURL)
	require.True(t, body.Items[0].Starred)
	require.Nil(t, body.Items[0].Application)
	require.Equal(t, "opp_b", body.Items[1].OpportunityID)
	require.Empty(t, body.Items[1].MatchID) // omitempty when no match
	require.NotNil(t, body.Items[1].Application)
	require.Equal(t, "applied", body.Items[1].Application.Status)
	require.Equal(t, "next-cur", body.NextCursor)
	require.Equal(t, matching.FilterAll, store.lastArgs.Filter)
}

func TestOpportunitiesHandler_ExposesStructuredFitExplanation(t *testing.T) {
	t.Parallel()
	store := &fakeFeedStore{page: matching.ListOpportunitiesPage{
		Items: []matching.OpportunityFeedItem{{
			MatchID: "m_1", OpportunityID: "opp_1", Score: 0.86,
			Reason: "Matches your 4 years as Backend Engineer",
			FitExplanation: &matching.FitExplanation{
				Summary: "1 requirement matched from your CV/profile; 1 soft gap to check.",
				RequirementsMet: []matching.FitRequirement{{
					Requirement: "go", Evidence: "Your skills list includes \"go\"", Source: "skills",
				}},
				Gaps: []matching.FitGap{{
					Requirement: "kubernetes", Kind: matching.FitGapSoft,
					Evidence: "\"kubernetes\" was not found in your CV or profile text.",
					Action:   "If you have real experience with \"kubernetes\", add it to your CV.",
				}},
				WhyNow: matching.FitWhyNow{
					Reason:      matching.WhyNowActiveRecommendation,
					Explanation: "This is your current job recommendation, chosen from your CV and job preferences.",
				},
			},
			CreatedAt: time.Unix(1, 0),
		}},
	}}
	h := httpmw.NewCandidateAuth(nil)(v1.OpportunitiesHandler(v1.OpportunitiesDeps{Store: store, FreeTier: freetier.AllPaid()}))
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/me/opportunities?filter=matches", nil)
	req.Header.Set("X-Candidate-ID", "cand_y")
	h.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	var body struct {
		Items []struct {
			Reason         string `json:"reason"`
			FitExplanation *struct {
				Summary         string `json:"summary"`
				RequirementsMet []struct {
					Requirement string `json:"requirement"`
					Evidence    string `json:"evidence"`
				} `json:"requirements_met"`
				Gaps []struct {
					Requirement string `json:"requirement"`
					Kind        string `json:"kind"`
					Action      string `json:"action"`
				} `json:"gaps"`
				WhyNow struct {
					Reason string `json:"reason"`
				} `json:"why_now"`
			} `json:"fit_explanation"`
		} `json:"items"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	require.Len(t, body.Items, 1)
	require.Equal(t, "Matches your 4 years as Backend Engineer", body.Items[0].Reason, "legacy reason kept")
	exp := body.Items[0].FitExplanation
	require.NotNil(t, exp)
	require.NotEmpty(t, exp.Summary)
	require.Len(t, exp.RequirementsMet, 1)
	require.Equal(t, "go", exp.RequirementsMet[0].Requirement)
	require.Contains(t, exp.RequirementsMet[0].Evidence, "skills")
	require.Len(t, exp.Gaps, 1)
	require.Equal(t, matching.FitGapSoft, exp.Gaps[0].Kind)
	require.Equal(t, matching.WhyNowActiveRecommendation, exp.WhyNow.Reason)
}

func TestOpportunitiesHandler_VisibleMatchesAlwaysHaveReason(t *testing.T) {
	t.Parallel()
	store := &fakeFeedStore{page: matching.ListOpportunitiesPage{
		Items: []matching.OpportunityFeedItem{
			{MatchID: "m_1", OpportunityID: "opp_1", Score: 0.86, CreatedAt: time.Unix(1, 0)},
			{OpportunityID: "saved_1", Title: "Saved only", CreatedAt: time.Unix(2, 0)},
		},
	}}
	h := httpmw.NewCandidateAuth(nil)(v1.OpportunitiesHandler(v1.OpportunitiesDeps{Store: store, FreeTier: freetier.AllPaid()}))
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/me/opportunities", nil)
	req.Header.Set("X-Candidate-ID", "cand_y")
	h.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	var body struct {
		Items []struct {
			OpportunityID string `json:"opportunity_id"`
			Reason        string `json:"reason"`
		} `json:"items"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	require.Len(t, body.Items, 2)
	require.Equal(t, matching.FallbackFitReason, body.Items[0].Reason,
		"a visible match without persisted fit metadata gets the explicit grounded fallback")
	require.Empty(t, body.Items[1].Reason, "a non-match saved row has no fit reason")
}

func TestOpportunitiesHandler_FilterPropagates(t *testing.T) {
	t.Parallel()
	store := &fakeFeedStore{}
	h := httpmw.NewCandidateAuth(nil)(v1.OpportunitiesHandler(v1.OpportunitiesDeps{Store: store, FreeTier: freetier.AllPaid()}))

	for raw, want := range map[string]matching.FeedFilter{
		"":        matching.FilterAll,
		"all":     matching.FilterAll,
		"matches": matching.FilterMatches,
		"starred": matching.FilterStarred,
		"applied": matching.FilterApplied,
		"bogus":   matching.FilterAll, // unknown filters fall back to all
	} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/me/opportunities?filter="+raw, nil)
		req.Header.Set("X-Candidate-ID", "cand_y")
		h.ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code, "filter=%q", raw)
		require.Equal(t, want, store.lastArgs.Filter, "filter=%q", raw)
	}
}

func TestOpportunitiesHandler_StoreErrorIs502(t *testing.T) {
	t.Parallel()
	store := &fakeFeedStore{err: errors.New("db wedged")}
	h := httpmw.NewCandidateAuth(nil)(v1.OpportunitiesHandler(v1.OpportunitiesDeps{Store: store, FreeTier: freetier.AllPaid()}))

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/me/opportunities", nil)
	req.Header.Set("X-Candidate-ID", "cand_y")
	h.ServeHTTP(rec, req)
	require.Equal(t, http.StatusBadGateway, rec.Code)
}

func TestOpportunitiesHandler_MinScoreQuery(t *testing.T) {
	t.Parallel()
	store := &fakeFeedStore{}
	h := httpmw.NewCandidateAuth(nil)(v1.OpportunitiesHandler(v1.OpportunitiesDeps{Store: store, FreeTier: freetier.AllPaid()}))

	cases := []struct {
		query string
		want  float64
	}{
		{"filter=matches", 0.70},
		{"filter=matches&min_score=0.85", 0.85},
		{"filter=matches&min_score=0.5", 0.70}, // floor
		{"filter=matches&min_score=1.5", 1.0},  // cap
		{"filter=matches&min_score=bogus", 0.70},
		{"filter=starred&min_score=0.9", 0}, // non-matches ignore
	}
	for _, tc := range cases {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/me/opportunities?"+tc.query, nil)
		req.Header.Set("X-Candidate-ID", "cand_y")
		h.ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code, "query=%q", tc.query)
		require.InDelta(t, tc.want, store.lastArgs.MinScore, 1e-9, "query=%q", tc.query)
	}
}
