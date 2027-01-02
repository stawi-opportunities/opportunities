//go:build integration

package v1_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/suite"

	v1 "github.com/stawi-opportunities/opportunities/apps/matching/service/http/v1"
	"github.com/stawi-opportunities/opportunities/pkg/applications"
	"github.com/stawi-opportunities/opportunities/pkg/applyengine"
	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

type ExternalApplySuite struct {
	suite.Suite
	ctx     context.Context
	db      *sql.DB
	mux     *http.ServeMux
	store   *applications.Store
	service *applyengine.Service
	deps    *v1.TrackerDeps
	now     time.Time
}

func TestExternalApplySuite(t *testing.T) { suite.Run(t, new(ExternalApplySuite)) }

func (s *ExternalApplySuite) SetupTest() {
	s.ctx = context.Background()
	s.db = testhelpers.PostgresContainer(s.T(), s.ctx)
	s.now = time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	s.store = applications.NewStore(s.db)
	reg := applyengine.NewRegistry()
	s.Require().NoError(reg.Register(applyengine.ATSAdapter{Platform: "greenhouse"}))
	s.Require().NoError(reg.RegisterFallback(applyengine.ExternalAdapter{}))
	s.service = &applyengine.Service{
		Registry: reg, Store: applyengine.NewStore(s.db),
		Now: func() time.Time { return s.now },
	}
	idSeq := 0
	s.deps = &v1.TrackerDeps{
		Store:          s.store,
		EventLog:       applications.NewEventLog(s.db),
		RemindersStore: applications.NewRemindersStore(s.db),
		Outcomes:       applications.NewOutcomeStore(s.db),
		ApplyService:   s.service,
		Now:            func() time.Time { return s.now },
		NewID: func() string {
			idSeq++
			return "ext_id_" + string(rune('a'+idSeq))
		},
	}
	auth := httpmw.NewCandidateAuth(nil)
	s.mux = http.NewServeMux()
	s.mux.Handle("GET /me/applications/{id}", auth(v1.TrackerDetailHandler(s.deps)))
	s.mux.Handle("POST /me/applications/external", auth(v1.TrackerCreateExternalHandler(s.deps)))
	s.mux.Handle("PATCH /me/applications/{id}", auth(v1.TrackerPatchHandler(s.deps)))
	s.mux.Handle("POST /me/applications/{id}/apply-pack", auth(v1.ExternalApplyPackHandler(s.deps)))
	s.mux.Handle("GET /me/applications/reminder-settings", auth(v1.TrackerReminderSettingsHandler(s.deps)))
	s.mux.Handle("PATCH /me/applications/reminder-settings", auth(v1.TrackerReminderSettingsHandler(s.deps)))

	_, err := s.db.ExecContext(s.ctx, `
INSERT INTO opportunities (canonical_id, slug, kind, title, issuing_entity, apply_url, status, deadline)
VALUES ('opp_ext_1', 'operations-supervisor-ext', 'job', 'Operations Supervisor', 'Acme Logistics',
        'https://careers.acme.test/jobs/1', 'active', $1)`, s.now.Add(10*24*time.Hour))
	s.Require().NoError(err)
	_, err = s.db.ExecContext(s.ctx, `
INSERT INTO candidate_profiles
  (id, profile_id, name, current_title, target_job_title, skills, strong_skills, education,
   certifications, languages, bio, work_history)
VALUES ('cand_pack', 'cand_pack', 'Amina', 'Operations Lead', 'Operations Supervisor',
        ARRAY['Scheduling','Fleet']::text[], ARRAY['Scheduling']::text[], 'Diploma in Logistics',
        'Forklift licence', 'English, Swahili', 'Eight years in logistics', '[]'::jsonb)`)
	s.Require().NoError(err)
}

func (s *ExternalApplySuite) do(method, path, candidate string, body any) *httptest.ResponseRecorder {
	var rdr *bytes.Reader
	if body != nil {
		b, err := json.Marshal(body)
		s.Require().NoError(err)
		rdr = bytes.NewReader(b)
	} else {
		rdr = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, path, rdr)
	if candidate != "" {
		req.Header.Set("X-Candidate-ID", candidate)
	}
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	s.mux.ServeHTTP(w, req)
	return w
}

type extItem struct {
	ApplicationID       string     `json:"application_id"`
	Source              string     `json:"source"`
	JobTitle            string     `json:"job_title"`
	SubmissionConfirmed bool       `json:"submission_confirmed"`
	Deadline            *time.Time `json:"deadline"`
}

func (s *ExternalApplySuite) createExternal(candidate string, body map[string]any) extItem {
	w := s.do(http.MethodPost, "/me/applications/external", candidate, body)
	s.Require().Equal(http.StatusCreated, w.Code, w.Body.String())
	var out extItem
	s.Require().NoError(json.Unmarshal(w.Body.Bytes(), &out))
	return out
}

