package v1

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/pkg/applications"
	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
)

type trackerDraftDTO struct {
	DraftID       string    `json:"draft_id"`
	ApplicationID string    `json:"application_id"`
	Kind          string    `json:"kind"`
	Subject       string    `json:"subject"`
	Body          string    `json:"body"`
	Facts         []string  `json:"facts"`
	Missing       []string  `json:"missing"`
	Provenance    string    `json:"provenance,omitempty"`
	Model         string    `json:"model,omitempty"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

func toTrackerDraftDTO(d *applications.Draft) trackerDraftDTO {
	facts, missing := d.Facts, d.Missing
	if facts == nil {
		facts = []string{}
	}
	if missing == nil {
		missing = []string{}
	}
	return trackerDraftDTO{DraftID: d.DraftID, ApplicationID: d.ApplicationID, Kind: d.Kind,
		Subject: d.Subject, Body: d.Body, Facts: facts, Missing: missing,
		Provenance: d.Provenance, Model: d.Model,
		CreatedAt: d.CreatedAt, UpdatedAt: d.UpdatedAt}
}

type trackerInterviewDTO struct {
	InterviewID   string     `json:"interview_id"`
	ApplicationID string     `json:"application_id"`
	StageType     string     `json:"stage_type"`
	ScheduledAt   *time.Time `json:"scheduled_at,omitempty"`
	Timezone      string     `json:"timezone,omitempty"`
	Location      string     `json:"location,omitempty"`
	MeetingLink   string     `json:"meeting_link,omitempty"`
	Notes         string     `json:"notes,omitempty"`
	Status        string     `json:"status"`
	CreatedAt     time.Time  `json:"created_at"`
	UpdatedAt     time.Time  `json:"updated_at"`
}

func toTrackerInterviewDTO(iv *applications.Interview) trackerInterviewDTO {
	return trackerInterviewDTO{InterviewID: iv.InterviewID, ApplicationID: iv.ApplicationID,
		StageType: iv.StageType, ScheduledAt: iv.ScheduledAt, Timezone: iv.Timezone,
		Location: iv.Location, MeetingLink: iv.MeetingLink, Notes: iv.Notes, Status: iv.Status,
		CreatedAt: iv.CreatedAt, UpdatedAt: iv.UpdatedAt}
}

type trackerPrepDTO struct {
	PrepID       string                      `json:"prep_id"`
	InterviewID  string                      `json:"interview_id,omitempty"`
	Brief        applications.InterviewBrief `json:"brief"`
	UserFeedback string                      `json:"user_feedback,omitempty"`
	Status       string                      `json:"status"`
	GeneratedAt  time.Time                   `json:"generated_at"`
	UpdatedAt    time.Time                   `json:"updated_at"`
}

func toTrackerPrepDTO(p *applications.InterviewPrep) trackerPrepDTO {
	var brief applications.InterviewBrief
	if len(p.Content) > 0 {
		_ = json.Unmarshal(p.Content, &brief)
	}
	return trackerPrepDTO{PrepID: p.PrepID, InterviewID: p.InterviewID, Brief: brief,
		UserFeedback: p.UserFeedback, Status: p.Status, GeneratedAt: p.GeneratedAt, UpdatedAt: p.UpdatedAt}
}

type trackerOfferDTO struct {
	OfferID             string                      `json:"offer_id"`
	ApplicationID       string                      `json:"application_id"`
	BaseSalary          string                      `json:"base_salary"`
	Bonus               string                      `json:"bonus"`
	Equity              string                      `json:"equity"`
	Benefits            string                      `json:"benefits"`
	Location            string                      `json:"location"`
	StartDate           string                      `json:"start_date"`
	Currency            string                      `json:"currency"`
	Notes               string                      `json:"notes"`
	Guidance            *applications.OfferGuidance `json:"guidance,omitempty"`
	GuidanceGeneratedAt *time.Time                  `json:"guidance_generated_at,omitempty"`
	CreatedAt           time.Time                   `json:"created_at"`
	UpdatedAt           time.Time                   `json:"updated_at"`
}

func toTrackerOfferDTO(o *applications.Offer) trackerOfferDTO {
	dto := trackerOfferDTO{OfferID: o.OfferID, ApplicationID: o.ApplicationID,
		BaseSalary: o.BaseSalary, Bonus: o.Bonus, Equity: o.Equity, Benefits: o.Benefits,
		Location: o.Location, StartDate: o.StartDate, Currency: o.Currency, Notes: o.Notes,
		GuidanceGeneratedAt: o.GuidanceGeneratedAt, CreatedAt: o.CreatedAt, UpdatedAt: o.UpdatedAt}
	if o.GuidanceGeneratedAt != nil && len(o.Guidance) > 0 && string(o.Guidance) != "{}" {
		var g applications.OfferGuidance
		if json.Unmarshal(o.Guidance, &g) == nil {
			dto.Guidance = &g
		}
	}
	return dto
}

func decodeOptionalJSON(r *http.Request, limit int64, dst any) error {
	if r.Body == nil {
		return nil
	}
	err := json.NewDecoder(io.LimitReader(r.Body, limit)).Decode(dst)
	if errors.Is(err, io.EOF) {
		return nil
	}
	return err
}

func parseOptionalRFC3339(raw *string) (*time.Time, bool, error) {
	if raw == nil {
		return nil, false, nil
	}
	s := strings.TrimSpace(*raw)
	if s == "" {
		return nil, true, nil
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return nil, true, errors.New("must be an RFC3339 time")
	}
	u := t.UTC()
	return &u, true, nil
}

func validHTTPURL(raw string) bool {
	if raw == "" {
		return true
	}
	u, err := url.Parse(raw)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

func trackerStageOf(app *applications.Application) applications.SeekerStage {
	return applications.CanonicalTrackerStage(app.SeekerStage, app.Status)
}

// TrackerReminderSettingsHandler serves GET/PATCH /me/applications/reminder-settings.
// Both opt-ins default off. Enabling follow-up suggestions schedules one
// suggested reminder (applied date + delay, default 7 days) for each
// confirmed active application that has no pending follow-up reminder.
func TrackerReminderSettingsHandler(deps *TrackerDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if deps == nil || deps.Store == nil || deps.RemindersStore == nil {
			httpmw.ProblemJSON(w, http.StatusServiceUnavailable, "unavailable", "application reminders unavailable")
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodPatch {
			w.Header().Set("Allow", "GET, PATCH")
			httpmw.ProblemJSON(w, http.StatusMethodNotAllowed, "method_not_allowed", "use GET or PATCH")
			return
		}
		ctx := r.Context()
		candidateID := httpmw.CandidateFromContext(ctx)
		settings, err := deps.RemindersStore.GetSettings(ctx, candidateID)
		if err != nil {
			trackerProblem(w, err)
			return
		}
		resp := struct {
			FollowupOptIn     bool       `json:"followup_opt_in"`
			InterviewOptIn    bool       `json:"interview_opt_in"`
			DeadlineOptIn     bool       `json:"deadline_opt_in"`
			FollowupDelayDays int        `json:"followup_delay_days"`
			UpdatedAt         *time.Time `json:"updated_at,omitempty"`
			ScheduledCount    int        `json:"scheduled_count"`
			CancelledCount    int        `json:"cancelled_count"`
		}{}
		if r.Method == http.MethodGet {
			resp.FollowupOptIn = settings.FollowupOptIn
			resp.InterviewOptIn = settings.InterviewOptIn
			resp.DeadlineOptIn = settings.DeadlineOptIn
			resp.FollowupDelayDays = settings.FollowupDelayDays
			if !settings.UpdatedAt.IsZero() && settings.CreatedAt != settings.UpdatedAt {
				t := settings.UpdatedAt
				resp.UpdatedAt = &t
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(resp)
			return
		}
		var in struct {
			FollowupOptIn     *bool `json:"followup_opt_in"`
			InterviewOptIn    *bool `json:"interview_opt_in"`
			DeadlineOptIn     *bool `json:"deadline_opt_in"`
			FollowupDelayDays *int  `json:"followup_delay_days"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 4*1024)).Decode(&in); err != nil {
			httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_json", "request body is not valid JSON")
			return
		}
		wasFollowup := settings.FollowupOptIn
		wasDeadline := settings.DeadlineOptIn
		if in.FollowupOptIn != nil {
			settings.FollowupOptIn = *in.FollowupOptIn
		}
		if in.InterviewOptIn != nil {
			settings.InterviewOptIn = *in.InterviewOptIn
		}
		if in.DeadlineOptIn != nil {
			settings.DeadlineOptIn = *in.DeadlineOptIn
		}
		if in.FollowupDelayDays != nil {
			if *in.FollowupDelayDays < 1 || *in.FollowupDelayDays > 90 {
				httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_followup_delay", "followup_delay_days must be between 1 and 90")
				return
			}
			settings.FollowupDelayDays = *in.FollowupDelayDays
		}
		updated, err := deps.RemindersStore.UpsertSettings(ctx, *settings)
		if err != nil {
			trackerProblem(w, err)
			return
		}
		now := deps.now()
		apps, appsErr := deps.Store.ListTrackerByCandidate(ctx, candidateID)
		if appsErr == nil && deps.RemindersStore != nil {
			if updated.DeadlineOptIn && !wasDeadline {
				for i := range apps {
					app := &apps[i]
					if app.Source != string(applications.SourceExternal) {
						continue
					}
					deadline := deps.deadlineForApplication(ctx, app)
					if deadline == nil {
						continue
					}
					rr, created, cErr := deps.RemindersStore.EnsureDeadlineReminder(ctx, app.ApplicationID, *deadline, now)
					if cErr == nil && created {
						resp.ScheduledCount++
						deps.writeEvent(ctx, applications.EventKindReminderSet, app, applications.ActorSystem, map[string]any{
							"reminder_id": rr.ReminderID, "due_at": rr.DueAt,
							"kind": string(applications.ReminderKindDeadline), "scheduled": true,
						})
					}
				}
			} else if !updated.DeadlineOptIn && wasDeadline {
				for i := range apps {
					app := &apps[i]
					if n, cErr := deps.RemindersStore.CancelPendingByKind(ctx, app.ApplicationID,
						applications.ReminderKindDeadline, "opted_out"); cErr == nil && n > 0 {
						resp.CancelledCount += n
						deps.writeEvent(ctx, applications.EventKindReminderCancelled, app, applications.ActorUser, map[string]any{
							"count": n, "reason": "opted_out", "kind": string(applications.ReminderKindDeadline),
						})
					}
				}
			}
			if updated.FollowupOptIn {
				// Only schedule suggestions when opt-in was turned on now (or
				// delay changed while on), never on every unrelated patch.
				if !wasFollowup || in.FollowupDelayDays != nil {
					for i := range apps {
						app := &apps[i]
						if !trackerAppConfirmed(app) {
							continue
						}
						stage := trackerStageOf(app)
						if stage != applications.SeekerApplied && stage != applications.SeekerInReview {
							continue
						}
						exists, hErr := deps.RemindersStore.HasPendingFollowup(ctx, app.ApplicationID)
						if hErr != nil || exists {
							continue
						}
						applied := app.AppliedAt()
						due := now.AddDate(0, 0, updated.FollowupDelayDays)
						if applied != nil && !applied.IsZero() {
							due = applied.AddDate(0, 0, updated.FollowupDelayDays)
						}
						if !due.After(now) {
							due = now.Add(24 * time.Hour)
						}
						rr, cErr := deps.RemindersStore.Create(ctx, applications.Reminder{
							ReminderID: deps.newID(), ApplicationID: app.ApplicationID, DueAt: due,
							Status: applications.ReminderPending, Kind: applications.ReminderKindFollowup,
							Note: "Follow up on your application", OptInSource: "candidate_opt_in",
						})
						if cErr == nil {
							resp.ScheduledCount++
							deps.writeEvent(ctx, applications.EventKindReminderSet, app, applications.ActorSystem, map[string]any{
								"reminder_id": rr.ReminderID, "due_at": rr.DueAt, "kind": "followup", "suggested": true,
							})
						}
					}
				}
			} else if wasFollowup {
				for i := range apps {
					app := &apps[i]
					if n, cErr := deps.RemindersStore.CancelPendingFollowups(ctx, app.ApplicationID, "opted_out"); cErr == nil && n > 0 {
						resp.CancelledCount += n
						deps.writeEvent(ctx, applications.EventKindReminderCancelled, app, applications.ActorUser, map[string]any{
							"count": n, "reason": "opted_out",
						})
					}
				}
			}
		}
		resp.FollowupOptIn = updated.FollowupOptIn
		resp.InterviewOptIn = updated.InterviewOptIn
		resp.DeadlineOptIn = updated.DeadlineOptIn
		resp.FollowupDelayDays = updated.FollowupDelayDays
		if !updated.UpdatedAt.IsZero() {
			t := updated.UpdatedAt
			resp.UpdatedAt = &t
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	}
}

