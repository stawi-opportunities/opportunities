//go:build integration

package v1_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/suite"

	"github.com/stawi-opportunities/opportunities/apps/matching/service/business/account"
	v1 "github.com/stawi-opportunities/opportunities/apps/matching/service/http/v1"
	"github.com/stawi-opportunities/opportunities/pkg/applications"
	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

type fakeHireApplications struct {
	byProfile map[string][]account.OnSiteApplication
	err       error
}

func (f *fakeHireApplications) List(_ context.Context, profileID string) ([]account.OnSiteApplication, bool, error) {
	if f.err != nil {
		return nil, false, f.err
	}
	return f.byProfile[profileID], false, nil
}

type TrackerSuite struct {
	suite.Suite
	ctx   context.Context
	db    *sql.DB
	mux   *http.ServeMux
	hire  *fakeHireApplications
	store *applications.Store
	deps  *v1.TrackerDeps
	now   time.Time
}

func TestTrackerSuite(t *testing.T) { suite.Run(t, new(TrackerSuite)) }

func (s *TrackerSuite) SetupTest() {
	s.ctx = context.Background()
	s.db = testhelpers.PostgresContainer(s.T(), s.ctx)
	s.store = applications.NewStore(s.db)
	s.now = time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	idSeq := 0
	s.hire = &fakeHireApplications{byProfile: map[string][]account.OnSiteApplication{}}
	deps := &v1.TrackerDeps{
		Store:            s.store,
		EventLog:         applications.NewEventLog(s.db),
		NotesStore:       applications.NewNotesStore(s.db),
		RemindersStore:   applications.NewRemindersStore(s.db),
		DraftsStore:      applications.NewDraftStore(s.db),
		InterviewsStore:  applications.NewInterviewStore(s.db),
		PrepsStore:       applications.NewPrepStore(s.db),
		OffersStore:      applications.NewOfferStore(s.db),
		Outcomes:         applications.NewOutcomeStore(s.db),
		HireApplications: s.hire,
		Now:              func() time.Time { return s.now },
		NewID: func() string {
			idSeq++
			return "id_" + string(rune('a'+idSeq))
		},
	}
	s.deps = deps
	auth := httpmw.NewCandidateAuth(nil)
	s.mux = http.NewServeMux()
	s.mux.Handle("GET /me/applications", auth(v1.TrackerListHandler(deps)))
	s.mux.Handle("POST /me/applications/external", auth(v1.TrackerCreateExternalHandler(deps)))
	s.mux.Handle("GET /me/applications/{id}", auth(v1.TrackerDetailHandler(deps)))
	s.mux.Handle("PATCH /me/applications/{id}", auth(v1.TrackerPatchHandler(deps)))
	s.mux.Handle("POST /me/applications/{id}/confirm", auth(v1.TrackerConfirmHandler(deps)))
	s.mux.Handle("POST /me/applications/{id}/notes", auth(v1.TrackerNoteHandler(deps)))
	s.mux.Handle("PATCH /me/applications/{id}/notes/{note_id}", auth(v1.TrackerNoteHandler(deps)))
	s.mux.Handle("DELETE /me/applications/{id}/notes/{note_id}", auth(v1.TrackerNoteHandler(deps)))
	s.mux.Handle("GET /me/applications/reminder-settings", auth(v1.TrackerReminderSettingsHandler(deps)))
	s.mux.Handle("PATCH /me/applications/reminder-settings", auth(v1.TrackerReminderSettingsHandler(deps)))
	s.mux.Handle("POST /me/applications/{id}/reminders", auth(v1.TrackerReminderHandler(deps)))
	s.mux.Handle("PATCH /me/applications/{id}/reminders/{rid}", auth(v1.TrackerReminderHandler(deps)))
	s.mux.Handle("DELETE /me/applications/{id}/reminders/{rid}", auth(v1.TrackerReminderHandler(deps)))
	s.mux.Handle("POST /me/applications/{id}/follow-up-draft", auth(v1.TrackerDraftHandler(deps)))
	s.mux.Handle("PATCH /me/applications/{id}/drafts/{draft_id}", auth(v1.TrackerDraftHandler(deps)))
	s.mux.Handle("GET /me/applications/{id}/interviews", auth(v1.TrackerInterviewHandler(deps)))
	s.mux.Handle("POST /me/applications/{id}/interviews", auth(v1.TrackerInterviewHandler(deps)))
	s.mux.Handle("GET /me/applications/{id}/interviews/{iid}", auth(v1.TrackerInterviewHandler(deps)))
	s.mux.Handle("PATCH /me/applications/{id}/interviews/{iid}", auth(v1.TrackerInterviewHandler(deps)))
	s.mux.Handle("POST /me/applications/{id}/interview-prep", auth(v1.TrackerInterviewPrepHandler(deps)))
	s.mux.Handle("PATCH /me/applications/{id}/interview-prep/{prep_id}", auth(v1.TrackerInterviewPrepHandler(deps)))
	s.mux.Handle("GET /me/applications/{id}/offer", auth(v1.TrackerOfferHandler(deps)))
	s.mux.Handle("PUT /me/applications/{id}/offer", auth(v1.TrackerOfferHandler(deps)))
	s.mux.Handle("POST /me/applications/{id}/offer-guidance", auth(v1.TrackerOfferGuidanceHandler(deps)))
	s.mux.Handle("POST /me/applications/{id}/offer-drafts", auth(v1.TrackerOfferDraftHandler(deps)))
}

