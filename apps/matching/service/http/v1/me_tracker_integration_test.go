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
		HireApplications: s.hire,
		Now:              func() time.Time { return s.now },
		NewID: func() string {
			idSeq++
			return "id_" + string(rune('a'+idSeq))
		},
	}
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
	s.mux.Handle("POST /me/applications/{id}/reminders", auth(v1.TrackerReminderHandler(deps)))
	s.mux.Handle("PATCH /me/applications/{id}/reminders/{rid}", auth(v1.TrackerReminderHandler(deps)))
	s.mux.Handle("DELETE /me/applications/{id}/reminders/{rid}", auth(v1.TrackerReminderHandler(deps)))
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
	OutcomeVerification string     `json:"outcome_verification"`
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