// TrackerReminderHandler serves POST/PATCH/DELETE on
// /me/applications/{id}/reminders[/{rid}]. PATCH accepts an action:
// snooze (optional due_at, default 3 days), done, already_followed_up,
// mark_response, dismiss or cancel.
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
				DueAt       string `json:"due_at"`
				Note        string `json:"note"`
				Kind        string `json:"kind"`
				InterviewID string `json:"interview_id"`
				OptInSource string `json:"opt_in_source"`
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
			kind := applications.ReminderKind(strings.TrimSpace(in.Kind))
			if kind == "" {
				kind = applications.ReminderKindFollowup
			}
			if kind != applications.ReminderKindFollowup && kind != applications.ReminderKindInterview {
				httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_kind", "reminder kind must be followup or interview")
				return
			}
			interviewID := strings.TrimSpace(in.InterviewID)
			if kind == applications.ReminderKindInterview {
				if interviewID == "" || deps.InterviewsStore == nil {
					httpmw.ProblemJSON(w, http.StatusBadRequest, "interview_id_required", "interview reminders require an interview_id")
					return
				}
				iv, ivErr := deps.InterviewsStore.Get(ctx, interviewID)
				if errors.Is(ivErr, applications.ErrNotFound) || (ivErr == nil && iv.ApplicationID != app.ApplicationID) {
					httpmw.ProblemJSON(w, http.StatusNotFound, "interview_not_found", "interview not found")
					return
				}
				if ivErr != nil {
					trackerProblem(w, ivErr)
					return
				}
				if iv.Status == "cancelled" {
					httpmw.ProblemJSON(w, http.StatusConflict, "interview_cancelled", "cannot schedule reminders for a cancelled interview")
					return
				}
				n, cErr := deps.RemindersStore.CountActiveInterviewReminders(ctx, interviewID)
				if cErr != nil {
					trackerProblem(w, cErr)
					return
				}
				if n >= applications.MaxInterviewReminders {
					httpmw.ProblemJSON(w, http.StatusConflict, "interview_reminder_limit",
						fmt.Sprintf("An interview can have at most %d active reminders.", applications.MaxInterviewReminders))
					return
				}
			} else {
				interviewID = ""
			}
			optIn := strings.TrimSpace(in.OptInSource)
			if optIn == "" {
				optIn = "candidate"
			}
			rr, err := deps.RemindersStore.Create(ctx, applications.Reminder{
				ReminderID: deps.newID(), ApplicationID: app.ApplicationID, DueAt: due.UTC(),
				Status: applications.ReminderPending, Kind: kind, InterviewID: interviewID,
				Note: note, OptInSource: optIn,
			})
			if err != nil {
				trackerProblem(w, err)
				return
			}
			deps.writeEvent(ctx, applications.EventKindReminderSet, app, applications.ActorUser, map[string]any{
				"reminder_id": rr.ReminderID, "due_at": rr.DueAt, "kind": string(kind), "interview_id": interviewID,
			})
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(toTrackerReminderDTO(rr))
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
				Action string  `json:"action"`
			}
			if err := json.NewDecoder(io.LimitReader(r.Body, 8*1024)).Decode(&in); err != nil {
				httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_json", "request body is not valid JSON")
				return
			}
			now := deps.now()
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
			if in.Note != nil {
				note := strings.TrimSpace(*in.Note)
				if len([]rune(note)) > 1000 {
					httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_note", "reminder note is too long")
					return
				}
				patch.Note = &note
			}
			action := strings.ToLower(strings.TrimSpace(in.Action))
			kind := applications.EventKindReminderSet
			data := map[string]any{"reminder_id": cur.ReminderID}
			markResponse := false
			switch action {
			case "":
				if in.Status != nil {
					st := applications.ReminderStatus(strings.TrimSpace(*in.Status))
					switch st {
					case applications.ReminderPending, applications.ReminderDone, applications.ReminderCancelled, applications.ReminderDismissed:
						patch.Status = &st
					default:
						httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_status", "unknown reminder status")
						return
					}
					switch st {
					case applications.ReminderDone:
						kind = applications.EventKindReminderDone
					case applications.ReminderDismissed:
						reason := "dismissed"
						patch.StopReason = &reason
						kind = applications.EventKindReminderDismissed
					}
				}
			case "snooze":
				due := now.Add(72 * time.Hour)
				if patch.DueAt != nil {
					due = *patch.DueAt
				}
				if !due.After(now) {
					httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_due_at", "snooze due_at must be in the future")
					return
				}
				status := applications.ReminderPending
				clear := ""
				patch.Status, patch.DueAt, patch.SnoozedUntil, patch.StopReason = &status, &due, &due, &clear
				kind = applications.EventKindReminderSnoozed
				data["due_at"] = due
			case "done", "mark_done", "already_followed_up":
				status := applications.ReminderDone
				patch.Status = &status
				if action == "already_followed_up" {
					reason := "already_followed_up"
					patch.StopReason = &reason
					kind = applications.EventKindReminderActioned
					data["action"] = "already_followed_up"
				} else {
					kind = applications.EventKindReminderDone
				}
			case "mark_response", "response_received":
				status := applications.ReminderDone
				reason := "response_received"
				patch.Status, patch.StopReason = &status, &reason
				kind = applications.EventKindReminderActioned
				data["action"] = "response_received"
				markResponse = true
			case "dismiss":
				status := applications.ReminderDismissed
				reason := "dismissed"
				patch.Status, patch.StopReason = &status, &reason
				kind = applications.EventKindReminderDismissed
			case "cancel":
				status := applications.ReminderCancelled
				reason := "candidate_cancelled"
				patch.Status, patch.StopReason = &status, &reason
				kind = applications.EventKindReminderCancelled
			default:
				httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_action", "unknown reminder action")
				return
			}
			rr, err := deps.RemindersStore.Update(ctx, rid, patch)
			if err != nil {
				trackerProblem(w, err)
				return
			}
			deps.writeEvent(ctx, kind, app, applications.ActorUser, data)
			if markResponse {
				if n, cErr := deps.RemindersStore.CancelPendingFollowups(ctx, app.ApplicationID, "response_received"); cErr == nil && n > 0 {
					deps.writeEvent(ctx, applications.EventKindReminderCancelled, app, applications.ActorUser, map[string]any{
						"count": n, "reason": "response_received",
					})
				}
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(toTrackerReminderDTO(rr))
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
			deps.writeEvent(ctx, applications.EventKindReminderDismissed, app, applications.ActorUser, map[string]any{"reminder_id": rid, "dismissed": true})
			w.WriteHeader(http.StatusNoContent)
		default:
			w.Header().Set("Allow", "POST, PATCH, DELETE")
			httpmw.ProblemJSON(w, http.StatusMethodNotAllowed, "method_not_allowed", "use POST, PATCH or DELETE")
		}
	}
}