func (s *TrackerSuite) do(method, path, candidate string, body any) *httptest.ResponseRecorder {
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

type trackerItem struct {
	ApplicationID       string     `json:"application_id"`
	OpportunityID       string     `json:"opportunity_id"`
	Source              string     `json:"source"`
	SourceLabel         string     `json:"source_label"`
	SourceRef           string     `json:"source_ref"`
	JobTitle            string     `json:"job_title"`
	Employer            string     `json:"employer"`
	JobURL              string     `json:"job_url"`
	JobSource           string     `json:"job_source"`
	Stage               string     `json:"stage"`
	SubmissionConfirmed bool       `json:"submission_confirmed"`
	SubmissionState     string     `json:"submission_state"`
	AppliedAt           *time.Time `json:"applied_at"`
	OpenedAt            time.Time  `json:"opened_at"`
	LastUpdateAt        time.Time  `json:"last_update_at"`
	LastEmployerEventAt *time.Time `json:"last_employer_event_at"`
	ConfirmedAt         *time.Time `json:"confirmed_at"`
	Provenance          string     `json:"provenance"`
	StageProvenance     string     `json:"stage_provenance"`
	Outcome             string     `json:"outcome"`
	OutcomeVerification string     `json:"outcome_verification"`
	OutcomeSource       string     `json:"outcome_source"`
	OutcomeDisputed     bool       `json:"outcome_disputed"`
	OutcomeConflict     string     `json:"outcome_conflict"`
	OutcomeProvisional  bool       `json:"outcome_provisional"`
}

func (s *TrackerSuite) list(candidate string) []trackerItem {
	w := s.do("GET", "/me/applications", candidate, nil)
	s.Require().Equal(http.StatusOK, w.Code, w.Body.String())
	var out struct {
		Items []trackerItem `json:"items"`
	}
	s.Require().NoError(json.Unmarshal(w.Body.Bytes(), &out))
	return out.Items
}

func (s *TrackerSuite) addExternal(candidate string, body map[string]any) trackerItem {
	w := s.do("POST", "/me/applications/external", candidate, body)
	s.Require().Equal(http.StatusCreated, w.Code, w.Body.String())
	var out trackerItem
	s.Require().NoError(json.Unmarshal(w.Body.Bytes(), &out))
	return out
}

func (s *TrackerSuite) TestUnifiedListShowsStawiHireAndExternalWithLabels() {
	applied := time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC)
	changed := applied.Add(48 * time.Hour)
	s.hire.byProfile["cand_a"] = []account.OnSiteApplication{
		{ID: "hire_1", JobID: "job_1", JobTitle: "Operations Supervisor", Employer: "Acme Logistics", Stage: "screen", Status: "active", AppliedAt: &applied, LastChangeAt: &changed},
		{ID: "hire_old", JobID: "job_1", JobTitle: "Operations Supervisor (old)", Employer: "Acme Logistics", Stage: "rejected", Status: "rejected", AppliedAt: &applied, LastChangeAt: &applied},
	}
	ext := s.addExternal("cand_a", map[string]any{
		"job_title":  "Logistics Clerk",
		"employer":   "Beta Ltd",
		"job_url":    "https://beta.example/jobs/7",
		"job_source": "LinkedIn",
		"confirmed":  true,
		"applied_at": "2026-12-21T08:00:00Z",
	})

	items := s.list("cand_a")
	s.Require().Len(items, 2, "one Stawi Hire record per candidate-job pair plus the external one")
	bySource := map[string]trackerItem{}
	for _, it := range items {
		bySource[it.Source] = it
	}
	s.Require().Contains(bySource, "stawi_hire")
	s.Require().Contains(bySource, "external")

	hire := bySource["stawi_hire"]
	s.Equal("Stawi Hire", hire.SourceLabel)
	s.Equal("hire_1", hire.SourceRef)
	s.Equal("Operations Supervisor", hire.JobTitle)
	s.Equal("Acme Logistics", hire.Employer)
	s.Equal("in_review", hire.Stage)
	s.True(hire.SubmissionConfirmed)
	s.Equal("confirmed", hire.SubmissionState)
	s.Equal("stawi_hire_platform", hire.Provenance)
	s.False(hire.LastEmployerEventAt.IsZero())

	s.Equal(ext.ApplicationID, bySource["external"].ApplicationID)
	s.Equal("External", bySource["external"].SourceLabel)
	s.Equal("applied", bySource["external"].Stage)
	s.Equal("Logistics Clerk", bySource["external"].JobTitle)
	s.Equal("Beta Ltd", bySource["external"].Employer)
	s.Equal("https://beta.example/jobs/7", bySource["external"].JobURL)
	s.Equal("LinkedIn", bySource["external"].JobSource)
	s.Equal("candidate", bySource["external"].Provenance)
	s.NotNil(bySource["external"].AppliedAt)
	s.True(bySource["external"].AppliedAt.Equal(time.Date(2026, 12, 21, 8, 0, 0, 0, time.UTC)))

	// Employer-private fields never enter the candidate tracker row.
	var metadata string
	s.Require().NoError(s.db.QueryRowContext(s.ctx,
		`SELECT metadata::text FROM applications WHERE source='stawi_hire' LIMIT 1`).Scan(&metadata))
	s.NotContains(metadata, "summary")
	s.NotContains(metadata, "score")
	s.NotContains(metadata, "panel")
}

func (s *TrackerSuite) TestExternalOpenIsNotClaimedSubmittedUntilConfirmed() {
	opened := s.addExternal("cand_b", map[string]any{
		"job_title":  "Data Clerk",
		"employer":   "Gamma Co",
		"job_url":    "https://gamma.example/1",
		"job_source": "Company site",
		"confirmed":  false,
	})
	s.Equal("external", opened.Source)
	s.Equal("opened", opened.SubmissionState)
	s.False(opened.SubmissionConfirmed)
	s.Empty(opened.Stage, "an opened external link must not claim applied")
	s.Nil(opened.AppliedAt)

	// Stage change and reminders are refused until confirmed.
	w := s.do("PATCH", "/me/applications/"+opened.ApplicationID, "cand_b", map[string]any{"stage": "interview"})
	s.Equal(http.StatusConflict, w.Code, w.Body.String())
	s.Contains(w.Body.String(), "submission_not_confirmed")

	w = s.do("POST", "/me/applications/"+opened.ApplicationID+"/reminders", "cand_b", map[string]any{
		"due_at": s.now.Add(72 * time.Hour).Format(time.RFC3339),
	})
	s.Equal(http.StatusConflict, w.Code, w.Body.String())

	// Confirmation moves it to applied with a confirmed applied timestamp.
	confirmAt := time.Date(2026, 12, 30, 15, 0, 0, 0, time.UTC)
	w = s.do("POST", "/me/applications/"+opened.ApplicationID+"/confirm", "cand_b", map[string]any{
		"applied_at": confirmAt.Format(time.RFC3339),
	})
	s.Require().Equal(http.StatusOK, w.Code, w.Body.String())
	var confirmed trackerItem
	s.Require().NoError(json.Unmarshal(w.Body.Bytes(), &confirmed))
	s.True(confirmed.SubmissionConfirmed)
	s.Equal("confirmed", confirmed.SubmissionState)
	s.Equal("applied", confirmed.Stage)
	s.Require().NotNil(confirmed.AppliedAt)
	s.True(confirmed.AppliedAt.Equal(confirmAt))

	// Repeat confirmation is idempotent.
	w = s.do("POST", "/me/applications/"+opened.ApplicationID+"/confirm", "cand_b", map[string]any{})
	s.Equal(http.StatusOK, w.Code, w.Body.String())

	// Stage correction works after confirmation and survives a re-list.
	for _, stage := range []string{"in_review", "interview", "offer", "hired", "not_selected", "withdrawn", "applied"} {
		w = s.do("PATCH", "/me/applications/"+opened.ApplicationID, "cand_b", map[string]any{"stage": stage})
		s.Require().Equal(http.StatusOK, w.Code, "stage %s: %s", stage, w.Body.String())
		var got trackerItem
		s.Require().NoError(json.Unmarshal(w.Body.Bytes(), &got))
		s.Equal(stage, got.Stage)
	}
	// Invalid stage is rejected.
	w = s.do("PATCH", "/me/applications/"+opened.ApplicationID, "cand_b", map[string]any{"stage": "promoted"})
	s.Equal(http.StatusBadRequest, w.Code)

	// An opened record can also be confirmed through PATCH.
	opened2 := s.addExternal("cand_b", map[string]any{"job_title": "Tailor", "confirmed": false})
	w = s.do("PATCH", "/me/applications/"+opened2.ApplicationID, "cand_b", map[string]any{"confirm_submitted": true})
	s.Require().Equal(http.StatusOK, w.Code, w.Body.String())
	var confirmed2 trackerItem
	s.Require().NoError(json.Unmarshal(w.Body.Bytes(), &confirmed2))
	s.Equal("applied", confirmed2.Stage)
}

