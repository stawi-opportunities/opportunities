//go:build integration

package v1_test

import (
	"encoding/json"
	"net/http"
	"time"

	"github.com/stawi-opportunities/opportunities/apps/matching/service/business/account"
	"github.com/stawi-opportunities/opportunities/pkg/applications"
)

func (s *TrackerSuite) TestOutcomePipelineRecordsExternalAndStawiHireWithCorrections() {
	// External application: confirmed -> applied (candidate_reported).
	ext := s.addExternal("cand_o", map[string]any{
		"job_title": "Cook", "employer": "Kitchen", "confirmed": true,
		"applied_at": "2026-12-20T09:00:00Z", "channel": "online",
	})
	state, err := s.deps.Outcomes.GetState(s.ctx, ext.ApplicationID)
	s.Require().NoError(err)
	s.Equal(applications.OutcomeApplied, state.CurrentOutcome)
	s.Equal(applications.VerificationCandidateReported, state.Verification)
	s.Equal("external", state.Source)

	// Stage changes and correction update the projection without double counting.
	w := s.do("PATCH", "/me/applications/"+ext.ApplicationID, "cand_o", map[string]any{"stage": "interview"})
	s.Require().Equal(http.StatusOK, w.Code, w.Body.String())
	state, err = s.deps.Outcomes.GetState(s.ctx, ext.ApplicationID)
	s.Require().NoError(err)
	s.Equal(applications.OutcomeInterview, state.CurrentOutcome)
	s.NotNil(state.FirstInterviewAt)

	w = s.do("PATCH", "/me/applications/"+ext.ApplicationID, "cand_o", map[string]any{"stage": "hired"})
	s.Require().Equal(http.StatusOK, w.Code, w.Body.String())
	state, _ = s.deps.Outcomes.GetState(s.ctx, ext.ApplicationID)
	s.Equal(applications.OutcomeHired, state.CurrentOutcome)
	s.Equal(applications.OutcomeHired, state.TerminalOutcome)

	// Correction back to offer clears terminal but keeps the interview milestone.
	w = s.do("PATCH", "/me/applications/"+ext.ApplicationID, "cand_o", map[string]any{"stage": "offer"})
	s.Require().Equal(http.StatusOK, w.Code, w.Body.String())
	state, _ = s.deps.Outcomes.GetState(s.ctx, ext.ApplicationID)
	s.Equal(applications.OutcomeOffer, state.CurrentOutcome)
	s.Empty(state.TerminalOutcome)
	s.NotNil(state.FirstInterviewAt)
	n, _ := s.deps.Outcomes.CountEvents(s.ctx, ext.ApplicationID)
	s.Equal(4, n, "applied, interview, hired and correction/offer events only")

	// Stawi Hire platform milestone: sync records platform-confirmed outcome.
	applied := time.Date(2026, 12, 18, 8, 0, 0, 0, time.UTC)
	changed := applied.Add(48 * time.Hour)
	s.hire.byProfile["cand_hire_o"] = []account.OnSiteApplication{
		{ID: "hire_o", JobID: "job_o", JobTitle: "Nurse", Employer: "Afya", Stage: "interview", Status: "active", AppliedAt: &applied, LastChangeAt: &changed},
	}
	items := s.list("cand_hire_o")
	s.Require().Len(items, 1)
	state, err = s.deps.Outcomes.GetState(s.ctx, items[0].ApplicationID)
	s.Require().NoError(err)
	s.Equal(applications.OutcomeInterview, state.CurrentOutcome)
	s.Equal(applications.VerificationPlatformConfirmed, state.Verification)
	s.Equal("stawi_hire", state.Source)

	// Replaying the list sync must not duplicate outcome events.
	before, _ := s.deps.Outcomes.CountEvents(s.ctx, items[0].ApplicationID)
	_ = s.list("cand_hire_o")
	after, _ := s.deps.Outcomes.CountEvents(s.ctx, items[0].ApplicationID)
	s.Equal(before, after)

	// Candidate correction on a Stawi Hire application is candidate-reported.
	w = s.do("PATCH", "/me/applications/"+items[0].ApplicationID, "cand_hire_o", map[string]any{"stage": "offer"})
	s.Require().Equal(http.StatusOK, w.Code, w.Body.String())
	state, _ = s.deps.Outcomes.GetState(s.ctx, items[0].ApplicationID)
	s.Equal(applications.OutcomeOffer, state.CurrentOutcome)
	s.Equal(applications.VerificationCandidateReported, state.Verification)

	// Admin metrics aggregate both sources and both verification classes.
	m, err := s.deps.Outcomes.Metrics(s.ctx, time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), time.Date(2027, 1, 5, 0, 0, 0, 0, time.UTC))
	s.Require().NoError(err)
	s.Equal(int64(2), m.Funnel.Applications)
	s.Equal(int64(2), m.CurrentOutcomes["offer"])
	var payload []byte
	payload, err = json.Marshal(m)
	s.Require().NoError(err)
	s.NotContains(string(payload), "cand_")
	s.NotContains(string(payload), "hire_o")
}