// TrackerDraftHandler serves POST /me/applications/{id}/follow-up-draft
// (generate a grounded follow-up draft on explicit request) and
// PATCH /me/applications/{id}/drafts/{draft_id} (persist the candidate's edits).
func TrackerDraftHandler(deps *TrackerDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if deps == nil || deps.Store == nil || deps.DraftsStore == nil {
			httpmw.ProblemJSON(w, http.StatusServiceUnavailable, "unavailable", "application drafts unavailable")
			return
		}
		ctx := r.Context()
		candidateID := httpmw.CandidateFromContext(ctx)
		appID := strings.TrimSpace(r.PathValue("id"))
		app, ok := loadOwnTrackerApp(w, deps, ctx, candidateID, appID)
		if !ok {
			return
		}
		draftID := strings.TrimSpace(r.PathValue("draft_id"))
		switch r.Method {
		case http.MethodPost:
			if draftID != "" {
				httpmw.ProblemJSON(w, http.StatusMethodNotAllowed, "method_not_allowed", "use PATCH to edit a draft")
				return
			}
			if !trackerAppConfirmed(app) {
				trackerProblem(w, applications.ErrSubmissionNotConfirmed)
				return
			}
			var in struct {
				Context string `json:"context"`
			}
			if err := decodeOptionalJSON(r, 8*1024, &in); err != nil {
				httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_json", "request body is not valid JSON")
				return
			}
			extra := strings.TrimSpace(in.Context)
			if len([]rune(extra)) > 1000 {
				httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_context", "context is too long")
				return
			}
			fallback := applications.FollowupInput{
				JobTitle: app.JobTitle, Employer: app.EmployerName, AppliedAt: app.AppliedAt(),
				JobSource: app.JobSource, Stage: string(trackerStageOf(app)), Context: extra,
			}
			followupCtx := deps.followupContextFor(ctx, app, extra)
			generated, genErr := applications.GenerateFollowupDraftWithLLM(ctx, deps.FollowupLLM, deps.FollowupModel, followupCtx, fallback)
			if genErr != nil {
				util.Log(ctx).WithError(genErr).WithField("application_id", app.ApplicationID).
					WithField("candidate_id", app.CandidateID).
					Warn("me/applications: follow-up llm draft unavailable; using deterministic grounded draft")
			}
			d, err := deps.DraftsStore.Create(ctx, applications.Draft{
				DraftID: deps.newID(), ApplicationID: app.ApplicationID, Kind: "followup",
				Subject: generated.Subject, Body: generated.Body, Facts: generated.Facts, Missing: generated.Missing,
				Provenance: generated.Provenance, Model: generated.Model,
			})
			if err != nil {
				trackerProblem(w, err)
				return
			}
			deps.writeEvent(ctx, applications.EventKindDraftGenerated, app, applications.ActorUser, map[string]any{
				"draft_id": d.DraftID, "kind": d.Kind, "provenance": d.Provenance, "model": d.Model,
			})
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(toTrackerDraftDTO(d))
		case http.MethodPatch:
			if draftID == "" {
				httpmw.ProblemJSON(w, http.StatusBadRequest, "draft_id_required", "draft_id is required")
				return
			}
			cur, err := deps.DraftsStore.Get(ctx, draftID)
			if errors.Is(err, applications.ErrNotFound) || (err == nil && cur.ApplicationID != app.ApplicationID) {
				httpmw.ProblemJSON(w, http.StatusNotFound, "draft_not_found", "draft not found")
				return
			}
			if err != nil {
				trackerProblem(w, err)
				return
			}
			var in struct {
				Subject *string `json:"subject"`
				Body    *string `json:"body"`
			}
			if err := json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&in); err != nil {
				httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_json", "request body is not valid JSON")
				return
			}
			if in.Subject != nil {
				v := strings.TrimSpace(*in.Subject)
				if len([]rune(v)) > 300 {
					httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_subject", "subject is too long")
					return
				}
				in.Subject = &v
			}
			if in.Body != nil {
				v := *in.Body
				if len([]rune(v)) > 10000 {
					httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_body", "draft body is too long")
					return
				}
				in.Body = &v
			}
			d, err := deps.DraftsStore.Update(ctx, draftID, in.Subject, in.Body)
			if err != nil {
				trackerProblem(w, err)
				return
			}
			deps.writeEvent(ctx, applications.EventKindDraftEdited, app, applications.ActorUser, map[string]any{
				"draft_id": d.DraftID, "kind": d.Kind,
			})
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(toTrackerDraftDTO(d))
		default:
			w.Header().Set("Allow", "POST, PATCH")
			httpmw.ProblemJSON(w, http.StatusMethodNotAllowed, "method_not_allowed", "use POST or PATCH")
		}
	}
}