func (s *TrackerSuite) TestOneRecordPerCandidateJobPairAndOwnershipIsolation() {
	first := s.addExternal("cand_c", map[string]any{
		"opportunity_id": "opp_shared",
		"job_title":      "Cook",
		"confirmed":      true,
	})
	w := s.do("POST", "/me/applications/external", "cand_c", map[string]any{
		"opportunity_id": "opp_shared",
		"job_title":      "Cook",
		"confirmed":      true,
	})
	s.Require().Equal(http.StatusOK, w.Code, w.Body.String())
	var again trackerItem
	s.Require().NoError(json.Unmarshal(w.Body.Bytes(), &again))
	s.Equal(first.ApplicationID, again.ApplicationID)
	var n int
	s.Require().NoError(s.db.QueryRowContext(s.ctx,
		`SELECT count(*) FROM applications WHERE candidate_id='cand_c' AND opportunity_id='opp_shared'`).Scan(&n))
	s.Equal(1, n)

	// Another candidate cannot read, change, confirm, or add notes/reminders.
	for _, tc := range []struct {
		method, path string
		body         any
	}{
		{"GET", "/me/applications/" + first.ApplicationID, nil},
		{"PATCH", "/me/applications/" + first.ApplicationID, map[string]any{"stage": "hired"}},
		{"POST", "/me/applications/" + first.ApplicationID + "/confirm", map[string]any{}},
		{"POST", "/me/applications/" + first.ApplicationID + "/notes", map[string]any{"body": "sneaky"}},
		{"POST", "/me/applications/" + first.ApplicationID + "/reminders", map[string]any{"due_at": s.now.Add(time.Hour).Format(time.RFC3339)}},
	} {
		w := s.do(tc.method, tc.path, "cand_other", tc.body)
		s.Equal(http.StatusNotFound, w.Code, "%s %s: %s", tc.method, tc.path, w.Body.String())
	}
	// Candidate's own record is untouched.
	items := s.list("cand_c")
	s.Require().Len(items, 1)
	s.Equal("applied", items[0].Stage)
	s.Empty(s.list("cand_other"))
}

func (s *TrackerSuite) TestStawiHireCandidateCorrectionAndDetailEvents() {
	applied := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	s.hire.byProfile["cand_d"] = []account.OnSiteApplication{
		{ID: "hire_d", JobID: "job_d", JobTitle: "Nurse", Employer: "Afya", Stage: "interview", Status: "active", AppliedAt: &applied, LastChangeAt: &applied},
	}
	items := s.list("cand_d")
	s.Require().Len(items, 1)
	id := items[0].ApplicationID
	s.Equal("interview", items[0].Stage)

	w := s.do("PATCH", "/me/applications/"+id, "cand_d", map[string]any{"stage": "offer", "channel": "phone"})
	s.Require().Equal(http.StatusOK, w.Code, w.Body.String())
	var corrected trackerItem
	s.Require().NoError(json.Unmarshal(w.Body.Bytes(), &corrected))
	s.Equal("offer", corrected.Stage)
	s.Equal("candidate_update", corrected.Provenance)

	// Sync on the next list keeps the candidate correction and Stawi Hire link.
	items = s.list("cand_d")
	s.Require().Len(items, 1)
	s.Equal(id, items[0].ApplicationID)
	s.Equal("offer", items[0].Stage)
	s.Equal("hire_d", items[0].SourceRef)

	// Detail includes timeline events.
	w = s.do("GET", "/me/applications/"+id, "cand_d", nil)
	s.Require().Equal(http.StatusOK, w.Code, w.Body.String())
	var detail struct {
		Application trackerItem `json:"application"`
		Events      []struct {
			Kind string `json:"kind"`
		} `json:"events"`
	}
	s.Require().NoError(json.Unmarshal(w.Body.Bytes(), &detail))
	s.Equal(id, detail.Application.ApplicationID)
	s.NotEmpty(detail.Events)
}

func (s *TrackerSuite) TestNotesAndRemindersAfterConfirmation() {
	app := s.addExternal("cand_e", map[string]any{"job_title": "Driver", "confirmed": true})
	w := s.do("POST", "/me/applications/"+app.ApplicationID+"/notes", "cand_e", map[string]any{"body": "Follow up with HR"})
	s.Require().Equal(http.StatusCreated, w.Code, w.Body.String())
	var note struct {
		NoteID string `json:"note_id"`
	}
	s.Require().NoError(json.Unmarshal(w.Body.Bytes(), &note))

	w = s.do("POST", "/me/applications/"+app.ApplicationID+"/reminders", "cand_e", map[string]any{
		"due_at": s.now.Add(48 * time.Hour).Format(time.RFC3339),
		"note":   "Call recruiter",
	})
	s.Require().Equal(http.StatusCreated, w.Code, w.Body.String())
	var rem struct {
		ReminderID string `json:"reminder_id"`
	}
	s.Require().NoError(json.Unmarshal(w.Body.Bytes(), &rem))

	w = s.do("GET", "/me/applications/"+app.ApplicationID, "cand_e", nil)
	s.Require().Equal(http.StatusOK, w.Code, w.Body.String())
	var detail struct {
		Notes []struct {
			NoteID string `json:"note_id"`
			Body   string `json:"body"`
		} `json:"notes"`
		Reminders []struct {
			ReminderID string `json:"reminder_id"`
			Status     string `json:"status"`
		} `json:"reminders"`
	}
	s.Require().NoError(json.Unmarshal(w.Body.Bytes(), &detail))
	s.Require().Len(detail.Notes, 1)
	s.Equal("Follow up with HR", detail.Notes[0].Body)
	s.Require().Len(detail.Reminders, 1)
	s.Equal("pending", detail.Reminders[0].Status)

	w = s.do("PATCH", "/me/applications/"+app.ApplicationID+"/reminders/"+rem.ReminderID, "cand_e", map[string]any{"status": "done"})
	s.Require().Equal(http.StatusOK, w.Code, w.Body.String())
	w = s.do("DELETE", "/me/applications/"+app.ApplicationID+"/notes/"+note.NoteID, "cand_e", nil)
	s.Require().Equal(http.StatusNoContent, w.Code)
}

func (s *TrackerSuite) eventKinds(appID string) map[string]int {
	rows, err := s.db.QueryContext(s.ctx, `SELECT kind FROM application_events WHERE application_id = $1`, appID)
	s.Require().NoError(err)
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var k string
		s.Require().NoError(rows.Scan(&k))
		out[k]++
	}
	s.Require().NoError(rows.Err())
	return out
}