func (s *ExternalApplySuite) TestExternalApplyPackGroundedPersistedIdempotentNoAutoSubmit() {
	// Opt into deadline reminders first.
	w := s.do(http.MethodPatch, "/me/applications/reminder-settings", "cand_pack", map[string]any{
		"deadline_opt_in": true,
	})
	s.Require().Equal(http.StatusOK, w.Code, w.Body.String())

	app := s.createExternal("cand_pack", map[string]any{
		"opportunity_id": "opp_ext_1",
		"job_title":      "Operations Supervisor",
		"employer":       "Acme Logistics",
		"job_url":        "https://careers.acme.test/jobs/1",
		"job_source":     "Company site",
		"confirmed":      false,
	})
	s.False(app.SubmissionConfirmed, "preparing a pack must not mark the application submitted")
	s.Require().NotNil(app.Deadline, "real deadline from the linked opportunity")
	s.True(app.Deadline.Equal(s.now.Add(10 * 24 * time.Hour)))

	w = s.do(http.MethodPost, "/me/applications/"+app.ApplicationID+"/apply-pack", "cand_pack", map[string]any{})
	s.Require().Equal(http.StatusOK, w.Code, w.Body.String())
	var pack applyengine.PreparedPack
	s.Require().NoError(json.Unmarshal(w.Body.Bytes(), &pack))
	s.Equal("Operations Supervisor", pack.JobTitle)
	s.Equal("Acme Logistics", pack.Employer)
	s.True(pack.Eligible)
	s.Contains(pack.Notice, "has not submitted anything")
	s.NotEmpty(pack.Text)
	s.Contains(pack.Text, "Amina")
	s.Contains(pack.Text, "Operations Lead")
	s.Contains(pack.Text, "Diploma in Logistics")
	s.Contains(pack.Text, "Scheduling")
	s.Contains(pack.Text, "Fleet")
	s.Contains(pack.Text, "Forklift licence")
	s.Contains(pack.Text, "Acme Logistics")
	s.Contains(pack.Text, "Operations Supervisor")
	s.NotContains(pack.Text, "@", "no invented contact details")
	s.NotContains(pack.Text, "phone", "no invented contact details")

	var sawName, sawRole, sawEducation bool
	for _, fact := range pack.Facts {
		if fact.Label == "Name" && fact.Value == "Amina" && fact.Source == "profile" {
			sawName = true
		}
		if fact.Label == "Role" && fact.Value == "Operations Supervisor" && fact.Source == "job_listing" {
			sawRole = true
		}
		if fact.Label == "Education" && fact.Value == "Diploma in Logistics" && fact.Source == "profile" {
			sawEducation = true
		}
	}
	s.True(sawName, "profile name must be a grounded fact")
	s.True(sawRole, "job title must be a grounded fact")
	s.True(sawEducation, "stored education must be a grounded fact")
	s.NotContains(pack.Missing, "Your name")
	s.NotEmpty(pack.Checklist)

	// Safe pack metadata is persisted on the candidate's own application.
	var hasPack bool
	var deadlineRaw string
	s.Require().NoError(s.db.QueryRowContext(s.ctx,
		`SELECT metadata ? 'apply_pack', metadata->>'deadline' FROM applications WHERE application_id = $1`,
		app.ApplicationID).Scan(&hasPack, &deadlineRaw))
	s.True(hasPack)
	s.Equal(s.now.Add(10*24*time.Hour).Format(time.RFC3339), deadlineRaw)

	// Deadline reminder is scheduled once through the existing reminder/outbox
	// infrastructure, and re-preparing the pack is idempotent.
	reminders := applications.NewRemindersStore(s.db)
	before, err := reminders.ListActiveByApplication(s.ctx, app.ApplicationID)
	s.Require().NoError(err)
	s.Require().Len(before, 1)
	s.Equal(applications.ReminderKindDeadline, before[0].Kind)
	s.Equal(applications.ReminderPending, before[0].Status)
	var outboxCount int
	s.Require().NoError(s.db.QueryRowContext(s.ctx,
		`SELECT count(*) FROM application_notification_outbox WHERE application_id = $1 AND kind = $2`,
		app.ApplicationID, applications.OutboxKindDeadlineReminder).Scan(&outboxCount))
	s.Equal(1, outboxCount)

	w = s.do(http.MethodPost, "/me/applications/"+app.ApplicationID+"/apply-pack", "cand_pack", map[string]any{})
	s.Require().Equal(http.StatusOK, w.Code, w.Body.String())
	after, err := reminders.ListActiveByApplication(s.ctx, app.ApplicationID)
	s.Require().NoError(err)
	s.Len(after, 1, "preparing the pack again must not duplicate the deadline reminder")
	s.Require().NoError(s.db.QueryRowContext(s.ctx,
		`SELECT count(*) FROM application_notification_outbox WHERE application_id = $1 AND kind = $2`,
		app.ApplicationID, applications.OutboxKindDeadlineReminder).Scan(&outboxCount))
	s.Equal(1, outboxCount)

	// No background/explicit submission happened.
	var attempts, submittedEvents int
	s.Require().NoError(s.db.QueryRowContext(s.ctx,
		`SELECT count(*) FROM application_submission_attempts WHERE candidate_id = 'cand_pack'`).Scan(&attempts))
	s.Equal(0, attempts)
	s.Require().NoError(s.db.QueryRowContext(s.ctx,
		`SELECT count(*) FROM application_events WHERE application_id = $1 AND kind = $2`,
		app.ApplicationID, string(applications.EventKindSubmissionSucceeded)).Scan(&submittedEvents))
	s.Equal(0, submittedEvents)
	fresh, err := s.store.GetByID(s.ctx, app.ApplicationID)
	s.Require().NoError(err)
	s.Nil(fresh.SubmissionConfirmedAt)
	s.Nil(fresh.SubmittedAt)
	s.Equal(applications.StatusNew, fresh.Status)

	// Ownership: another candidate cannot prepare a pack for this application.
	w = s.do(http.MethodPost, "/me/applications/"+app.ApplicationID+"/apply-pack", "cand_other", map[string]any{})
	s.Equal(http.StatusNotFound, w.Code)
}