type trackerInterviewResponse struct {
	Interview          trackerInterviewDTO  `json:"interview"`
	Reminders          []trackerReminderDTO `json:"reminders"`
	RemindersScheduled int                  `json:"reminders_scheduled"`
	RemindersSkipped   string               `json:"reminders_skipped,omitempty"`
}

type interviewRequest struct {
	StageType            *string `json:"stage_type"`
	ScheduledAt          *string `json:"scheduled_at"`
	Timezone             *string `json:"timezone"`
	Location             *string `json:"location"`
	MeetingLink          *string `json:"meeting_link"`
	Notes                *string `json:"notes"`
	Status               *string `json:"status"`
	ReminderOffsetsHours *[]int  `json:"reminder_offsets_hours"`
}

func normalizeOffsets(in []int) ([]int, error) {
	if len(in) > applications.MaxInterviewReminders {
		return nil, fmt.Errorf("at most %d interview reminders are allowed", applications.MaxInterviewReminders)
	}
	seen := map[int]bool{}
	out := make([]int, 0, len(in))
	for _, h := range in {
		if h < 1 || h > 24*14 {
			return nil, errors.New("reminder_offsets_hours must be between 1 and 336 hours")
		}
		if seen[h] {
			continue
		}
		seen[h] = true
		out = append(out, h)
	}
	sort.Sort(sort.Reverse(sort.IntSlice(out)))
	return out, nil
}

