//go:build integration

package v1_test

import (
	"encoding/json"
	"net/http"
	"time"

	"github.com/stawi-opportunities/opportunities/apps/matching/service/business/account"
	"github.com/stawi-opportunities/opportunities/pkg/applications"
)

type trackerEvidenceItem struct {
	EvidenceID        string   `json:"evidence_id"`
	EventType         string   `json:"event_type"`
	Outcome           string   `json:"outcome"`
	Verification      string   `json:"verification"`
	FusedVerification string   `json:"fused_verification"`
	Disputed          bool     `json:"disputed"`
	Source            string   `json:"source"`
	OccurredAt        string   `json:"occurred_at"`
	RecordedAt        string   `json:"recorded_at"`
	SignalID          string   `json:"signal_id"`
	SignalKind        string   `json:"signal_kind"`
	Confidence        *float64 `json:"confidence"`
}

type trackerMilestoneItem struct {
	Outcome           string `json:"outcome"`
	FusedVerification string `json:"fused_verification"`
	Status            string `json:"status"`
	Counted           bool   `json:"counted"`
	Disputed          bool   `json:"disputed"`
	DisputeReason     string `json:"dispute_reason"`
}

func (s *TrackerSuite) TestTrackerShowsEmailDetectedInterviewEvidenceSafely() {
	app := s.addExternal("cand_ev", map[string]any{
		"job_title": "Backend Engineer", "employer": "Acme Ltd", "confirmed": true,
		"applied_at": "2026-12-20T09:00:00Z",
	})
	occurred := time.Date(2026, 12, 21, 10, 30, 0, 0, time.UTC)
	_, err := s.deps.Outcomes.Record(s.ctx, applications.OutcomeEventInput{
		CandidateID:   "cand_ev",
		ApplicationID: app.ApplicationID,
		EventType:     applications.OutcomeEventInterview,
		Outcome:       applications.OutcomeInterview,
		Verification:  applications.VerificationEmailDetected,
		Source:        applications.SourceExternal,
		Channel:       string(applications.ChannelOnline),
		Actor:         applications.ActorSystem,
		OccurredAt:    occurred,
		DedupeKey:     "email_signal:conn-1:msg-1:detected",
		Data: map[string]any{
			"kind":           "interview_invite",
			"confidence":     0.72,
			"signal_id":      "sig_ev_1",
			"application_id": app.ApplicationID,
			// Even if a caller put extra fields in the ledger data, the
			// candidate tracker read must not echo them.
			"sender": "secret@acme.test",
			"body":   "SECRET_BODY_MARKER",
			"token":  "SECRET_TOKEN_MARKER",
		},
	})
	s.Require().NoError(err)

	items := s.list("cand_ev")
	s.Require().Len(items, 1)
	item := items[0]
	s.Equal("interview", item.Outcome)
	s.Equal(string(applications.VerificationEmailDetected), item.OutcomeVerification)
	s.Equal("external", item.OutcomeSource)
	s.Equal("applied", item.Stage, "the tracker read must not overwrite the stored stage")

	w := s.do("GET", "/me/applications/"+app.ApplicationID, "cand_ev", nil)
	s.Require().Equal(http.StatusOK, w.Code, w.Body.String())
	raw := w.Body.String()
	s.NotContains(raw, "secret@acme.test", "sender address must never reach the tracker")
	s.NotContains(raw, "SECRET_BODY_MARKER", "raw mailbox body must never reach the tracker")
	s.NotContains(raw, "SECRET_TOKEN_MARKER", "tokens must never reach the tracker")

	var detail struct {
		Application trackerItem           `json:"application"`
		Evidence    []trackerEvidenceItem `json:"evidence"`
	}
	s.Require().NoError(json.Unmarshal(w.Body.Bytes(), &detail))
	s.Equal(string(applications.VerificationEmailDetected), detail.Application.OutcomeVerification)
	s.Equal("interview", detail.Application.Outcome)
	s.Require().NotEmpty(detail.Evidence)

	var foundDetected, foundApplied bool
	for _, ev := range detail.Evidence {
		switch ev.Verification {
		case string(applications.VerificationEmailDetected):
			foundDetected = true
			s.Equal("interview_recorded", ev.EventType)
			s.Equal("interview", ev.Outcome)
			s.Equal("interview_invite", ev.SignalKind)
			s.Equal("sig_ev_1", ev.SignalID)
			s.Equal("external", ev.Source)
			s.Require().NotNil(ev.Confidence)
			s.InDelta(0.72, *ev.Confidence, 0.0001)
		case string(applications.VerificationCandidateReported):
			foundApplied = true
			s.Equal("applied", ev.Outcome)
		}
	}
	s.True(foundDetected, "expected the email_detected ledger row in detail")
	s.True(foundApplied, "expected the candidate_reported applied row in detail")

	// Ownership isolation: another candidate cannot read this application or
	// see its ledger rows.
	w = s.do("GET", "/me/applications/"+app.ApplicationID, "cand_other_ev", nil)
	s.Equal(http.StatusNotFound, w.Code)
	s.Empty(s.list("cand_other_ev"))
	otherEvents, err := s.deps.Outcomes.ListEventsByApplication(s.ctx, "cand_other_ev", app.ApplicationID, 20)
	s.Require().NoError(err)
	s.Empty(otherEvents)
}