func (s *TrackerSuite) TestReminderSettingsOptInSchedulingSnoozeDoneDismiss() {
	app := s.addExternal("cand_f", map[string]any{
		"job_title": "Driver", "employer": "Fleet Co", "confirmed": true,
		"applied_at": "2026-12-20T09:00:00Z",
	})
	// Defaults are off.
	w := s.do("GET", "/me/applications/reminder-settings", "cand_f", nil)
	s.Require().Equal(http.StatusOK, w.Code, w.Body.String())
	var settings struct {
		FollowupOptIn     bool `json:"followup_opt_in"`
		InterviewOptIn    bool `json:"interview_opt_in"`
		FollowupDelayDays int  `json:"followup_delay_days"`
	}
	s.Require().NoError(json.Unmarshal(w.Body.Bytes(), &settings))
	s.False(settings.FollowupOptIn)
	s.False(settings.InterviewOptIn)
	s.Equal(7, settings.FollowupDelayDays)

	// Opting in suggests one follow-up reminder for the confirmed active application.
	w = s.do("PATCH", "/me/applications/reminder-settings", "cand_f", map[string]any{"followup_opt_in": true})
	s.Require().Equal(http.StatusOK, w.Code, w.Body.String())
	var patched struct {
		FollowupOptIn  bool `json:"followup_opt_in"`
		ScheduledCount int  `json:"scheduled_count"`
		CancelledCount int  `json:"cancelled_count"`
	}
	s.Require().NoError(json.Unmarshal(w.Body.Bytes(), &patched))
	s.True(patched.FollowupOptIn)
	s.Equal(1, patched.ScheduledCount)

	// Another candidate keeps the defaults and cannot read this application.
	w = s.do("GET", "/me/applications/reminder-settings", "cand_other_f", nil)
	s.Require().Equal(http.StatusOK, w.Code)
	s.Require().NoError(json.Unmarshal(w.Body.Bytes(), &settings))
	s.False(settings.FollowupOptIn)

	w = s.do("GET", "/me/applications/"+app.ApplicationID, "cand_f", nil)
	s.Require().Equal(http.StatusOK, w.Code)
	var detail struct {
		Reminders []struct {
			ReminderID   string     `json:"reminder_id"`
			Status       string     `json:"status"`
			Kind         string     `json:"kind"`
			DueAt        time.Time  `json:"due_at"`
			SnoozedUntil *time.Time `json:"snoozed_until"`
			StopReason   string     `json:"stop_reason"`
			CompletedAt  *time.Time `json:"completed_at"`
		} `json:"reminders"`
	}
	s.Require().NoError(json.Unmarshal(w.Body.Bytes(), &detail))
	s.Require().Len(detail.Reminders, 1)
	rem := detail.Reminders[0]
	s.Equal("pending", rem.Status)
	s.Equal("followup", rem.Kind)
	s.True(rem.DueAt.After(s.now))

	// Ownership: another candidate cannot snooze/update this reminder.
	w = s.do("PATCH", "/me/applications/"+app.ApplicationID+"/reminders/"+rem.ReminderID, "cand_other_f", map[string]any{"action": "snooze"})
	s.Equal(http.StatusNotFound, w.Code, w.Body.String())

	// Snooze with explicit due date.
	snoozeDue := s.now.Add(96 * time.Hour)
	w = s.do("PATCH", "/me/applications/"+app.ApplicationID+"/reminders/"+rem.ReminderID, "cand_f", map[string]any{
		"action": "snooze", "due_at": snoozeDue.Format(time.RFC3339),
	})
	s.Require().Equal(http.StatusOK, w.Code, w.Body.String())
	var updated struct {
		Status       string     `json:"status"`
		DueAt        time.Time  `json:"due_at"`
		SnoozedUntil *time.Time `json:"snoozed_until"`
		StopReason   string     `json:"stop_reason"`
	}
	s.Require().NoError(json.Unmarshal(w.Body.Bytes(), &updated))
	s.Equal("pending", updated.Status)
	s.True(updated.DueAt.Equal(snoozeDue))
	s.Require().NotNil(updated.SnoozedUntil)
	s.True(updated.SnoozedUntil.Equal(snoozeDue))
	s.Empty(updated.StopReason)

	// Snoozing into the past is refused.
	w = s.do("PATCH", "/me/applications/"+app.ApplicationID+"/reminders/"+rem.ReminderID, "cand_f", map[string]any{
		"action": "snooze", "due_at": s.now.Add(-time.Hour).Format(time.RFC3339),
	})
	s.Equal(http.StatusBadRequest, w.Code)

	// "I already followed up" marks it done.
	w = s.do("PATCH", "/me/applications/"+app.ApplicationID+"/reminders/"+rem.ReminderID, "cand_f", map[string]any{
		"action": "already_followed_up",
	})
	s.Require().Equal(http.StatusOK, w.Code, w.Body.String())
	s.Require().NoError(json.Unmarshal(w.Body.Bytes(), &updated))
	s.Equal("done", updated.Status)
	s.Equal("already_followed_up", updated.StopReason)
	w = s.do("GET", "/me/applications/"+app.ApplicationID, "cand_f", nil)
	s.Require().Equal(http.StatusOK, w.Code)
	s.Require().NoError(json.Unmarshal(w.Body.Bytes(), &detail))
	s.Require().Len(detail.Reminders, 1)
	s.NotNil(detail.Reminders[0].CompletedAt)

	// Mark response completes one reminder and stops other pending follow-ups.
	due2 := s.now.Add(24 * time.Hour).Format(time.RFC3339)
	w = s.do("POST", "/me/applications/"+app.ApplicationID+"/reminders", "cand_f", map[string]any{"due_at": due2, "note": "first"})
	s.Require().Equal(http.StatusCreated, w.Code, w.Body.String())
	var remA struct {
		ReminderID string `json:"reminder_id"`
	}
	s.Require().NoError(json.Unmarshal(w.Body.Bytes(), &remA))
	w = s.do("POST", "/me/applications/"+app.ApplicationID+"/reminders", "cand_f", map[string]any{"due_at": due2, "note": "second"})
	s.Require().Equal(http.StatusCreated, w.Code, w.Body.String())
	var remB struct {
		ReminderID string `json:"reminder_id"`
	}
	s.Require().NoError(json.Unmarshal(w.Body.Bytes(), &remB))
	w = s.do("PATCH", "/me/applications/"+app.ApplicationID+"/reminders/"+remA.ReminderID, "cand_f", map[string]any{"action": "mark_response"})
	s.Require().Equal(http.StatusOK, w.Code, w.Body.String())
	var rb struct {
		StopReason string `json:"stop_reason"`
		Status     string `json:"status"`
	}
	w = s.do("PATCH", "/me/applications/"+app.ApplicationID+"/reminders/"+remB.ReminderID, "cand_f", map[string]any{"action": "dismiss"})
	s.Require().Equal(http.StatusOK, w.Code, w.Body.String())
	s.Require().NoError(json.Unmarshal(w.Body.Bytes(), &rb))
	s.Equal("dismissed", rb.Status)
	s.Equal("dismissed", rb.StopReason)
	// remB was already cancelled by mark_response, so dismissing changes its status.
	w = s.do("GET", "/me/applications/"+app.ApplicationID, "cand_f", nil)
	s.Require().Equal(http.StatusOK, w.Code)
	s.Require().NoError(json.Unmarshal(w.Body.Bytes(), &detail))
	for _, r := range detail.Reminders {
		if r.ReminderID == remA.ReminderID {
			s.Equal("done", r.Status)
			s.Equal("response_received", r.StopReason)
		}
		if r.ReminderID == remB.ReminderID {
			s.Equal("dismissed", r.Status)
		}
	}
	kinds := s.eventKinds(app.ApplicationID)
	s.Positive(kinds["reminder_snoozed"])
	s.Positive(kinds["reminder_actioned"])
	s.Positive(kinds["reminder_dismissed"])
	s.Positive(kinds["reminder_cancelled"])

	// Opting out cancels pending follow-ups.
	w = s.do("POST", "/me/applications/"+app.ApplicationID+"/reminders", "cand_f", map[string]any{"due_at": due2})
	s.Require().Equal(http.StatusCreated, w.Code)
	w = s.do("PATCH", "/me/applications/reminder-settings", "cand_f", map[string]any{"followup_opt_in": false})
	s.Require().Equal(http.StatusOK, w.Code, w.Body.String())
	s.Require().NoError(json.Unmarshal(w.Body.Bytes(), &patched))
	s.False(patched.FollowupOptIn)
	s.Equal(1, patched.CancelledCount)
}

