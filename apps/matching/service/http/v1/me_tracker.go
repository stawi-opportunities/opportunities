package v1

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/apps/matching/service/business/account"
	"github.com/stawi-opportunities/opportunities/pkg/applications"
	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
)

// HireApplicationLister reads the signed-in candidate's own Stawi Hire
// applications (candidate-visible projection only: no employer notes, score,
// panel or other applicants).
type HireApplicationLister interface {
	List(ctx context.Context, profileID string) ([]account.OnSiteApplication, bool, error)
}

// TrackerDeps wires the unified Stawi CV candidate tracker.
type TrackerDeps struct {
	Store            *applications.Store
	EventLog         *applications.EventLog
	NotesStore       *applications.NotesStore
	RemindersStore   *applications.RemindersStore
	HireApplications HireApplicationLister
	Now              func() time.Time
	NewID            func() string
}

func (d *TrackerDeps) now() time.Time {
	if d != nil && d.Now != nil {
		return d.Now().UTC()
	}
	return time.Now().UTC()
}

func (d *TrackerDeps) newID() string {
	if d != nil && d.NewID != nil {
		return d.NewID()
	}
	return newTrackerID()
}

func (d *TrackerDeps) writeEvent(ctx context.Context, kind applications.EventKind, app *applications.Application, actor applications.Actor, data map[string]any) {
	if d == nil || d.EventLog == nil || app == nil {
		return
	}
	if err := d.EventLog.Write(ctx, applications.Event{
		EventID:       d.newID(),
		OccurredAt:    d.now(),
		ApplicationID: app.ApplicationID,
		CandidateID:   app.CandidateID,
		Kind:          kind,
		FromStatus:    app.Status,
		ToStatus:      app.Status,
		Actor:         actor,
		Data:          data,
	}); err != nil {
		util.Log(ctx).WithError(err).Warn("me/applications: write event failed")
	}
}

type trackerApplicationDTO struct {
	ApplicationID       string     `json:"application_id"`
	OpportunityID       string     `json:"opportunity_id"`
	Source              string     `json:"source"`
	SourceLabel         string     `json:"source_label"`
	SourceRef           string     `json:"source_ref,omitempty"`
	JobTitle            string     `json:"job_title"`
	Employer            string     `json:"employer,omitempty"`
	JobURL              string     `json:"job_url,omitempty"`
	JobSource           string     `json:"job_source,omitempty"`
	Stage               string     `json:"stage"`
	SubmissionConfirmed bool       `json:"submission_confirmed"`
	SubmissionState     string     `json:"submission_state"`
	AppliedAt           *time.Time `json:"applied_at,omitempty"`
	OpenedAt            time.Time  `json:"opened_at"`
	LastUpdateAt        time.Time  `json:"last_update_at"`
	LastEmployerEventAt *time.Time `json:"last_employer_event_at,omitempty"`
	ConfirmedAt         *time.Time `json:"confirmed_at,omitempty"`
	Channel             string     `json:"channel,omitempty"`
	Provenance          string     `json:"provenance"`
	StageProvenance     string     `json:"stage_provenance,omitempty"`
	OutcomeVerification string     `json:"outcome_verification,omitempty"`
}

func toTrackerApplicationDTO(a *applications.Application) trackerApplicationDTO {
	source := applications.Source(a.Source)
	if !source.Valid() {
		source = applications.SourceExternal
	}
	confirmed := source == applications.SourceStawiHire || a.SubmissionConfirmedAt != nil || a.SubmittedAt != nil
	state := "opened"
	if confirmed {
		state = "confirmed"
	}
	stage := ""
	if confirmed {
		stage = string(applications.CanonicalTrackerStage(a.SeekerStage, a.Status))
	}
	provenance := "opened"
	stageProvenance := ""
	if confirmed {
		if source == applications.SourceStawiHire {
			provenance = "stawi_hire_platform"
			stageProvenance = "stawi_hire_platform"
			if _, ok := applications.CanonicalSeekerStage(a.SeekerStage); ok {
				provenance = "candidate_update"
				stageProvenance = "candidate_update"
			}
		} else {
			provenance = "candidate"
			stageProvenance = "candidate"
		}
	}
	outcomeVerified := ""
	if source == applications.SourceStawiHire && stage == string(applications.SeekerHired) {
		if a.Status == applications.StatusAccepted {
			outcomeVerified = "platform_confirmed"
		} else {
			outcomeVerified = "self_reported"
		}
	} else if source == applications.SourceExternal && confirmed && applications.IsTerminalSeekerStage(applications.SeekerStage(stage)) {
		outcomeVerified = "self_reported"
	}
	appliedAt := a.SubmittedAt
	if confirmed && appliedAt == nil {
		t := a.CreatedAt
		appliedAt = &t
	}
	dto := trackerApplicationDTO{
		ApplicationID:       a.ApplicationID,
		OpportunityID:       a.OpportunityID,
		Source:              string(source),
		SourceLabel:         source.Label(),
		SourceRef:           a.SourceRef,
		JobTitle:            a.JobTitle,
		Employer:            a.EmployerName,
		JobURL:              a.JobURL,
		JobSource:           a.JobSource,
		Stage:               stage,
		SubmissionConfirmed: confirmed,
		SubmissionState:     state,
		OpenedAt:            a.CreatedAt,
		LastUpdateAt:        a.UpdatedAt,
		LastEmployerEventAt: a.LastEmployerEventAt,
		ConfirmedAt:         a.SubmissionConfirmedAt,
		Channel:             a.Channel,
		Provenance:          provenance,
		StageProvenance:     stageProvenance,
		OutcomeVerification: outcomeVerified,
	}
	if confirmed {
		dto.AppliedAt = appliedAt
	}
	if a.SubmissionConfirmedAt != nil {
		dto.ConfirmedAt = a.SubmissionConfirmedAt
	}
	if dto.JobTitle == "" {
		dto.JobTitle = "(untitled job)"
	}
	return dto
}