func (s *TrackerSuite) TestTrackerShowsEmailCorrectionEvidenceWithoutLeakingMailboxData() {
	app := s.addExternal("cand_corr", map[string]any{
		"job_title": "Data Analyst", "employer": "Beta Corp", "confirmed": true,
		"applied_at": "2026-12-20T09:00:00Z",
	})
	occurred := time.Date(2026, 12, 21, 10, 30, 0, 0, time.UTC)
	_, err := s.deps.Outcomes.Record(s.ctx, applications.OutcomeEventInput{
		CandidateID:   "cand_corr",
		ApplicationID: app.ApplicationID,
		EventType:     applications.OutcomeEventOffer,
		Outcome:       applications.OutcomeOffer,
		Verification:  applications.VerificationEmailDetected,
		Source:        applications.SourceExternal,
		Actor:         applications.ActorSystem,
		OccurredAt:    occurred,
		DedupeKey:     "email_signal:conn-c:msg-c:detected",
		Data: map[string]any{
			"kind": "offer", "confidence": 0.72, "signal_id": "sig_corr",
			"application_id": app.ApplicationID,
		},
	})
	s.Require().NoError(err)
	_, err = s.deps.Outcomes.Record(s.ctx, applications.OutcomeEventInput{
		CandidateID:   "cand_corr",
		ApplicationID: app.ApplicationID,
		EventType:     applications.OutcomeEventCorrection,
		Outcome:       applications.OutcomeNotSelected,
		Verification:  applications.VerificationCandidateReported,
		Source:        applications.SourceExternal,
		Actor:         applications.ActorUser,
		OccurredAt:    occurred,
		DedupeKey:     "email_signal:conn-c:msg-c:corrected:not_selected",
		Data: map[string]any{
			"kind": "offer", "confidence": 0.72, "signal_id": "sig_corr",
			"application_id": app.ApplicationID, "corrected_stage": "not_selected",
			"sender": "secret@beta.test", "body": "SECRET_BODY_MARKER", "token": "SECRET_TOKEN_MARKER",
		},
	})
	s.Require().NoError(err)

	w := s.do("GET", "/me/applications/"+app.ApplicationID, "cand_corr", nil)
	s.Require().Equal(http.StatusOK, w.Code, w.Body.String())
	raw := w.Body.String()
	s.NotContains(raw, "secret@beta.test")
	s.NotContains(raw, "SECRET_BODY_MARKER")
	s.NotContains(raw, "SECRET_TOKEN_MARKER")
	var detail struct {
		Application trackerItem           `json:"application"`
		Evidence    []trackerEvidenceItem `json:"evidence"`
	}
	s.Require().NoError(json.Unmarshal(w.Body.Bytes(), &detail))
	s.Equal("not_selected", detail.Application.Outcome)
	s.Equal(string(applications.VerificationCandidateReported), detail.Application.OutcomeVerification)
	var sawCorrection bool
	for _, ev := range detail.Evidence {
		if ev.EventType == string(applications.OutcomeEventCorrection) {
			sawCorrection = true
			s.Equal("not_selected", ev.Outcome)
			s.Equal(string(applications.VerificationCandidateReported), ev.Verification)
			s.Equal("sig_corr", ev.SignalID)
			s.Equal("offer", ev.SignalKind)
			s.Require().NotNil(ev.Confidence)
			s.InDelta(0.72, *ev.Confidence, 0.0001)
		}
	}
	s.True(sawCorrection, "expected the correction row in tracker evidence")
}