func (s *TrackerSuite) TestStageAdvanceStopsPendingFollowups() {
	app := s.addExternal("cand_g", map[string]any{
		"job_title": "Driver", "employer": "Fleet Co", "confirmed": true, "applied_at": "2026-12-20T09:00:00Z",
	})
	w := s.do("PATCH", "/me/applications/reminder-settings", "cand_g", map[string]any{"followup_opt_in": true})
	s.Require().Equal(http.StatusOK, w.Code, w.Body.String())

	w = s.do("PATCH", "/me/applications/"+app.ApplicationID, "cand_g", map[string]any{"stage": "interview"})
	s.Require().Equal(http.StatusOK, w.Code, w.Body.String())

	w = s.do("GET", "/me/applications/"+app.ApplicationID, "cand_g", nil)
	s.Require().Equal(http.StatusOK, w.Code)
	var detail struct {
		Reminders []struct {
			Status     string `json:"status"`
			StopReason string `json:"stop_reason"`
		} `json:"reminders"`
	}
	s.Require().NoError(json.Unmarshal(w.Body.Bytes(), &detail))
	s.Require().Len(detail.Reminders, 1)
	s.Equal("cancelled", detail.Reminders[0].Status)
	s.Contains(detail.Reminders[0].StopReason, "stage_changed:interview")
	s.Positive(s.eventKinds(app.ApplicationID)["reminder_cancelled"])
}

func (s *TrackerSuite) TestFollowupDraftGroundedAndEditable() {
	app := s.addExternal("cand_h", map[string]any{
		"job_title": "Operations Supervisor", "employer": "Acme Logistics", "confirmed": true,
		"applied_at": "2026-12-20T09:00:00Z",
	})
	w := s.do("POST", "/me/applications/"+app.ApplicationID+"/follow-up-draft", "cand_h", map[string]any{})
	s.Require().Equal(http.StatusCreated, w.Code, w.Body.String())
	var draft struct {
		DraftID string   `json:"draft_id"`
		Kind    string   `json:"kind"`
		Subject string   `json:"subject"`
		Body    string   `json:"body"`
		Facts   []string `json:"facts"`
		Missing []string `json:"missing"`
	}
	s.Require().NoError(json.Unmarshal(w.Body.Bytes(), &draft))
	s.Equal("followup", draft.Kind)
	s.Contains(draft.Subject, "Operations Supervisor")
	s.Contains(draft.Subject, "Acme Logistics")
	s.Contains(draft.Body, "20 December 2026")
	s.Contains(draft.Body, "Operations Supervisor")
	s.Contains(draft.Body, "Acme Logistics")
	s.NotEmpty(draft.Facts)
	s.NotEmpty(draft.Missing)
	// Never auto-sent: only a generated draft exists.
	s.Positive(s.eventKinds(app.ApplicationID)["draft_generated"])

	// Candidate edits are persisted.
	w = s.do("PATCH", "/me/applications/"+app.ApplicationID+"/drafts/"+draft.DraftID, "cand_h", map[string]any{
		"subject": "Checking in", "body": "Edited by me",
	})
	s.Require().Equal(http.StatusOK, w.Code, w.Body.String())
	var edited struct {
		Subject string `json:"subject"`
		Body    string `json:"body"`
	}
	s.Require().NoError(json.Unmarshal(w.Body.Bytes(), &edited))
	s.Equal("Checking in", edited.Subject)
	s.Equal("Edited by me", edited.Body)

	// Context supplied by the candidate appears verbatim.
	w = s.do("POST", "/me/applications/"+app.ApplicationID+"/follow-up-draft", "cand_h", map[string]any{
		"context": "I spoke with the hiring manager on Monday.",
	})
	s.Require().Equal(http.StatusCreated, w.Code, w.Body.String())
	s.Contains(w.Body.String(), "I spoke with the hiring manager on Monday.")

	// Ownership isolation.
	w = s.do("POST", "/me/applications/"+app.ApplicationID+"/follow-up-draft", "cand_other_h", map[string]any{})
	s.Equal(http.StatusNotFound, w.Code)
	w = s.do("PATCH", "/me/applications/"+app.ApplicationID+"/drafts/"+draft.DraftID, "cand_other_h", map[string]any{"body": "sneaky"})
	s.Equal(http.StatusNotFound, w.Code)

	// Unconfirmed external application cannot draft yet.
	opened := s.addExternal("cand_h", map[string]any{"job_title": "Cleaner", "confirmed": false})
	w = s.do("POST", "/me/applications/"+opened.ApplicationID+"/follow-up-draft", "cand_h", map[string]any{})
	s.Equal(http.StatusConflict, w.Code)

	// Missing employer stays honest.
	noEmployer := s.addExternal("cand_h", map[string]any{"job_title": "Cleaner", "confirmed": true})
	w = s.do("POST", "/me/applications/"+noEmployer.ApplicationID+"/follow-up-draft", "cand_h", map[string]any{})
	s.Require().Equal(http.StatusCreated, w.Code, w.Body.String())
	var noEmp struct {
		Subject string   `json:"subject"`
		Body    string   `json:"body"`
		Missing []string `json:"missing"`
	}
	s.Require().NoError(json.Unmarshal(w.Body.Bytes(), &noEmp))
	s.NotContains(noEmp.Subject, " at ")
	s.NotContains(noEmp.Body, " at ")
	s.Contains(joinStrings(noEmp.Missing), "Employer name is not recorded")
}