type trackerEventDTO struct {
	EventID    string         `json:"event_id"`
	OccurredAt time.Time      `json:"occurred_at"`
	Kind       string         `json:"kind"`
	Actor      string         `json:"actor"`
	Data       map[string]any `json:"data,omitempty"`
}

type trackerNoteDTO struct {
	NoteID    string    `json:"note_id"`
	Body      string    `json:"body"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

type trackerReminderDTO struct {
	ReminderID  string     `json:"reminder_id"`
	DueAt       time.Time  `json:"due_at"`
	Status      string     `json:"status"`
	Note        string     `json:"note,omitempty"`
	CompletedAt *time.Time `json:"completed_at,omitempty"`
}

func (d *TrackerDeps) syncHireApplications(ctx context.Context, candidateID string) {
	if d == nil || d.HireApplications == nil || d.Store == nil {
		return
	}
	rows, _, err := d.HireApplications.List(ctx, candidateID)
	if err != nil {
		// Stawi Hire being unreachable must not hide the candidate's local
		// tracker records (graceful degradation; last synced state remains).
		util.Log(ctx).WithError(err).WithField("candidate_id", candidateID).Warn("me/applications: Stawi Hire milestone sync unavailable")
		return
	}
	// One candidate-application record per candidate-job pair: if Stawi Hire
	// has more than one historical application for the same job, prefer the
	// active one, else the most recently updated.
	byJob := map[string]account.OnSiteApplication{}
	rank := func(a account.OnSiteApplication) (int, time.Time) {
		active := 0
		if strings.EqualFold(a.Status, "active") {
			active = 1
		}
		var latest time.Time
		if a.AppliedAt != nil {
			latest = *a.AppliedAt
		}
		if a.LastChangeAt != nil && a.LastChangeAt.After(latest) {
			latest = *a.LastChangeAt
		}
		return active, latest
	}
	for _, row := range rows {
		if strings.TrimSpace(row.JobID) == "" || strings.TrimSpace(row.ID) == "" {
			continue
		}
		cur, ok := byJob[row.JobID]
		if !ok {
			byJob[row.JobID] = row
			continue
		}
		ca, cl := rank(cur)
		ra, rl := rank(row)
		if ra > ca || (ra == ca && rl.After(cl)) {
			byJob[row.JobID] = row
		}
	}
	for _, row := range byJob {
		var created, updated time.Time
		if row.AppliedAt != nil {
			created = *row.AppliedAt
		}
		if row.LastChangeAt != nil {
			updated = *row.LastChangeAt
		}
		if updated.IsZero() {
			updated = created
		}
		if _, err := d.Store.SyncHireApplication(ctx, candidateID, applications.HireApplicationSync{
			ApplicationID: row.ID,
			JobID:         row.JobID,
			JobTitle:      row.JobTitle,
			EmployerName:  row.Employer,
			Stage:         row.Stage,
			Status:        row.Status,
			CreatedAt:     created,
			UpdatedAt:     updated,
		}); err != nil {
			util.Log(ctx).WithError(err).WithField("candidate_id", candidateID).WithField("hire_application_id", row.ID).
				Warn("me/applications: sync Stawi Hire application failed")
		}
	}
}

// TrackerListHandler serves GET /me/applications — the unified Stawi CV
// candidate application tracker (Stawi Hire + External in one list).
func TrackerListHandler(deps *TrackerDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", "GET")
			httpmw.ProblemJSON(w, http.StatusMethodNotAllowed, "method_not_allowed", "use GET")
			return
		}
		if deps == nil || deps.Store == nil {
			httpmw.ProblemJSON(w, http.StatusServiceUnavailable, "unavailable", "applications tracker unavailable")
			return
		}
		ctx := r.Context()
		candidateID := httpmw.CandidateFromContext(ctx)
		if r.URL.Query().Get("refresh") == "" {
			deps.syncHireApplications(ctx, candidateID)
		}
		apps, err := deps.Store.ListTrackerByCandidate(ctx, candidateID)
		if err != nil {
			util.Log(ctx).WithError(err).WithField("candidate_id", candidateID).Error("me/applications: list failed")
			httpmw.ProblemJSON(w, http.StatusBadGateway, "list_failed", "could not load your applications")
			return
		}
		sourceFilter := strings.TrimSpace(r.URL.Query().Get("source"))
		stageFilter := strings.TrimSpace(r.URL.Query().Get("stage"))
		items := make([]trackerApplicationDTO, 0, len(apps))
		for i := range apps {
			dto := toTrackerApplicationDTO(&apps[i])
			if sourceFilter != "" && dto.Source != sourceFilter {
				continue
			}
			if stageFilter != "" && dto.Stage != stageFilter {
				continue
			}
			items = append(items, dto)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(struct {
			Items []trackerApplicationDTO `json:"items"`
		}{Items: items})
	}
}

// TrackerDetailHandler serves GET /me/applications/{id} with timeline events
// and the candidate's own notes/reminders.
func TrackerDetailHandler(deps *TrackerDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", "GET")
			httpmw.ProblemJSON(w, http.StatusMethodNotAllowed, "method_not_allowed", "use GET")
			return
		}
		if deps == nil || deps.Store == nil {
			httpmw.ProblemJSON(w, http.StatusServiceUnavailable, "unavailable", "applications tracker unavailable")
			return
		}
		ctx := r.Context()
		candidateID := httpmw.CandidateFromContext(ctx)
		id := strings.TrimSpace(r.PathValue("id"))
		app, err := deps.Store.GetByID(ctx, id)
		if errors.Is(err, applications.ErrNotFound) || (err == nil && app.CandidateID != candidateID) {
			httpmw.ProblemJSON(w, http.StatusNotFound, "application_not_found", "application not found")
			return
		}
		if err != nil {
			util.Log(ctx).WithError(err).Error("me/applications: detail failed")
			httpmw.ProblemJSON(w, http.StatusBadGateway, "lookup_failed", "could not load the application")
			return
		}
		events := make([]trackerEventDTO, 0)
		if deps.EventLog != nil {
			if evts, evErr := deps.EventLog.ListByApplication(ctx, app.ApplicationID, 100); evErr == nil {
				for _, e := range evts {
					events = append(events, trackerEventDTO{EventID: e.EventID, OccurredAt: e.OccurredAt, Kind: string(e.Kind), Actor: string(e.Actor), Data: e.Data})
				}
			}
		}
		notes := make([]trackerNoteDTO, 0)
		if deps.NotesStore != nil {
			if rows, nErr := deps.NotesStore.ListByApplication(ctx, app.ApplicationID, 200); nErr == nil {
				for _, n := range rows {
					notes = append(notes, trackerNoteDTO{NoteID: n.NoteID, Body: n.Body, CreatedAt: n.CreatedAt, UpdatedAt: n.UpdatedAt})
				}
			}
		}
		reminders := make([]trackerReminderDTO, 0)
		if deps.RemindersStore != nil {
			if rows, rErr := deps.RemindersStore.ListActiveByApplication(ctx, app.ApplicationID); rErr == nil {
				for _, rr := range rows {
					reminders = append(reminders, trackerReminderDTO{ReminderID: rr.ReminderID, DueAt: rr.DueAt, Status: string(rr.Status), Note: rr.Note, CompletedAt: rr.CompletedAt})
				}
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(struct {
			Application trackerApplicationDTO `json:"application"`
			Events      []trackerEventDTO     `json:"events"`
			Notes       []trackerNoteDTO      `json:"notes"`
			Reminders   []trackerReminderDTO  `json:"reminders"`
		}{Application: toTrackerApplicationDTO(app), Events: events, Notes: notes, Reminders: reminders})
	}
}

type createExternalReq struct {
	OpportunityID string `json:"opportunity_id"`
	JobTitle      string `json:"job_title"`
	Employer      string `json:"employer"`
	JobURL        string `json:"job_url"`
	JobSource     string `json:"job_source"`
	Channel       string `json:"channel"`
	Stage         string `json:"stage"`
	AppliedAt     string `json:"applied_at"`
	Confirmed     *bool  `json:"confirmed"`
	Submitted     *bool  `json:"submitted"`
}

func validateSnapshot(jobTitle, employer, jobURL, jobSource string) (string, string, string, string, error) {
	jobTitle = strings.TrimSpace(jobTitle)
	employer = strings.TrimSpace(employer)
	jobURL = strings.TrimSpace(jobURL)
	jobSource = strings.TrimSpace(jobSource)
	if jobTitle == "" {
		return "", "", "", "", errors.New("job_title is required")
	}
	if len([]rune(jobTitle)) > 200 {
		return "", "", "", "", errors.New("job_title is too long")
	}
	if len([]rune(employer)) > 200 {
		return "", "", "", "", errors.New("employer is too long")
	}
	if len([]rune(jobSource)) > 120 {
		return "", "", "", "", errors.New("job_source is too long")
	}
	if len(jobURL) > 2000 {
		return "", "", "", "", errors.New("job_url is too long")
	}
	if jobURL != "" {
		u, err := url.Parse(jobURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return "", "", "", "", errors.New("job_url must be an http(s) URL")
		}
	}
	return jobTitle, employer, jobURL, jobSource, nil
}

func parseAppliedAt(raw string) (*time.Time, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	t, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return nil, errors.New("applied_at must be an RFC3339 time")
	}
	return &t, nil
}

func trackerProblem(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, applications.ErrInvalidStageUpdate):
		httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_stage", err.Error())
	case errors.Is(err, applications.ErrSubmissionNotConfirmed):
		httpmw.ProblemJSON(w, http.StatusConflict, "submission_not_confirmed", "Confirm you submitted this application before changing its stage.")
	case errors.Is(err, applications.ErrNotExternal):
		httpmw.ProblemJSON(w, http.StatusBadRequest, "not_external", "This action is only for external applications.")
	case errors.Is(err, applications.ErrNotFound):
		httpmw.ProblemJSON(w, http.StatusNotFound, "application_not_found", "application not found")
	default:
		httpmw.ProblemJSON(w, http.StatusBadGateway, "application_failed", "could not save the application")
	}
}

// TrackerCreateExternalHandler serves POST /me/applications/external: a
// candidate manually adds an external job as opened or confirmed submitted.
func TrackerCreateExternalHandler(deps *TrackerDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", "POST")
			httpmw.ProblemJSON(w, http.StatusMethodNotAllowed, "method_not_allowed", "use POST")
			return
		}
		if deps == nil || deps.Store == nil {
			httpmw.ProblemJSON(w, http.StatusServiceUnavailable, "unavailable", "applications tracker unavailable")
			return
		}
		ctx := r.Context()
		candidateID := httpmw.CandidateFromContext(ctx)
		var in createExternalReq
		if err := json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&in); err != nil {
			httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_json", "request body is not valid JSON")
			return
		}
		title, employer, jobURL, jobSource, err := validateSnapshot(in.JobTitle, in.Employer, in.JobURL, in.JobSource)
		if err != nil {
			httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_application", err.Error())
			return
		}
		confirmed := false
		if in.Confirmed != nil {
			confirmed = *in.Confirmed
		} else if in.Submitted != nil {
			confirmed = *in.Submitted
		}
		stage := applications.SeekerStage("")
		if rawStage := strings.TrimSpace(in.Stage); rawStage != "" {
			if !confirmed {
				httpmw.ProblemJSON(w, http.StatusBadRequest, "submission_not_confirmed", "Confirm you submitted this application before setting its stage.")
				return
			}
			canonical, ok := applications.CanonicalSeekerStage(rawStage)
			if !ok {
				httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_stage", "unknown application stage")
				return
			}
			stage = canonical
		}
		channel := applications.Channel(strings.TrimSpace(in.Channel))
		if channel != "" && !channel.Valid() {
			httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_channel", "unknown application channel")
			return
		}
		appliedAt, err := parseAppliedAt(in.AppliedAt)
		if err != nil {
			httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_applied_at", err.Error())
			return
		}
		oppID := strings.TrimSpace(in.OpportunityID)
		if oppID != "" {
			if existing, getErr := deps.Store.GetByPair(ctx, candidateID, oppID); getErr == nil {
				// One candidate-application record per candidate-job pair.
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(toTrackerApplicationDTO(existing))
				return
			} else if !errors.Is(getErr, applications.ErrNotFound) {
				trackerProblem(w, getErr)
				return
			}
		}
		app, err := deps.Store.CreateExternal(ctx, applications.ExternalApplicationInput{
			ApplicationID: deps.newID(),
			CandidateID:   candidateID,
			OpportunityID: oppID,
			JobTitle:      title,
			EmployerName:  employer,
			JobURL:        jobURL,
			JobSource:     jobSource,
			Channel:       channel,
			Confirmed:     confirmed,
			Stage:         stage,
			AppliedAt:     appliedAt,
		})
		if err != nil {
			trackerProblem(w, err)
			return
		}
		deps.writeEvent(ctx, applications.EventKindCreated, app, applications.ActorUser, map[string]any{
			"source": "external", "submission_state": map[bool]string{true: "confirmed", false: "opened"}[confirmed],
		})
		if confirmed {
			deps.writeEvent(ctx, applications.EventKindSubmissionSucceeded, app, applications.ActorUser, map[string]any{"confirmed_by": "candidate"})
		} else {
			deps.writeEvent(ctx, applications.EventKindSubmissionAttempted, app, applications.ActorUser, map[string]any{"opened_only": true})
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(toTrackerApplicationDTO(app))
	}
}

func loadOwnTrackerApp(w http.ResponseWriter, deps *TrackerDeps, ctx context.Context, candidateID, id string) (*applications.Application, bool) {
	app, err := deps.Store.GetByID(ctx, id)
	if errors.Is(err, applications.ErrNotFound) || (err == nil && app.CandidateID != candidateID) {
		httpmw.ProblemJSON(w, http.StatusNotFound, "application_not_found", "application not found")
		return nil, false
	}
	if err != nil {
		trackerProblem(w, err)
		return nil, false
	}
	return app, true
}

// TrackerConfirmHandler serves POST /me/applications/{id}/confirm. It is the
// explicit candidate confirmation that an external application was submitted;
// until then it stays labelled opened and cannot claim applied.
func TrackerConfirmHandler(deps *TrackerDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", "POST")
			httpmw.ProblemJSON(w, http.StatusMethodNotAllowed, "method_not_allowed", "use POST")
			return
		}
		if deps == nil || deps.Store == nil {
			httpmw.ProblemJSON(w, http.StatusServiceUnavailable, "unavailable", "applications tracker unavailable")
			return
		}
		ctx := r.Context()
		candidateID := httpmw.CandidateFromContext(ctx)
		id := strings.TrimSpace(r.PathValue("id"))
		app, ok := loadOwnTrackerApp(w, deps, ctx, candidateID, id)
		if !ok {
			return
		}
		if app.Source != string(applications.SourceExternal) {
			trackerProblem(w, applications.ErrNotExternal)
			return
		}
		var in struct {
			Stage     string `json:"stage"`
			AppliedAt string `json:"applied_at"`
		}
		if r.Body != nil {
			if err := json.NewDecoder(io.LimitReader(r.Body, 4*1024)).Decode(&in); err != nil && !errors.Is(err, io.EOF) {
				httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_json", "request body is not valid JSON")
				return
			}
		}
		var stage *applications.SeekerStage
		if raw := strings.TrimSpace(in.Stage); raw != "" {
			canonical, valid := applications.CanonicalSeekerStage(raw)
			if !valid {
				httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_stage", "unknown application stage")
				return
			}
			stage = &canonical
		}
		at, err := parseAppliedAt(in.AppliedAt)
		if err != nil {
			httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_applied_at", err.Error())
			return
		}
		when := deps.now()
		if at != nil {
			when = *at
		}
		wasConfirmed := app.SubmissionConfirmedAt != nil || app.SubmittedAt != nil
		updated, err := deps.Store.ConfirmSubmission(ctx, candidateID, id, when, stage)
		if err != nil {
			trackerProblem(w, err)
			return
		}
		if !wasConfirmed {
			deps.writeEvent(ctx, applications.EventKindSubmissionSucceeded, updated, applications.ActorUser, map[string]any{"confirmed_by": "candidate"})
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(toTrackerApplicationDTO(updated))
	}
}

type trackerPatchReq struct {
	Stage            *string `json:"stage"`
	Channel          *string `json:"channel"`
	ConfirmSubmitted bool    `json:"confirm_submitted"`
	AppliedAt        *string `json:"applied_at"`
	JobTitle         *string `json:"job_title"`
	Employer         *string `json:"employer"`
	JobURL           *string `json:"job_url"`
	JobSource        *string `json:"job_source"`
}

// TrackerPatchHandler serves PATCH /me/applications/{id}: correct stage or
// channel, confirm an external submission, or fix an external job snapshot.
func TrackerPatchHandler(deps *TrackerDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPatch {
			w.Header().Set("Allow", "PATCH")
			httpmw.ProblemJSON(w, http.StatusMethodNotAllowed, "method_not_allowed", "use PATCH")
			return
		}
		if deps == nil || deps.Store == nil {
			httpmw.ProblemJSON(w, http.StatusServiceUnavailable, "unavailable", "applications tracker unavailable")
			return
		}
		ctx := r.Context()
		candidateID := httpmw.CandidateFromContext(ctx)
		id := strings.TrimSpace(r.PathValue("id"))
		app, ok := loadOwnTrackerApp(w, deps, ctx, candidateID, id)
		if !ok {
			return
		}
		var in trackerPatchReq
		if err := json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&in); err != nil {
			httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_json", "request body is not valid JSON")
			return
		}
		if app.Source != string(applications.SourceExternal) &&
			(in.JobTitle != nil || in.Employer != nil || in.JobURL != nil || in.JobSource != nil) {
			trackerProblem(w, applications.ErrNotExternal)
			return
		}
		if in.ConfirmSubmitted && app.Source != string(applications.SourceExternal) {
			trackerProblem(w, applications.ErrNotExternal)
			return
		}
		if in.JobTitle != nil || in.Employer != nil || in.JobURL != nil || in.JobSource != nil {
			title, employer, jobURL, jobSource := app.JobTitle, app.EmployerName, app.JobURL, app.JobSource
			if in.JobTitle != nil {
				title = *in.JobTitle
			}
			if in.Employer != nil {
				employer = *in.Employer
			}
			if in.JobURL != nil {
				jobURL = *in.JobURL
			}
			if in.JobSource != nil {
				jobSource = *in.JobSource
			}
			t, emp, u, src, err := validateSnapshot(title, employer, jobURL, jobSource)
			if err != nil {
				httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_application", err.Error())
				return
			}
			updated, err := deps.Store.UpdateExternalDetails(ctx, candidateID, id, applications.ExternalDetailsPatch{
				JobTitle: &t, EmployerName: &emp, JobURL: &u, JobSource: &src,
			})
			if err != nil {
				trackerProblem(w, err)
				return
			}
			app = updated
		}
		wasConfirmed := app.SubmissionConfirmedAt != nil || app.SubmittedAt != nil
		if in.ConfirmSubmitted && !wasConfirmed {
			at, err := parseAppliedAt(derefString(in.AppliedAt))
			if err != nil {
				httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_applied_at", err.Error())
				return
			}
			when := deps.now()
			if at != nil {
				when = *at
			}
			updated, err := deps.Store.ConfirmSubmission(ctx, candidateID, id, when, nil)
			if err != nil {
				trackerProblem(w, err)
				return
			}
			app = updated
			deps.writeEvent(ctx, applications.EventKindSubmissionSucceeded, app, applications.ActorUser, map[string]any{"confirmed_by": "candidate"})
		}
		var stage *applications.SeekerStage
		if in.Stage != nil {
			canonical, valid := applications.CanonicalSeekerStage(*in.Stage)
			if !valid {
				httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_stage", "unknown application stage")
				return
			}
			stage = &canonical
		}
		var channel *applications.Channel
		if in.Channel != nil {
			ch := applications.Channel(strings.TrimSpace(*in.Channel))
			if !ch.Valid() {
				httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_channel", "unknown application channel")
				return
			}
			channel = &ch
		}
		if stage != nil || channel != nil {
			update := applications.StageUpdate{Stage: stage, Channel: channel}
			res, err := deps.Store.SetStageByID(ctx, candidateID, id, update)
			if err != nil {
				trackerProblem(w, err)
				return
			}
			if res.Updated {
				data := map[string]any{"stage": string(res.Stage)}
				if channel != nil {
					data["channel"] = string(res.Channel)
				}
				deps.writeEvent(ctx, applications.EventKindStateChanged, app, applications.ActorUser, data)
			}
		}
		fresh, err := deps.Store.GetByID(ctx, id)
		if err != nil {
			trackerProblem(w, err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(toTrackerApplicationDTO(fresh))
	}
}

func derefString(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func newTrackerID() string {
	// xid is already used for other candidate-side row ids.
	return applications.NewID()
}

func trackerAppConfirmed(a *applications.Application) bool {
	if a.Source == string(applications.SourceStawiHire) {
		return true
	}
	return a.SubmissionConfirmedAt != nil || a.SubmittedAt != nil
}

// TrackerNoteHandler serves POST /me/applications/{id}/notes,
// PATCH /me/applications/{id}/notes/{note_id} and DELETE .../{note_id}.
func TrackerNoteHandler(deps *TrackerDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if deps == nil || deps.Store == nil || deps.NotesStore == nil {
			httpmw.ProblemJSON(w, http.StatusServiceUnavailable, "unavailable", "application notes unavailable")
			return
		}
		ctx := r.Context()
		candidateID := httpmw.CandidateFromContext(ctx)
		appID := strings.TrimSpace(r.PathValue("id"))
		app, ok := loadOwnTrackerApp(w, deps, ctx, candidateID, appID)
		if !ok {
			return
		}
		noteID := strings.TrimSpace(r.PathValue("note_id"))
		switch r.Method {
		case http.MethodPost:
			if noteID != "" {
				httpmw.ProblemJSON(w, http.StatusMethodNotAllowed, "method_not_allowed", "use PATCH or DELETE")
				return
			}
			var in struct {
				Body string `json:"body"`
			}
			if err := json.NewDecoder(io.LimitReader(r.Body, 8*1024)).Decode(&in); err != nil {
				httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_json", "request body is not valid JSON")
				return
			}
			body := strings.TrimSpace(in.Body)
			if body == "" {
				httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_note", "note body is required")
				return
			}
			if len([]rune(body)) > 4000 {
				httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_note", "note is too long")
				return
			}
			n, err := deps.NotesStore.Create(ctx, applications.Note{NoteID: deps.newID(), ApplicationID: app.ApplicationID, Body: body})
			if err != nil {
				trackerProblem(w, err)
				return
			}
			deps.writeEvent(ctx, applications.EventKindNoteAdded, app, applications.ActorUser, map[string]any{"note_id": n.NoteID})
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(trackerNoteDTO{NoteID: n.NoteID, Body: n.Body, CreatedAt: n.CreatedAt, UpdatedAt: n.UpdatedAt})
		case http.MethodPatch:
			if noteID == "" {
				httpmw.ProblemJSON(w, http.StatusBadRequest, "note_id_required", "note_id is required")
				return
			}
			cur, err := deps.NotesStore.Get(ctx, noteID)
			if errors.Is(err, applications.ErrNotFound) || (err == nil && cur.ApplicationID != app.ApplicationID) {
				httpmw.ProblemJSON(w, http.StatusNotFound, "note_not_found", "note not found")
				return
			}
			if err != nil {
				trackerProblem(w, err)
				return
			}
			var in struct {
				Body string `json:"body"`
			}
			if err := json.NewDecoder(io.LimitReader(r.Body, 8*1024)).Decode(&in); err != nil {
				httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_json", "request body is not valid JSON")
				return
			}
			body := strings.TrimSpace(in.Body)
			if body == "" {
				httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_note", "note body is required")
				return
			}
			if len([]rune(body)) > 4000 {
				httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_note", "note is too long")
				return
			}
			n, err := deps.NotesStore.Update(ctx, noteID, body)
			if err != nil {
				trackerProblem(w, err)
				return
			}
			deps.writeEvent(ctx, applications.EventKindNoteEdited, app, applications.ActorUser, map[string]any{"note_id": noteID})
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(trackerNoteDTO{NoteID: n.NoteID, Body: n.Body, CreatedAt: n.CreatedAt, UpdatedAt: n.UpdatedAt})
		case http.MethodDelete:
			if noteID == "" {
				httpmw.ProblemJSON(w, http.StatusBadRequest, "note_id_required", "note_id is required")
				return
			}
			cur, err := deps.NotesStore.Get(ctx, noteID)
			if errors.Is(err, applications.ErrNotFound) || (err == nil && cur.ApplicationID != app.ApplicationID) {
				httpmw.ProblemJSON(w, http.StatusNotFound, "note_not_found", "note not found")
				return
			}
			if err != nil {
				trackerProblem(w, err)
				return
			}
			if err := deps.NotesStore.SoftDelete(ctx, noteID); err != nil {
				trackerProblem(w, err)
				return
			}
			deps.writeEvent(ctx, applications.EventKindNoteDeleted, app, applications.ActorUser, map[string]any{"note_id": noteID})
			w.WriteHeader(http.StatusNoContent)
		default:
			w.Header().Set("Allow", "POST, PATCH, DELETE")
			httpmw.ProblemJSON(w, http.StatusMethodNotAllowed, "method_not_allowed", "use POST, PATCH or DELETE")
		}
	}
}

// TrackerReminderHandler serves POST /me/applications/{id}/reminders,
// PATCH /me/applications/{id}/reminders/{rid} and DELETE .../{rid}.
func TrackerReminderHandler(deps *TrackerDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if deps == nil || deps.Store == nil || deps.RemindersStore == nil {
			httpmw.ProblemJSON(w, http.StatusServiceUnavailable, "unavailable", "application reminders unavailable")
			return
		}
		ctx := r.Context()
		candidateID := httpmw.CandidateFromContext(ctx)
		appID := strings.TrimSpace(r.PathValue("id"))
		app, ok := loadOwnTrackerApp(w, deps, ctx, candidateID, appID)
		if !ok {
			return
		}
		rid := strings.TrimSpace(r.PathValue("rid"))
		switch r.Method {
		case http.MethodPost:
			if rid != "" {
				httpmw.ProblemJSON(w, http.StatusMethodNotAllowed, "method_not_allowed", "use PATCH or DELETE")
				return
			}
			if !trackerAppConfirmed(app) {
				trackerProblem(w, applications.ErrSubmissionNotConfirmed)
				return
			}
			var in struct {
				DueAt string `json:"due_at"`
				Note  string `json:"note"`
			}
			if err := json.NewDecoder(io.LimitReader(r.Body, 8*1024)).Decode(&in); err != nil {
				httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_json", "request body is not valid JSON")
				return
			}
			due, err := time.Parse(time.RFC3339, strings.TrimSpace(in.DueAt))
			if err != nil {
				httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_due_at", "due_at must be an RFC3339 time")
				return
			}
			note := strings.TrimSpace(in.Note)
			if len([]rune(note)) > 1000 {
				httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_note", "reminder note is too long")
				return
			}
			rr, err := deps.RemindersStore.Create(ctx, applications.Reminder{
				ReminderID: deps.newID(), ApplicationID: app.ApplicationID, DueAt: due.UTC(), Status: applications.ReminderPending, Note: note,
			})
			if err != nil {
				trackerProblem(w, err)
				return
			}
			deps.writeEvent(ctx, applications.EventKindReminderSet, app, applications.ActorUser, map[string]any{"reminder_id": rr.ReminderID, "due_at": rr.DueAt})
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(trackerReminderDTO{ReminderID: rr.ReminderID, DueAt: rr.DueAt, Status: string(rr.Status), Note: rr.Note, CompletedAt: rr.CompletedAt})
		case http.MethodPatch:
			if rid == "" {
				httpmw.ProblemJSON(w, http.StatusBadRequest, "reminder_id_required", "reminder_id is required")
				return
			}
			cur, err := deps.RemindersStore.Get(ctx, rid)
			if errors.Is(err, applications.ErrNotFound) || (err == nil && cur.ApplicationID != app.ApplicationID) || (err == nil && cur.DeletedAt != nil) {
				httpmw.ProblemJSON(w, http.StatusNotFound, "reminder_not_found", "reminder not found")
				return
			}
			if err != nil {
				trackerProblem(w, err)
				return
			}
			var in struct {
				DueAt  *string `json:"due_at"`
				Status *string `json:"status"`
				Note   *string `json:"note"`
			}
			if err := json.NewDecoder(io.LimitReader(r.Body, 8*1024)).Decode(&in); err != nil {
				httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_json", "request body is not valid JSON")
				return
			}
			patch := applications.ReminderPatch{}
			if in.DueAt != nil {
				due, err := time.Parse(time.RFC3339, strings.TrimSpace(*in.DueAt))
				if err != nil {
					httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_due_at", "due_at must be an RFC3339 time")
					return
				}
				u := due.UTC()
				patch.DueAt = &u
			}
			if in.Status != nil {
				st := applications.ReminderStatus(strings.TrimSpace(*in.Status))
				switch st {
				case applications.ReminderPending, applications.ReminderDone, applications.ReminderCancelled:
					patch.Status = &st
				default:
					httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_status", "unknown reminder status")
					return
				}
			}
			if in.Note != nil {
				note := strings.TrimSpace(*in.Note)
				if len([]rune(note)) > 1000 {
					httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_note", "reminder note is too long")
					return
				}
				patch.Note = &note
			}
			rr, err := deps.RemindersStore.Update(ctx, rid, patch)
			if err != nil {
				trackerProblem(w, err)
				return
			}
			kind := applications.EventKindReminderSet
			if rr.Status == applications.ReminderDone {
				kind = applications.EventKindReminderDone
			}
			deps.writeEvent(ctx, kind, app, applications.ActorUser, map[string]any{"reminder_id": rr.ReminderID, "status": string(rr.Status)})
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(trackerReminderDTO{ReminderID: rr.ReminderID, DueAt: rr.DueAt, Status: string(rr.Status), Note: rr.Note, CompletedAt: rr.CompletedAt})
		case http.MethodDelete:
			if rid == "" {
				httpmw.ProblemJSON(w, http.StatusBadRequest, "reminder_id_required", "reminder_id is required")
				return
			}
			cur, err := deps.RemindersStore.Get(ctx, rid)
			if errors.Is(err, applications.ErrNotFound) || (err == nil && cur.ApplicationID != app.ApplicationID) {
				httpmw.ProblemJSON(w, http.StatusNotFound, "reminder_not_found", "reminder not found")
				return
			}
			if err != nil {
				trackerProblem(w, err)
				return
			}
			if err := deps.RemindersStore.SoftDelete(ctx, rid); err != nil {
				trackerProblem(w, err)
				return
			}
			deps.writeEvent(ctx, applications.EventKindReminderDone, app, applications.ActorUser, map[string]any{"reminder_id": rid, "dismissed": true})
			w.WriteHeader(http.StatusNoContent)
		default:
			w.Header().Set("Allow", "POST, PATCH, DELETE")
			httpmw.ProblemJSON(w, http.StatusMethodNotAllowed, "method_not_allowed", "use POST, PATCH or DELETE")
		}
	}
}
