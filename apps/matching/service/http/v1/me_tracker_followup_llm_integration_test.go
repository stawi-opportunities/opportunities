//go:build integration

package v1_test

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/applications"
)

type fakeTrackerLLM struct {
	prompt string
	reply  string
	err    error
}

func (f *fakeTrackerLLM) Complete(_ context.Context, prompt string) (string, error) {
	f.prompt = prompt
	if f.err != nil {
		return "", f.err
	}
	return f.reply, nil
}

func (s *TrackerSuite) TestFollowupDraftUsesLLMEventsAndPersistsProvenance() {
	app := s.addExternal("cand_llm", map[string]any{
		"job_title": "Operations Supervisor", "employer": "Acme Logistics", "confirmed": true,
		"applied_at": "2026-12-20T09:00:00Z",
	})
	w := s.do("PATCH", "/me/applications/"+app.ApplicationID, "cand_llm", map[string]any{"stage": "interview"})
	s.Require().Equal(http.StatusOK, w.Code, w.Body.String())
	_, err := s.db.ExecContext(s.ctx, `
INSERT INTO email_application_signals
  (id, candidate_id, connection_id, mailbox_message_id, thread_id, application_id, opportunity_id,
   signal_kind, confidence, stage_suggestion, employer, role, excerpt, sender, sender_domain,
   sender_verified, data_json, status, confirmation_source, received_at, confirmed_at, created_at, updated_at)
VALUES ('sig_llm', 'cand_llm', 'conn_llm', 'msg_llm', 'thread_llm', $1, $2,
        'interview_invite', 0.95, 'interview', 'Acme Logistics', 'Operations Supervisor',
        'We would like to invite you to interview.', 'recruiter@acme.test', 'acme.test',
        true, '{}'::jsonb, 'confirmed', 'candidate', now(), now(), now(), now())`,
		app.ApplicationID, app.OpportunityID)
	s.Require().NoError(err)

	llm := &fakeTrackerLLM{reply: `{"subject":"Following up on Operations Supervisor at Acme Logistics","body":"Hello Acme Logistics hiring team,\n\nI am following up on my Operations Supervisor application submitted on 20 December 2026.\n\nKind regards,\n[Your name]","facts":["Role: Operations Supervisor","Employer: Acme Logistics","Application date: 20 December 2026"],"missing":[]}`}
	s.deps.FollowupLLM = llm
	s.deps.FollowupModel = "in-cluster-test-model"

	w = s.do("POST", "/me/applications/"+app.ApplicationID+"/follow-up-draft", "cand_llm", map[string]any{})
	s.Require().Equal(http.StatusCreated, w.Code, w.Body.String())
	var draft struct {
		DraftID    string   `json:"draft_id"`
		Subject    string   `json:"subject"`
		Body       string   `json:"body"`
		Facts      []string `json:"facts"`
		Provenance string   `json:"provenance"`
		Model      string   `json:"model"`
	}
	s.Require().NoError(json.Unmarshal(w.Body.Bytes(), &draft))
	s.Equal("llm", draft.Provenance)
	s.Equal("in-cluster-test-model", draft.Model)
	s.Contains(draft.Facts, "Role: Operations Supervisor")

	// The prompt is grounded in real timeline events, job/application data and
	// the confirmed derived email signal; email content is fenced as untrusted.
	s.Contains(llm.prompt, "UNTRUSTED_DATA_JSON")
	s.Contains(llm.prompt, "state_changed")
	s.Contains(llm.prompt, "interview_invite")
	s.Contains(llm.prompt, "We would like to invite you to interview.")
	s.Contains(llm.prompt, "Operations Supervisor")
	s.Contains(llm.prompt, "Acme Logistics")

	stored, err := applications.NewDraftStore(s.db).Get(s.ctx, draft.DraftID)
	require.NoError(s.T(), err)
	require.Equal(s.T(), "llm", stored.Provenance)
	require.Equal(s.T(), "in-cluster-test-model", stored.Model)

	// Invalid/fabricated model output falls back to the deterministic draft.
	llm.reply = `{"subject":"Following up","body":"Hello Globex hiring team, I applied at Globex.","facts":["Employer: Globex"],"missing":[]}`
	w = s.do("POST", "/me/applications/"+app.ApplicationID+"/follow-up-draft", "cand_llm", map[string]any{})
	s.Require().Equal(http.StatusCreated, w.Code, w.Body.String())
	var fallback struct {
		Body       string `json:"body"`
		Provenance string `json:"provenance"`
		Model      string `json:"model"`
	}
	s.Require().NoError(json.Unmarshal(w.Body.Bytes(), &fallback))
	s.Equal("deterministic", fallback.Provenance)
	s.Empty(fallback.Model)
	s.NotContains(fallback.Body, "Globex")
	s.Contains(fallback.Body, "Acme Logistics")
}