func joinStrings(xs []string) string {
	out := ""
	for _, x := range xs {
		out += x + "\n"
	}
	return out
}

func (s *TrackerSuite) TestInterviewCaptureReminderLimitAndReschedule() {
	app := s.addExternal("cand_i", map[string]any{
		"job_title": "Data Analyst", "employer": "Acme Ltd", "confirmed": true, "applied_at": "2026-12-20T09:00:00Z",
	})
	w := s.do("PATCH", "/me/applications/"+app.ApplicationID, "cand_i", map[string]any{"stage": "interview"})
	s.Require().Equal(http.StatusOK, w.Code, w.Body.String())
	scheduled := s.now.Add(48 * time.Hour)

	// Invalid timezone/link are refused.
	w = s.do("POST", "/me/applications/"+app.ApplicationID+"/interviews", "cand_i", map[string]any{
		"scheduled_at": scheduled.Format(time.RFC3339), "timezone": "Not/AZone",
	})
	s.Equal(http.StatusBadRequest, w.Code)
	w = s.do("POST", "/me/applications/"+app.ApplicationID+"/interviews", "cand_i", map[string]any{
		"scheduled_at": scheduled.Format(time.RFC3339), "meeting_link": "javascript:alert(1)",
	})
	s.Equal(http.StatusBadRequest, w.Code)

	// Opt-in is off, so reminders are skipped with a clear reason.
	w = s.do("POST", "/me/applications/"+app.ApplicationID+"/interviews", "cand_i", map[string]any{
		"scheduled_at": scheduled.Format(time.RFC3339), "timezone": "Africa/Nairobi",
		"location": "Nairobi office", "meeting_link": "https://meet.example/abc",
		"stage_type": "technical", "reminder_offsets_hours": []int{24, 1},
	})
	s.Require().Equal(http.StatusCreated, w.Code, w.Body.String())
	var ivResp struct {
		Interview struct {
			InterviewID string     `json:"interview_id"`
			ScheduledAt *time.Time `json:"scheduled_at"`
			Timezone    string     `json:"timezone"`
			Location    string     `json:"location"`
			MeetingLink string     `json:"meeting_link"`
			StageType   string     `json:"stage_type"`
			Status      string     `json:"status"`
		} `json:"interview"`
		Reminders          []map[string]any `json:"reminders"`
		RemindersScheduled int              `json:"reminders_scheduled"`
		RemindersSkipped   string           `json:"reminders_skipped"`
	}
	s.Require().NoError(json.Unmarshal(w.Body.Bytes(), &ivResp))
	s.NotEmpty(ivResp.Interview.InterviewID)
	s.Equal("technical", ivResp.Interview.StageType)
	s.Equal("Africa/Nairobi", ivResp.Interview.Timezone)
	s.Equal("https://meet.example/abc", ivResp.Interview.MeetingLink)
	s.Equal(0, ivResp.RemindersScheduled)
	s.Equal("interview_reminders_opted_out", ivResp.RemindersSkipped)
	iid := ivResp.Interview.InterviewID

	// Opt into interview reminders and reschedule with up to 2 offsets.
	w = s.do("PATCH", "/me/applications/reminder-settings", "cand_i", map[string]any{"interview_opt_in": true})
	s.Require().Equal(http.StatusOK, w.Code, w.Body.String())
	w = s.do("PATCH", "/me/applications/"+app.ApplicationID+"/interviews/"+iid, "cand_i", map[string]any{
		"reminder_offsets_hours": []int{24, 1},
	})
	s.Require().Equal(http.StatusOK, w.Code, w.Body.String())
	var ivResp2 struct {
		Reminders []struct {
			ReminderID string    `json:"reminder_id"`
			DueAt      time.Time `json:"due_at"`
			Kind       string    `json:"kind"`
			Status     string    `json:"status"`
			Note       string    `json:"note"`
		} `json:"reminders"`
		RemindersScheduled int `json:"reminders_scheduled"`
	}
	s.Require().NoError(json.Unmarshal(w.Body.Bytes(), &ivResp2))
	s.Equal(2, ivResp2.RemindersScheduled)
	s.Require().Len(ivResp2.Reminders, 2)
	for _, r := range ivResp2.Reminders {
		s.Equal("interview", r.Kind)
		s.Equal("pending", r.Status)
	}
	// One reminder is due 24h before, the other 1h before.
	var due24, due1 time.Time
	for _, r := range ivResp2.Reminders {
		if r.Note == "24h before interview" {
			due24 = r.DueAt
		}
		if r.Note == "1h before interview" {
			due1 = r.DueAt
		}
	}
	s.True(due24.Equal(scheduled.Add(-24 * time.Hour)))
	s.True(due1.Equal(scheduled.Add(-1 * time.Hour)))

	// Max two per interview, including manual creation.
	w = s.do("POST", "/me/applications/"+app.ApplicationID+"/reminders", "cand_i", map[string]any{
		"due_at": scheduled.Add(-30 * time.Minute).Format(time.RFC3339), "kind": "interview", "interview_id": iid,
	})
	s.Equal(http.StatusConflict, w.Code, w.Body.String())

	// More than two offsets are rejected.
	w = s.do("PATCH", "/me/applications/"+app.ApplicationID+"/interviews/"+iid, "cand_i", map[string]any{
		"reminder_offsets_hours": []int{1, 2, 3},
	})
	s.Equal(http.StatusBadRequest, w.Code)

	// Rescheduling without offsets shifts existing reminders, not duplicates.
	newScheduled := scheduled.Add(2 * time.Hour)
	w = s.do("PATCH", "/me/applications/"+app.ApplicationID+"/interviews/"+iid, "cand_i", map[string]any{
		"scheduled_at": newScheduled.Format(time.RFC3339),
	})
	s.Require().Equal(http.StatusOK, w.Code, w.Body.String())
	s.Require().NoError(json.Unmarshal(w.Body.Bytes(), &ivResp2))
	s.Require().Len(ivResp2.Reminders, 2)
	for _, r := range ivResp2.Reminders {
		if r.Note == "24h before interview" {
			s.True(r.DueAt.Equal(newScheduled.Add(-24*time.Hour)), "got %v", r.DueAt)
		}
	}

	// Cancelling the interview stops pending reminders.
	w = s.do("PATCH", "/me/applications/"+app.ApplicationID+"/interviews/"+iid, "cand_i", map[string]any{"status": "cancelled"})
	s.Require().Equal(http.StatusOK, w.Code, w.Body.String())
	w = s.do("GET", "/me/applications/"+app.ApplicationID, "cand_i", nil)
	s.Require().Equal(http.StatusOK, w.Code)
	var detail struct {
		Interviews []struct {
			InterviewID string `json:"interview_id"`
			Status      string `json:"status"`
		} `json:"interviews"`
		Reminders []struct {
			Status     string `json:"status"`
			StopReason string `json:"stop_reason"`
			Kind       string `json:"kind"`
		} `json:"reminders"`
	}
	s.Require().NoError(json.Unmarshal(w.Body.Bytes(), &detail))
	s.Require().Len(detail.Interviews, 1)
	s.Equal("cancelled", detail.Interviews[0].Status)
	for _, r := range detail.Reminders {
		if r.Kind == "interview" {
			s.Equal("cancelled", r.Status)
			s.Equal("interview_cancelled", r.StopReason)
		}
	}

	// Ownership isolation.
	w = s.do("GET", "/me/applications/"+app.ApplicationID+"/interviews", "cand_other_i", nil)
	s.Equal(http.StatusNotFound, w.Code)
	w = s.do("PATCH", "/me/applications/"+app.ApplicationID+"/interviews/"+iid, "cand_other_i", map[string]any{"status": "completed"})
	s.Equal(http.StatusNotFound, w.Code)
}