// TrackerInterviewHandler serves GET/POST /me/applications/{id}/interviews
// and PATCH /me/applications/{id}/interviews/{iid}. It captures interview
// date/time/timezone/location/link and schedules up to two timezone-aware
// reminders per interview when the candidate opted in.
func TrackerInterviewHandler(deps *TrackerDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if deps == nil || deps.Store == nil || deps.InterviewsStore == nil {
			httpmw.ProblemJSON(w, http.StatusServiceUnavailable, "unavailable", "application interviews unavailable")
			return
		}
		ctx := r.Context()
		candidateID := httpmw.CandidateFromContext(ctx)
		appID := strings.TrimSpace(r.PathValue("id"))
		app, ok := loadOwnTrackerApp(w, deps, ctx, candidateID, appID)
		if !ok {
			return
		}
		iid := strings.TrimSpace(r.PathValue("iid"))
		switch r.Method {
		case http.MethodGet:
			if iid != "" {
				iv, err := deps.InterviewsStore.Get(ctx, iid)
				if errors.Is(err, applications.ErrNotFound) || (err == nil && iv.ApplicationID != app.ApplicationID) {
					httpmw.ProblemJSON(w, http.StatusNotFound, "interview_not_found", "interview not found")
					return
				}
				if err != nil {
					trackerProblem(w, err)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(toTrackerInterviewDTO(iv))
				return
			}
			rows, err := deps.InterviewsStore.ListByApplication(ctx, app.ApplicationID)
			if err != nil {
				trackerProblem(w, err)
				return
			}
			items := make([]trackerInterviewDTO, 0, len(rows))
			for i := range rows {
				items = append(items, toTrackerInterviewDTO(&rows[i]))
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(struct {
				Items []trackerInterviewDTO `json:"items"`
			}{Items: items})
		case http.MethodPost, http.MethodPatch:
			if (r.Method == http.MethodPost && iid != "") || (r.Method == http.MethodPatch && iid == "") {
				httpmw.ProblemJSON(w, http.StatusMethodNotAllowed, "method_not_allowed", "use POST on the collection or PATCH on one interview")
				return
			}
			if !trackerAppConfirmed(app) {
				trackerProblem(w, applications.ErrSubmissionNotConfirmed)
				return
			}
			var in interviewRequest
			if err := decodeOptionalJSON(r, 16*1024, &in); err != nil {
				httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_json", "request body is not valid JSON")
				return
			}
			var cur applications.Interview
			var oldScheduled *time.Time
			if r.Method == http.MethodPatch {
				existing, err := deps.InterviewsStore.Get(ctx, iid)
				if errors.Is(err, applications.ErrNotFound) || (err == nil && existing.ApplicationID != app.ApplicationID) {
					httpmw.ProblemJSON(w, http.StatusNotFound, "interview_not_found", "interview not found")
					return
				}
				if err != nil {
					trackerProblem(w, err)
					return
				}
				cur = *existing
				oldScheduled = existing.ScheduledAt
			} else {
				cur = applications.Interview{InterviewID: deps.newID(), ApplicationID: app.ApplicationID, StageType: "other", Status: "scheduled"}
			}
			if in.StageType != nil {
				st := strings.TrimSpace(*in.StageType)
				switch st {
				case "screening", "technical", "final", "other", "":
					if st == "" {
						st = "other"
					}
					cur.StageType = st
				default:
					httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_stage_type", "stage_type must be screening, technical, final or other")
					return
				}
			}
			if cur.StageType == "" {
				cur.StageType = "other"
			}
			if in.ScheduledAt != nil {
				t, set, err := parseOptionalRFC3339(in.ScheduledAt)
				if err != nil {
					httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_scheduled_at", "scheduled_at must be an RFC3339 time")
					return
				}
				if set {
					cur.ScheduledAt = t
				}
			}
			if in.Timezone != nil {
				tz := strings.TrimSpace(*in.Timezone)
				if tz != "" {
					if _, err := time.LoadLocation(tz); err != nil {
						httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_timezone", "timezone must be an IANA timezone such as Africa/Nairobi or UTC")
						return
					}
				}
				if len(tz) > 64 {
					httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_timezone", "timezone is too long")
					return
				}
				cur.Timezone = tz
			}
			if in.Location != nil {
				v := strings.TrimSpace(*in.Location)
				if len([]rune(v)) > 300 {
					httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_location", "location is too long")
					return
				}
				cur.Location = v
			}
			if in.MeetingLink != nil {
				v := strings.TrimSpace(*in.MeetingLink)
				if len(v) > 1000 {
					httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_meeting_link", "meeting_link is too long")
					return
				}
				if !validHTTPURL(v) {
					httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_meeting_link", "meeting_link must be an http(s) URL")
					return
				}
				cur.MeetingLink = v
			}
			if in.Notes != nil {
				v := strings.TrimSpace(*in.Notes)
				if len([]rune(v)) > 2000 {
					httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_notes", "notes are too long")
					return
				}
				cur.Notes = v
			}
			if in.Status != nil {
				st := strings.TrimSpace(*in.Status)
				switch st {
				case "scheduled", "completed", "cancelled":
					cur.Status = st
				default:
					httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_status", "status must be scheduled, completed or cancelled")
					return
				}
			}
			if cur.Status == "" {
				cur.Status = "scheduled"
			}
			var offsets []int
			offsetsProvided := in.ReminderOffsetsHours != nil
			if offsetsProvided {
				norm, err := normalizeOffsets(*in.ReminderOffsetsHours)
				if err != nil {
					httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_reminder_offsets", err.Error())
					return
				}
				offsets = norm
			}
			var saved *applications.Interview
			var err error
			if r.Method == http.MethodPost {
				saved, err = deps.InterviewsStore.Create(ctx, cur)
			} else {
				saved, err = deps.InterviewsStore.Update(ctx, cur)
			}
			if err != nil {
				trackerProblem(w, err)
				return
			}
			resp := trackerInterviewResponse{Interview: toTrackerInterviewDTO(saved), Reminders: []trackerReminderDTO{}}
			deps.writeEvent(ctx, applications.EventKindInterviewRecorded, app, applications.ActorUser, map[string]any{
				"interview_id": saved.InterviewID, "status": saved.Status, "stage_type": saved.StageType,
				"scheduled_at": saved.ScheduledAt, "timezone": saved.Timezone,
			})
			if saved.Status == "scheduled" {
				deps.recordOutcome(ctx, app, applications.OutcomeEventInterview, applications.OutcomeInterview,
					applications.VerificationCandidateReported, applications.ActorUser, deps.now(),
					"interview:"+saved.InterviewID, map[string]any{"interview_id": saved.InterviewID, "stage_type": saved.StageType})
			}
			// Reminder stop rules: cancelled/completed interview stops pending reminders.
			if saved.Status == "cancelled" || saved.Status == "completed" {
				if deps.RemindersStore != nil {
					n, cErr := deps.RemindersStore.CancelPendingInterviewReminders(ctx, saved.InterviewID, "interview_"+saved.Status)
					if cErr == nil && n > 0 {
						resp.RemindersScheduled = 0
						deps.writeEvent(ctx, applications.EventKindReminderCancelled, app, applications.ActorUser, map[string]any{
							"count": n, "reason": "interview_" + saved.Status, "interview_id": saved.InterviewID,
						})
					}
				}
			} else if deps.RemindersStore != nil {
				// Rescheduling without explicit offsets shifts existing reminders.
				if r.Method == http.MethodPatch && !offsetsProvided && oldScheduled != nil && saved.ScheduledAt != nil && !oldScheduled.Equal(*saved.ScheduledAt) {
					delta := saved.ScheduledAt.Sub(*oldScheduled)
					active, lErr := deps.RemindersStore.ListActiveByApplication(ctx, app.ApplicationID)
					if lErr == nil {
						for i := range active {
							r0 := active[i]
							if r0.Kind != applications.ReminderKindInterview || r0.InterviewID != saved.InterviewID || r0.Status != applications.ReminderPending {
								continue
							}
							newDue := r0.DueAt.Add(delta)
							p := applications.ReminderPatch{DueAt: &newDue}
							if !newDue.After(deps.now()) {
								st := applications.ReminderCancelled
								reason := "interview_rescheduled"
								p.Status, p.StopReason = &st, &reason
							}
							_, _ = deps.RemindersStore.Update(ctx, r0.ReminderID, p)
						}
					}
				}
				if offsetsProvided || r.Method == http.MethodPost {
					replace := r.Method == http.MethodPatch && offsetsProvided
					created, skipped, sErr := schedInterviewReminders(ctx, deps, app, saved, offsets, replace)
					if sErr != nil {
						trackerProblem(w, sErr)
						return
					}
					resp.RemindersScheduled = len(created)
					resp.RemindersSkipped = skipped
				} else if saved.ScheduledAt == nil && oldScheduled != nil {
					_, _ = deps.RemindersStore.CancelPendingInterviewReminders(ctx, saved.InterviewID, "interview_rescheduled")
				}
			}
			if rows, lErr := deps.RemindersStore.ListActiveByApplication(ctx, app.ApplicationID); lErr == nil {
				for i := range rows {
					if rows[i].Kind == applications.ReminderKindInterview && rows[i].InterviewID == saved.InterviewID {
						resp.Reminders = append(resp.Reminders, toTrackerReminderDTO(&rows[i]))
					}
				}
			}
			w.Header().Set("Content-Type", "application/json")
			if r.Method == http.MethodPost {
				w.WriteHeader(http.StatusCreated)
			}
			_ = json.NewEncoder(w).Encode(resp)
		default:
			w.Header().Set("Allow", "GET, POST, PATCH")
			httpmw.ProblemJSON(w, http.StatusMethodNotAllowed, "method_not_allowed", "use GET, POST or PATCH")
		}
	}
}

// schedInterviewReminders creates up to two timezone-aware reminders before
// an interview if the candidate opted into interview reminders. When replace
// is true, existing pending reminders for the interview are cancelled first.
func schedInterviewReminders(ctx context.Context, deps *TrackerDeps, app *applications.Application, iv *applications.Interview, offsets []int, replace bool) ([]applications.Reminder, string, error) {
	if replace {
		if _, err := deps.RemindersStore.CancelPendingInterviewReminders(ctx, iv.InterviewID, "interview_rescheduled"); err != nil {
			return nil, "", err
		}
	}
	if len(offsets) == 0 || iv.ScheduledAt == nil || iv.ScheduledAt.IsZero() {
		return nil, "", nil
	}
	settings, err := deps.RemindersStore.GetSettings(ctx, app.CandidateID)
	if err != nil {
		return nil, "", err
	}
	if !settings.InterviewOptIn {
		return nil, "interview_reminders_opted_out", nil
	}
	now := deps.now()
	existing, err := deps.RemindersStore.CountActiveInterviewReminders(ctx, iv.InterviewID)
	if err != nil {
		return nil, "", err
	}
	created := make([]applications.Reminder, 0, len(offsets))
	for _, h := range offsets {
		if existing >= applications.MaxInterviewReminders {
			break
		}
		due := iv.ScheduledAt.Add(-time.Duration(h) * time.Hour)
		if !due.After(now) {
			continue
		}
		rr, cErr := deps.RemindersStore.Create(ctx, applications.Reminder{
			ReminderID: deps.newID(), ApplicationID: app.ApplicationID, DueAt: due,
			Status: applications.ReminderPending, Kind: applications.ReminderKindInterview,
			InterviewID: iv.InterviewID, Note: fmt.Sprintf("%dh before interview", h),
			OptInSource: "candidate_interview",
		})
		if cErr != nil {
			return created, "", cErr
		}
		existing++
		created = append(created, *rr)
		deps.writeEvent(ctx, applications.EventKindReminderSet, app, applications.ActorUser, map[string]any{
			"reminder_id": rr.ReminderID, "due_at": rr.DueAt, "kind": "interview",
			"interview_id": iv.InterviewID, "offset_hours": h,
		})
	}
	return created, "", nil
}

// TrackerInterviewPrepHandler serves POST /me/applications/{id}/interview-prep
// (explicit "Prepare for interview") and PATCH .../interview-prep/{prep_id}
// for helpfulness feedback / closing. Prep is never generated otherwise.
func TrackerInterviewPrepHandler(deps *TrackerDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if deps == nil || deps.Store == nil || deps.PrepsStore == nil {
			httpmw.ProblemJSON(w, http.StatusServiceUnavailable, "unavailable", "interview prep unavailable")
			return
		}
		ctx := r.Context()
		candidateID := httpmw.CandidateFromContext(ctx)
		appID := strings.TrimSpace(r.PathValue("id"))
		app, ok := loadOwnTrackerApp(w, deps, ctx, candidateID, appID)
		if !ok {
			return
		}
		prepID := strings.TrimSpace(r.PathValue("prep_id"))
		switch r.Method {
		case http.MethodPost:
			if prepID != "" {
				httpmw.ProblemJSON(w, http.StatusMethodNotAllowed, "method_not_allowed", "use PATCH to update prep feedback")
				return
			}
			if !trackerAppConfirmed(app) {
				trackerProblem(w, applications.ErrSubmissionNotConfirmed)
				return
			}
			var in struct {
				InterviewID string `json:"interview_id"`
			}
			if err := decodeOptionalJSON(r, 4*1024, &in); err != nil {
				httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_json", "request body is not valid JSON")
				return
			}
			var iv *applications.Interview
			interviewID := strings.TrimSpace(in.InterviewID)
			if interviewID != "" && deps.InterviewsStore != nil {
				got, err := deps.InterviewsStore.Get(ctx, interviewID)
				if errors.Is(err, applications.ErrNotFound) || (err == nil && got.ApplicationID != app.ApplicationID) {
					httpmw.ProblemJSON(w, http.StatusNotFound, "interview_not_found", "interview not found")
					return
				}
				if err != nil {
					trackerProblem(w, err)
					return
				}
				iv = got
			} else if deps.InterviewsStore != nil {
				if rows, err := deps.InterviewsStore.ListByApplication(ctx, app.ApplicationID); err == nil {
					for i := range rows {
						if rows[i].Status != "cancelled" {
							iv = &rows[i]
							break
						}
					}
				}
			}
			job, err := deps.Store.JobContext(ctx, app.OpportunityID)
			if err != nil {
				util.Log(ctx).WithError(err).WithField("application_id", app.ApplicationID).Error("me/applications: load job context failed")
				httpmw.ProblemJSON(w, http.StatusBadGateway, "context_failed", "could not load the job details for your brief")
				return
			}
			if job == nil {
				job = &applications.JobContext{}
			}
			if job.Title == "" {
				job.Title = app.JobTitle
			}
			if job.Employer == "" {
				job.Employer = app.EmployerName
			}
			if job.URL == "" {
				job.URL = app.JobURL
			}
			if job.Source == "" {
				job.Source = app.JobSource
			}
			cand, err := deps.Store.CandidateContext(ctx, app.CandidateID)
			if err != nil {
				util.Log(ctx).WithError(err).WithField("candidate_id", app.CandidateID).Error("me/applications: load candidate context failed")
				httpmw.ProblemJSON(w, http.StatusBadGateway, "context_failed", "could not load your profile details for the brief")
				return
			}
			var ivCtx *applications.InterviewContext
			storedInterviewID := ""
			if iv != nil {
				storedInterviewID = iv.InterviewID
				ivCtx = &applications.InterviewContext{
					InterviewID: iv.InterviewID, StageType: iv.StageType, Timezone: iv.Timezone,
					Location: iv.Location, MeetingLink: iv.MeetingLink, Notes: iv.Notes, ScheduledAt: iv.ScheduledAt,
				}
			}
			brief := applications.GenerateInterviewBrief(applications.InterviewBriefInput{
				Application: *app, Job: job, Candidate: cand, Interview: ivCtx, Now: deps.now(),
			})
			content, err := json.Marshal(brief)
			if err != nil {
				trackerProblem(w, err)
				return
			}
			saved, err := deps.PrepsStore.Upsert(ctx, applications.InterviewPrep{
				PrepID: deps.newID(), ApplicationID: app.ApplicationID, InterviewID: storedInterviewID,
				Content: content, Status: "active", GeneratedAt: deps.now(),
			})
			if err != nil {
				trackerProblem(w, err)
				return
			}
			deps.writeEvent(ctx, applications.EventKindInterviewPrepMade, app, applications.ActorUser, map[string]any{
				"prep_id": saved.PrepID, "interview_id": storedInterviewID,
			})
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(toTrackerPrepDTO(saved))
		case http.MethodPatch:
			if prepID == "" {
				httpmw.ProblemJSON(w, http.StatusBadRequest, "prep_id_required", "prep_id is required")
				return
			}
			cur, err := deps.PrepsStore.Get(ctx, prepID)
			if errors.Is(err, applications.ErrNotFound) || (err == nil && cur.ApplicationID != app.ApplicationID) {
				httpmw.ProblemJSON(w, http.StatusNotFound, "prep_not_found", "interview prep not found")
				return
			}
			if err != nil {
				trackerProblem(w, err)
				return
			}
			var in struct {
				UserFeedback *string `json:"user_feedback"`
				Status       *string `json:"status"`
			}
			if err := json.NewDecoder(io.LimitReader(r.Body, 4*1024)).Decode(&in); err != nil {
				httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_json", "request body is not valid JSON")
				return
			}
			if in.UserFeedback != nil {
				fb := strings.TrimSpace(*in.UserFeedback)
				if fb != "" && fb != "helpful" && fb != "not_helpful" {
					httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_user_feedback", "user_feedback must be helpful or not_helpful")
					return
				}
				in.UserFeedback = &fb
			}
			if in.Status != nil {
				st := strings.TrimSpace(*in.Status)
				if st != "active" && st != "closed" {
					httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_status", "status must be active or closed")
					return
				}
				in.Status = &st
			}
			updated, err := deps.PrepsStore.UpdateFeedback(ctx, prepID, in.UserFeedback, in.Status)
			if err != nil {
				trackerProblem(w, err)
				return
			}
			deps.writeEvent(ctx, applications.EventKindInterviewPrepEdited, app, applications.ActorUser, map[string]any{
				"prep_id": updated.PrepID, "user_feedback": updated.UserFeedback, "status": updated.Status,
			})
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(toTrackerPrepDTO(updated))
		default:
			w.Header().Set("Allow", "POST, PATCH")
			httpmw.ProblemJSON(w, http.StatusMethodNotAllowed, "method_not_allowed", "use POST or PATCH")
		}
	}
}