func (s *TrackerSuite) TestTrackerPreservesATSReportedAndNormalizesLegacyVerification() {
	// External confirmed application: candidate_reported.
	s.addExternal("cand_ver", map[string]any{
		"job_title": "Cook", "employer": "Kitchen", "confirmed": true,
		"applied_at": "2026-12-20T09:00:00Z",
	})
	items := s.list("cand_ver")
	s.Require().Len(items, 1)
	s.Equal(string(applications.VerificationCandidateReported), items[0].OutcomeVerification)

	// Stawi Hire milestone: ats_reported, never email_detected.
	applied := time.Date(2026, 12, 18, 8, 0, 0, 0, time.UTC)
	changed := applied.Add(48 * time.Hour)
	s.hire.byProfile["cand_ver"] = []account.OnSiteApplication{
		{ID: "hire_ver", JobID: "job_ver", JobTitle: "Nurse", Employer: "Afya", Stage: "interview", Status: "active", AppliedAt: &applied, LastChangeAt: &changed},
	}
	items = s.list("cand_ver")
	s.Require().Len(items, 2)
	var hire trackerItem
	for _, item := range items {
		if item.Source == "stawi_hire" {
			hire = item
		}
	}
	s.Require().NotEmpty(hire.ApplicationID)
	s.Equal("interview", hire.Outcome)
	s.Equal(string(applications.VerificationATSReported), hire.OutcomeVerification)

	// A later email detection for the same interview milestone is independent
	// evidence and fuses the milestone to corroborated; it must not relabel
	// the application as email_detected.
	_, err := s.deps.Outcomes.Record(s.ctx, applications.OutcomeEventInput{
		CandidateID:   "cand_ver",
		ApplicationID: hire.ApplicationID,
		EventType:     applications.OutcomeEventInterview,
		Outcome:       applications.OutcomeInterview,
		Verification:  applications.VerificationEmailDetected,
		Source:        applications.SourceStawiHire,
		Actor:         applications.ActorSystem,
		OccurredAt:    changed.Add(time.Hour),
		DedupeKey:     "email_signal:conn-ver:msg-ver:detected",
		Data:          map[string]any{"kind": "interview_invite", "confidence": 0.7, "signal_id": "sig_ver"},
	})
	s.Require().NoError(err)

	items = s.list("cand_ver")
	for _, item := range items {
		if item.ApplicationID == hire.ApplicationID {
			s.Equal(string(applications.VerificationCorroborated), item.OutcomeVerification,
				"independent ATS and email evidence fuse to corroborated")
		}
	}

	w := s.do("GET", "/me/applications/"+hire.ApplicationID, "cand_ver", nil)
	s.Require().Equal(http.StatusOK, w.Code, w.Body.String())
	var detail struct {
		Application trackerItem           `json:"application"`
		Evidence    []trackerEvidenceItem `json:"evidence"`
	}
	s.Require().NoError(json.Unmarshal(w.Body.Bytes(), &detail))
	s.Equal(string(applications.VerificationCorroborated), detail.Application.OutcomeVerification)
	var sawEmailRow bool
	for _, ev := range detail.Evidence {
		if ev.Verification == string(applications.VerificationEmailDetected) {
			sawEmailRow = true
			s.Equal("interview_invite", ev.SignalKind)
			s.Equal(string(applications.VerificationCorroborated), ev.FusedVerification)
		}
	}
	s.True(sawEmailRow, "the email ledger row remains visible as history")

	// Legacy platform_confirmed rows normalize to ats_reported on read.
	_, err = s.db.ExecContext(s.ctx,
		`UPDATE application_outcome_states SET verification = 'platform_confirmed' WHERE application_id = $1`,
		hire.ApplicationID)
	s.Require().NoError(err)
	_, err = s.db.ExecContext(s.ctx,
		`UPDATE application_outcome_events SET verification = 'platform_confirmed' WHERE application_id = $1`,
		hire.ApplicationID)
	s.Require().NoError(err)
	items = s.list("cand_ver")
	for _, item := range items {
		if item.ApplicationID == hire.ApplicationID {
			s.Equal(string(applications.VerificationATSReported), item.OutcomeVerification)
		}
	}
	w = s.do("GET", "/me/applications/"+hire.ApplicationID, "cand_ver", nil)
	s.Require().Equal(http.StatusOK, w.Code, w.Body.String())
	s.Require().NoError(json.Unmarshal(w.Body.Bytes(), &detail))
	for _, ev := range detail.Evidence {
		s.NotEqual("platform_confirmed", ev.Verification)
	}
}