func (s *TrackerSuite) TestInterviewPrepGroundedOnRequest() {
	_, err := s.db.ExecContext(s.ctx, `
INSERT INTO opportunities (canonical_id, slug, kind, title, description, issuing_entity, apply_url, status)
VALUES ('opp_prep_1', 'opp-prep-1', 'job', 'Data Analyst',
        'We need a Data Analyst with Python and SQL. Build dashboards and report insights. Python is used daily.',
        'Acme Ltd', 'https://acme.example/jobs/1', 'active') ON CONFLICT (canonical_id) DO NOTHING`)
	s.Require().NoError(err)
	_, err = s.db.ExecContext(s.ctx, `
INSERT INTO candidate_profiles (id, profile_id, name, current_title, years_experience, skills, strong_skills, working_skills, work_history)
VALUES ('cand_prep', 'cand_prep', 'Amina', 'Junior Analyst', 3,
        ARRAY['Python','SQL']::text[], ARRAY['Python']::text[], ARRAY[]::text[],
        '[{"title":"Junior Analyst","company":"Beta Co","summary":"Built weekly reports for the operations team"}]'::jsonb)`)
	s.Require().NoError(err)

	app := s.addExternal("cand_prep", map[string]any{
		"opportunity_id": "opp_prep_1", "job_title": "Data Analyst", "employer": "Acme Ltd",
		"confirmed": true, "applied_at": "2026-12-20T09:00:00Z",
	})
	scheduled := time.Date(2027, 1, 5, 15, 0, 0, 0, time.UTC)
	w := s.do("POST", "/me/applications/"+app.ApplicationID+"/interviews", "cand_prep", map[string]any{
		"scheduled_at": scheduled.Format(time.RFC3339), "timezone": "Africa/Nairobi",
		"location": "Nairobi office", "meeting_link": "https://meet.example/abc", "stage_type": "technical",
	})
	s.Require().Equal(http.StatusCreated, w.Code, w.Body.String())
	var iv struct {
		Interview struct {
			InterviewID string `json:"interview_id"`
		} `json:"interview"`
	}
	s.Require().NoError(json.Unmarshal(w.Body.Bytes(), &iv))

	// Prep is not generated automatically.
	w = s.do("GET", "/me/applications/"+app.ApplicationID, "cand_prep", nil)
	s.Require().Equal(http.StatusOK, w.Code)
	var before struct {
		InterviewPrep *map[string]any `json:"interview_prep"`
	}
	s.Require().NoError(json.Unmarshal(w.Body.Bytes(), &before))
	s.Nil(before.InterviewPrep)

	// Explicit action generates a grounded brief.
	w = s.do("POST", "/me/applications/"+app.ApplicationID+"/interview-prep", "cand_prep", map[string]any{
		"interview_id": iv.Interview.InterviewID,
	})
	s.Require().Equal(http.StatusOK, w.Code, w.Body.String())
	var prep struct {
		PrepID string `json:"prep_id"`
		Brief  struct {
			Facts []struct {
				Label, Value, Source string
			} `json:"facts"`
			Inferences []struct {
				Label, Value, Source string
			} `json:"inferences"`
			CompanyContextNote string `json:"company_context_note"`
			LikelyQuestions    []struct {
				Question      string `json:"question"`
				Basis         string `json:"basis"`
				Evidence      string `json:"evidence"`
				GapNote       string `json:"gap_note"`
				AnswerOutline struct {
					Situation, Task, Action, Result string
					Evidence                        []string `json:"evidence"`
					Missing                         bool     `json:"missing"`
				} `json:"answer_outline"`
			} `json:"likely_questions"`
			QuestionsToAsk []struct {
				Question string `json:"question"`
			} `json:"questions_to_ask"`
			Logistics struct {
				LocalTime string   `json:"local_time"`
				Timezone  string   `json:"timezone"`
				Missing   []string `json:"missing"`
			} `json:"logistics"`
			MissingEvidence []string `json:"missing_evidence"`
			Checklist       []string `json:"checklist"`
		} `json:"brief"`
	}
	s.Require().NoError(json.Unmarshal(w.Body.Bytes(), &prep))
	s.NotEmpty(prep.PrepID)
	factSources := map[string]string{}
	for _, f := range prep.Brief.Facts {
		factSources[f.Label] = f.Source
	}
	s.Equal("job_posting", factSources["Role"])
	s.Equal("job_posting", factSources["Employer"])
	s.Equal("candidate_profile", factSources["Your current title"])
	s.Contains(prep.Brief.CompanyContextNote, "No external company website")
	s.NotEmpty(prep.Brief.Inferences)
	for _, in := range prep.Brief.Inferences {
		s.Contains(in.Label, "inference")
	}
	s.GreaterOrEqual(len(prep.Brief.LikelyQuestions), 5)
	s.LessOrEqual(len(prep.Brief.LikelyQuestions), 10)
	foundPython, foundMissing := false, false
	for _, q := range prep.Brief.LikelyQuestions {
		if strings.Contains(q.Question, "Python") {
			foundPython = true
			s.Contains(strings.Join(q.AnswerOutline.Evidence, " "), "Python")
		}
		if q.GapNote != "" {
			foundMissing = true
		}
	}
	s.True(foundPython, "expected likely Python question")
	s.True(foundMissing, "expected missing-evidence gap note for unproven terms")
	s.NotEmpty(prep.Brief.QuestionsToAsk)
	s.NotEmpty(prep.Brief.Checklist)
	s.Equal("Africa/Nairobi", prep.Brief.Logistics.Timezone)
	s.Contains(prep.Brief.Logistics.LocalTime, "18:00")
	s.Contains(strings.Join(prep.Brief.Logistics.Missing, "\n"), "duration")

	// Detail now carries the brief.
	w = s.do("GET", "/me/applications/"+app.ApplicationID, "cand_prep", nil)
	s.Require().Equal(http.StatusOK, w.Code)
	s.Contains(w.Body.String(), prep.PrepID)

	// Feedback / close works and is owned.
	w = s.do("PATCH", "/me/applications/"+app.ApplicationID+"/interview-prep/"+prep.PrepID, "cand_prep", map[string]any{
		"user_feedback": "helpful", "status": "closed",
	})
	s.Require().Equal(http.StatusOK, w.Code, w.Body.String())
	s.Contains(w.Body.String(), `"user_feedback":"helpful"`)
	s.Contains(w.Body.String(), `"status":"closed"`)
	w = s.do("PATCH", "/me/applications/"+app.ApplicationID+"/interview-prep/"+prep.PrepID, "cand_other_prep", map[string]any{"status": "active"})
	s.Equal(http.StatusNotFound, w.Code)
	w = s.do("POST", "/me/applications/"+app.ApplicationID+"/interview-prep", "cand_other_prep", map[string]any{})
	s.Equal(http.StatusNotFound, w.Code)
}