type offerRequest struct {
	BaseSalary string `json:"base_salary"`
	Bonus      string `json:"bonus"`
	Equity     string `json:"equity"`
	Benefits   string `json:"benefits"`
	Location   string `json:"location"`
	StartDate  string `json:"start_date"`
	Currency   string `json:"currency"`
	Notes      string `json:"notes"`
}

func offerInputFor(app *applications.Application, o *applications.Offer) applications.OfferInput {
	in := applications.OfferInput{JobTitle: app.JobTitle, Employer: app.EmployerName}
	if o != nil {
		in.BaseSalary, in.Bonus, in.Equity = o.BaseSalary, o.Bonus, o.Equity
		in.Benefits, in.Location, in.StartDate = o.Benefits, o.Location, o.StartDate
		in.Currency, in.Notes = o.Currency, o.Notes
	}
	return in
}

// TrackerOfferHandler serves GET/PUT /me/applications/{id}/offer. Capturing
// offer components is allowed only after the candidate marks the application
// as Offer; Stawi never sets the stage itself.
func TrackerOfferHandler(deps *TrackerDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if deps == nil || deps.Store == nil || deps.OffersStore == nil {
			httpmw.ProblemJSON(w, http.StatusServiceUnavailable, "unavailable", "offer details unavailable")
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodPut {
			w.Header().Set("Allow", "GET, PUT")
			httpmw.ProblemJSON(w, http.StatusMethodNotAllowed, "method_not_allowed", "use GET or PUT")
			return
		}
		ctx := r.Context()
		candidateID := httpmw.CandidateFromContext(ctx)
		appID := strings.TrimSpace(r.PathValue("id"))
		app, ok := loadOwnTrackerApp(w, deps, ctx, candidateID, appID)
		if !ok {
			return
		}
		if r.Method == http.MethodGet {
			o, err := deps.OffersStore.GetByApplication(ctx, app.ApplicationID)
			if errors.Is(err, applications.ErrNotFound) {
				httpmw.ProblemJSON(w, http.StatusNotFound, "offer_not_found", "no offer details recorded for this application")
				return
			}
			if err != nil {
				trackerProblem(w, err)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(toTrackerOfferDTO(o))
			return
		}
		if trackerStageOf(app) != applications.SeekerOffer {
			httpmw.ProblemJSON(w, http.StatusConflict, "offer_stage_required", "Mark this application as Offer before recording offer details.")
			return
		}
		var in offerRequest
		if err := decodeOptionalJSON(r, 16*1024, &in); err != nil {
			httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_json", "request body is not valid JSON")
			return
		}
		trimField := func(label string, v *string, max int) bool {
			*v = strings.TrimSpace(*v)
			if len([]rune(*v)) > max {
				httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_offer", label+" is too long")
				return false
			}
			return true
		}
		if !trimField("base_salary", &in.BaseSalary, 120) || !trimField("bonus", &in.Bonus, 200) ||
			!trimField("equity", &in.Equity, 200) || !trimField("benefits", &in.Benefits, 1000) ||
			!trimField("location", &in.Location, 300) || !trimField("start_date", &in.StartDate, 100) ||
			!trimField("currency", &in.Currency, 20) || !trimField("notes", &in.Notes, 2000) {
			return
		}
		o, err := deps.OffersStore.UpsertComponents(ctx, applications.Offer{
			OfferID: deps.newID(), ApplicationID: app.ApplicationID,
			BaseSalary: in.BaseSalary, Bonus: in.Bonus, Equity: in.Equity, Benefits: in.Benefits,
			Location: in.Location, StartDate: in.StartDate, Currency: in.Currency, Notes: in.Notes,
		})
		if err != nil {
			trackerProblem(w, err)
			return
		}
		deps.writeEvent(ctx, applications.EventKindOfferRecorded, app, applications.ActorUser, map[string]any{
			"offer_id": o.OfferID, "has_base_salary": o.BaseSalary != "",
		})
		deps.recordOutcome(ctx, app, applications.OutcomeEventOffer, applications.OutcomeOffer,
			applications.VerificationCandidateReported, applications.ActorUser, deps.now(),
			"offer:"+o.OfferID, map[string]any{"offer_id": o.OfferID})
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(toTrackerOfferDTO(o))
	}
}

// TrackerOfferGuidanceHandler serves POST /me/applications/{id}/offer-guidance.
// Guidance is generated only when the candidate explicitly asks and the
// application is in the offer stage; it is never legal or financial advice.
func TrackerOfferGuidanceHandler(deps *TrackerDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", "POST")
			httpmw.ProblemJSON(w, http.StatusMethodNotAllowed, "method_not_allowed", "use POST")
			return
		}
		if deps == nil || deps.Store == nil || deps.OffersStore == nil {
			httpmw.ProblemJSON(w, http.StatusServiceUnavailable, "unavailable", "offer guidance unavailable")
			return
		}
		ctx := r.Context()
		candidateID := httpmw.CandidateFromContext(ctx)
		appID := strings.TrimSpace(r.PathValue("id"))
		app, ok := loadOwnTrackerApp(w, deps, ctx, candidateID, appID)
		if !ok {
			return
		}
		if trackerStageOf(app) != applications.SeekerOffer {
			httpmw.ProblemJSON(w, http.StatusConflict, "offer_stage_required", "Negotiation guidance is only available once you mark the application as Offer.")
			return
		}
		o, err := deps.OffersStore.GetByApplication(ctx, app.ApplicationID)
		if errors.Is(err, applications.ErrNotFound) {
			httpmw.ProblemJSON(w, http.StatusConflict, "offer_details_required", "Record the offer details first so the guidance can use them.")
			return
		}
		if err != nil {
			trackerProblem(w, err)
			return
		}
		guidance := applications.GenerateOfferGuidance(offerInputFor(app, o))
		content, err := json.Marshal(guidance)
		if err != nil {
			trackerProblem(w, err)
			return
		}
		updated, err := deps.OffersStore.SaveGuidance(ctx, app.ApplicationID, content, deps.now())
		if err != nil {
			trackerProblem(w, err)
			return
		}
		deps.writeEvent(ctx, applications.EventKindOfferGuidanceMade, app, applications.ActorUser, map[string]any{
			"offer_id": updated.OfferID,
		})
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(toTrackerOfferDTO(updated))
	}
}