func (s *TrackerSuite) TestTrackerShowsFusedMilestonesAndConflictsSafely() {
	app := s.addExternal("cand_conflict_ui", map[string]any{
		"job_title": "Nurse", "employer": "Afya", "confirmed": true,
		"applied_at": "2026-12-20T09:00:00Z",
	})
	t0 := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	_, err := s.deps.Outcomes.Record(s.ctx, applications.OutcomeEventInput{
		CandidateID: "cand_conflict_ui", ApplicationID: app.ApplicationID,
		Source: applications.SourceStawiHire, EventType: applications.OutcomeEventEmployer,
		Outcome: applications.OutcomeInterview, Verification: applications.VerificationATSReported,
		OccurredAt: t0, DedupeKey: "ats_stage:evt-tracker-conflict:1",
		Provider: "stawi_hire", ConnectionID: "conn-tracker", ExternalEventID: "evt-tracker-conflict",
	})
	s.Require().NoError(err)
	_, err = s.deps.Outcomes.Record(s.ctx, applications.OutcomeEventInput{
		CandidateID: "cand_conflict_ui", ApplicationID: app.ApplicationID,
		Source: applications.SourceExternal, EventType: applications.OutcomeEventOutcome,
		Outcome: applications.OutcomeNotSelected, Verification: applications.VerificationEmailDetected,
		OccurredAt: t0, DedupeKey: "email_signal:conn-tracker:msg-tracker:detected",
		MailboxConnectionID: "conn-tracker", MailboxMessageID: "msg-tracker",
		Data: map[string]any{
			"kind": "rejection", "confidence": 0.7, "signal_id": "sig_tracker_conflict",
			"sender": "secret@afya.test", "body": "SECRET_BODY_MARKER",
		},
	})
	s.Require().NoError(err)

	w := s.do("GET", "/me/applications/"+app.ApplicationID, "cand_conflict_ui", nil)
	s.Require().Equal(http.StatusOK, w.Code, w.Body.String())
	raw := w.Body.String()
	s.NotContains(raw, "secret@afya.test")
	s.NotContains(raw, "SECRET_BODY_MARKER")
	var detail struct {
		Application trackerItem            `json:"application"`
		Evidence    []trackerEvidenceItem  `json:"evidence"`
		Milestones  []trackerMilestoneItem `json:"milestones"`
	}
	s.Require().NoError(json.Unmarshal(w.Body.Bytes(), &detail))
	s.Equal("interview", detail.Application.Outcome, "ATS provisional stage stays seeker-facing")
	s.Equal(string(applications.VerificationATSReported), detail.Application.OutcomeVerification)
	s.True(detail.Application.OutcomeDisputed)
	s.True(detail.Application.OutcomeProvisional)
	s.Equal(applications.ConflictReasonEmailATSDisagreement, detail.Application.OutcomeConflict)

	byOutcome := map[string]trackerMilestoneItem{}
	for _, m := range detail.Milestones {
		byOutcome[m.Outcome] = m
	}
	s.Require().Contains(byOutcome, "interview")
	s.Require().Contains(byOutcome, "not_selected")
	s.Equal(string(applications.VerificationATSReported), byOutcome["interview"].FusedVerification)
	s.Equal(string(applications.VerificationEmailDetected), byOutcome["not_selected"].FusedVerification)
	s.True(byOutcome["interview"].Disputed)
	s.True(byOutcome["not_selected"].Disputed)

	// Both source rows remain visible with the milestone's fused level and
	// disputed marker, without leaking extra ledger data.
	var sawEmail bool
	for _, ev := range detail.Evidence {
		if ev.Outcome == "interview" && ev.Verification == string(applications.VerificationATSReported) {
			s.Equal(string(applications.VerificationATSReported), ev.FusedVerification)
			s.True(ev.Disputed)
		}
		if ev.Outcome == "not_selected" && ev.Verification == string(applications.VerificationEmailDetected) {
			sawEmail = true
			s.Equal("sig_tracker_conflict", ev.SignalID)
			s.True(ev.Disputed)
		}
	}
	s.True(sawEmail)

	// Other candidates cannot read the conflict or its milestones.
	w = s.do("GET", "/me/applications/"+app.ApplicationID, "cand_other_conflict", nil)
	s.Equal(http.StatusNotFound, w.Code)
	otherMilestones, err := s.deps.Outcomes.ListMilestonesByApplication(s.ctx, "cand_other_conflict", app.ApplicationID)
	s.Require().NoError(err)
	s.Empty(otherMilestones)
}