func (s *TrackerSuite) TestOfferGatingGuidanceAndDrafts() {
	applied := s.addExternal("cand_o", map[string]any{
		"job_title": "Data Analyst", "employer": "Acme Ltd", "confirmed": true, "applied_at": "2026-12-20T09:00:00Z",
	})
	// Offer capture/guidance/drafts are refused before the candidate marks Offer.
	for _, tc := range []struct {
		method, path string
		body         any
	}{
		{"PUT", "/me/applications/" + applied.ApplicationID + "/offer", map[string]any{"base_salary": "1"}},
		{"POST", "/me/applications/" + applied.ApplicationID + "/offer-guidance", nil},
		{"POST", "/me/applications/" + applied.ApplicationID + "/offer-drafts", map[string]any{"kind": "accept"}},
	} {
		w := s.do(tc.method, tc.path, "cand_o", tc.body)
		s.Equal(http.StatusConflict, w.Code, "%s %s: %s", tc.method, tc.path, w.Body.String())
	}

	w := s.do("PATCH", "/me/applications/"+applied.ApplicationID, "cand_o", map[string]any{"stage": "offer"})
	s.Require().Equal(http.StatusOK, w.Code, w.Body.String())
	aid := applied.ApplicationID

	w = s.do("GET", "/me/applications/"+aid+"/offer", "cand_o", nil)
	s.Equal(http.StatusNotFound, w.Code)

	w = s.do("PUT", "/me/applications/"+aid+"/offer", "cand_o", map[string]any{
		"base_salary": "180000", "currency": "KES", "start_date": "1 March 2027", "benefits": "Medical cover",
	})
	s.Require().Equal(http.StatusOK, w.Code, w.Body.String())
	var offer struct {
		BaseSalary string `json:"base_salary"`
		Currency   string `json:"currency"`
		Guidance   *struct {
			Disclaimer          string   `json:"disclaimer"`
			Script              string   `json:"script"`
			MarketDataNote      string   `json:"market_data_note"`
			TypicallyNegotiable []string `json:"typically_negotiable"`
			UsuallyFixed        []string `json:"usually_fixed"`
			Facts               []struct {
				Label, Value string
			} `json:"facts"`
			Missing []string `json:"missing"`
		} `json:"guidance"`
	}
	s.Require().NoError(json.Unmarshal(w.Body.Bytes(), &offer))
	s.Equal("180000", offer.BaseSalary)
	s.Nil(offer.Guidance, "guidance must require an explicit request")

	w = s.do("POST", "/me/applications/"+aid+"/offer-guidance", "cand_o", nil)
	s.Require().Equal(http.StatusOK, w.Code, w.Body.String())
	s.Require().NoError(json.Unmarshal(w.Body.Bytes(), &offer))
	s.Require().NotNil(offer.Guidance)
	s.Contains(strings.ToLower(offer.Guidance.Disclaimer), "not legal or financial advice")
	s.Contains(offer.Guidance.Script, "KES 180000")
	s.Contains(offer.Guidance.Script, "1 March 2027")
	s.NotEmpty(offer.Guidance.TypicallyNegotiable)
	s.NotEmpty(offer.Guidance.UsuallyFixed)
	s.Contains(offer.Guidance.MarketDataNote, "does not invent")
	joinedFacts := ""
	for _, f := range offer.Guidance.Facts {
		joinedFacts += f.Label + ": " + f.Value + "\n"
	}
	s.Contains(joinedFacts, "KES 180000")

	// Offer drafts are persisted, editable and never sent.
	w = s.do("POST", "/me/applications/"+aid+"/offer-drafts", "cand_o", map[string]any{"kind": "accept"})
	s.Require().Equal(http.StatusCreated, w.Code, w.Body.String())
	var draft struct {
		DraftID string `json:"draft_id"`
		Kind    string `json:"kind"`
		Subject string `json:"subject"`
		Body    string `json:"body"`
	}
	s.Require().NoError(json.Unmarshal(w.Body.Bytes(), &draft))
	s.Equal("offer_accept", draft.Kind)
	s.Contains(draft.Body, "Data Analyst")
	s.Contains(draft.Body, "Acme Ltd")
	s.Contains(draft.Body, "1 March 2027")
	w = s.do("POST", "/me/applications/"+aid+"/offer-drafts", "cand_o", map[string]any{"kind": "negotiate"})
	s.Require().Equal(http.StatusCreated, w.Code, w.Body.String())
	s.Contains(w.Body.String(), "KES 180000")
	w = s.do("POST", "/me/applications/"+aid+"/offer-drafts", "cand_o", map[string]any{"kind": "decline"})
	s.Require().Equal(http.StatusCreated, w.Code, w.Body.String())
	w = s.do("POST", "/me/applications/"+aid+"/offer-drafts", "cand_o", map[string]any{"kind": "other"})
	s.Equal(http.StatusBadRequest, w.Code)

	// Detail includes offer + drafts.
	w = s.do("GET", "/me/applications/"+aid, "cand_o", nil)
	s.Require().Equal(http.StatusOK, w.Code)
	var detail struct {
		Offer  map[string]any   `json:"offer"`
		Drafts []map[string]any `json:"drafts"`
	}
	s.Require().NoError(json.Unmarshal(w.Body.Bytes(), &detail))
	s.NotNil(detail.Offer)
	s.Len(detail.Drafts, 3)

	// Ownership isolation.
	for _, tc := range []struct {
		method, path string
		body         any
	}{
		{"GET", "/me/applications/" + aid + "/offer", nil},
		{"PUT", "/me/applications/" + aid + "/offer", map[string]any{"base_salary": "1"}},
		{"POST", "/me/applications/" + aid + "/offer-guidance", nil},
		{"POST", "/me/applications/" + aid + "/offer-drafts", map[string]any{"kind": "accept"}},
	} {
		w := s.do(tc.method, tc.path, "cand_other_o", tc.body)
		s.Equal(http.StatusNotFound, w.Code, "%s %s", tc.method, tc.path)
	}
	s.Positive(s.eventKinds(aid)["offer_recorded"])
	s.Positive(s.eventKinds(aid)["offer_guidance_generated"])
	s.Positive(s.eventKinds(aid)["draft_generated"])
}