// TrackerOfferDraftHandler serves POST /me/applications/{id}/offer-drafts with
// {"kind":"accept"|"negotiate"|"decline"}. It persists a grounded draft for
// the candidate to edit and send themselves; Stawi never sends it.
func TrackerOfferDraftHandler(deps *TrackerDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", "POST")
			httpmw.ProblemJSON(w, http.StatusMethodNotAllowed, "method_not_allowed", "use POST")
			return
		}
		if deps == nil || deps.Store == nil || deps.DraftsStore == nil {
			httpmw.ProblemJSON(w, http.StatusServiceUnavailable, "unavailable", "application drafts unavailable")
			return
		}
		ctx := r.Context()
		candidateID := httpmw.CandidateFromContext(ctx)
		appID := strings.TrimSpace(r.PathValue("id"))
		app, ok := loadOwnTrackerApp(w, deps, ctx, candidateID, appID)
		if !ok {
			return
		}
		if trackerStageOf(app) != applications.SeekerOffer {
			httpmw.ProblemJSON(w, http.StatusConflict, "offer_stage_required", "Offer reply drafts are only available once you mark the application as Offer.")
			return
		}
		var in struct {
			Kind string `json:"kind"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 4*1024)).Decode(&in); err != nil {
			httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_json", "request body is not valid JSON")
			return
		}
		kind := strings.ToLower(strings.TrimSpace(in.Kind))
		if kind != "accept" && kind != "negotiate" && kind != "decline" {
			httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_kind", "kind must be accept, negotiate or decline")
			return
		}
		var o *applications.Offer
		if deps.OffersStore != nil {
			if got, err := deps.OffersStore.GetByApplication(ctx, app.ApplicationID); err == nil {
				o = got
			}
		}
		generated := applications.GenerateOfferDraft(kind, offerInputFor(app, o))
		d, err := deps.DraftsStore.Create(ctx, applications.Draft{
			DraftID: deps.newID(), ApplicationID: app.ApplicationID, Kind: generated.Kind,
			Subject: generated.Subject, Body: generated.Body, Facts: generated.Facts, Missing: generated.Missing,
		})
		if err != nil {
			trackerProblem(w, err)
			return
		}
		deps.writeEvent(ctx, applications.EventKindDraftGenerated, app, applications.ActorUser, map[string]any{
			"draft_id": d.DraftID, "kind": d.Kind,
		})
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(toTrackerDraftDTO(d))
	}
}