func (s *ExternalApplySuite) TestExternalApplyPackNoFactsDoesNotInvent() {
	app := s.createExternal("cand_empty", map[string]any{
		"job_title": "Clerk", "employer": "Beta Ltd", "job_url": "https://beta.test/jobs/9",
		"confirmed": false,
	})
	w := s.do(http.MethodPost, "/me/applications/"+app.ApplicationID+"/apply-pack", "cand_empty", map[string]any{})
	s.Require().Equal(http.StatusOK, w.Code, w.Body.String())
	var pack applyengine.PreparedPack
	s.Require().NoError(json.Unmarshal(w.Body.Bytes(), &pack))
	s.Nil(pack.Candidate)
	for _, fact := range pack.Facts {
		s.Equal("job_listing", fact.Source, "no candidate facts exist, so none may be invented")
	}
	s.Contains(pack.Missing, "Your name")
	s.Contains(pack.Text, "No profile or CV facts are stored yet")
	s.NotContains(pack.Text, "@")
	s.NotContains(pack.Text, "Amina")
}

func (s *ExternalApplySuite) TestDeadlineReminderOptInToggleSchedulesAndCancels() {
	app := s.createExternal("cand_toggle", map[string]any{
		"opportunity_id": "opp_ext_1",
		"job_title":      "Operations Supervisor",
		"employer":       "Acme Logistics",
		"job_url":        "https://careers.acme.test/jobs/1",
		"confirmed":      false,
	})
	reminders := applications.NewRemindersStore(s.db)
	list, err := reminders.ListActiveByApplication(s.ctx, app.ApplicationID)
	s.Require().NoError(err)
	s.Empty(list, "deadline reminders default off")

	w := s.do(http.MethodPatch, "/me/applications/reminder-settings", "cand_toggle", map[string]any{
		"deadline_opt_in": true,
	})
	s.Require().Equal(http.StatusOK, w.Code, w.Body.String())
	var resp struct {
		DeadlineOptIn  bool `json:"deadline_opt_in"`
		ScheduledCount int  `json:"scheduled_count"`
		CancelledCount int  `json:"cancelled_count"`
	}
	s.Require().NoError(json.Unmarshal(w.Body.Bytes(), &resp))
	s.True(resp.DeadlineOptIn)
	s.Equal(1, resp.ScheduledCount)
	list, err = reminders.ListActiveByApplication(s.ctx, app.ApplicationID)
	s.Require().NoError(err)
	s.Require().Len(list, 1)
	s.Equal(applications.ReminderKindDeadline, list[0].Kind)

	// Turning opt-in back on does not duplicate the reminder.
	w = s.do(http.MethodPatch, "/me/applications/reminder-settings", "cand_toggle", map[string]any{
		"deadline_opt_in": false,
	})
	s.Require().Equal(http.StatusOK, w.Code, w.Body.String())
	s.Require().NoError(json.Unmarshal(w.Body.Bytes(), &resp))
	s.False(resp.DeadlineOptIn)
	s.Equal(1, resp.CancelledCount)
	list, err = reminders.ListActiveByApplication(s.ctx, app.ApplicationID)
	s.Require().NoError(err)
	s.Require().Len(list, 1)
	s.Equal(applications.ReminderCancelled, list[0].Status)
	s.Equal("opted_out", list[0].StopReason)
}
