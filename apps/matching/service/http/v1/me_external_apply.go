package v1

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/pkg/applications"
	"github.com/stawi-opportunities/opportunities/pkg/applyengine"
	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
)

func (d *TrackerDeps) deadlineForApplication(ctx context.Context, app *applications.Application) *time.Time {
	if d == nil || d.Store == nil || app == nil {
		return nil
	}
	var job *applications.JobContext
	if strings.TrimSpace(app.OpportunityID) != "" {
		if loaded, err := d.Store.JobContext(ctx, app.OpportunityID); err == nil {
			job = loaded
		}
	}
	return applications.ApplicationDeadline(app, job)
}

// scheduleDeadlineReminder schedules one idempotent deadline reminder when the
// candidate opted into deadline reminders and a real future deadline exists.
func (d *TrackerDeps) scheduleDeadlineReminder(ctx context.Context, app *applications.Application, deadline *time.Time) bool {
	if d == nil || d.RemindersStore == nil || app == nil || deadline == nil {
		return false
	}
	if !deadline.After(d.now()) {
		return false
	}
	settings, err := d.RemindersStore.GetSettings(ctx, app.CandidateID)
	if err != nil {
		util.Log(ctx).WithError(err).Warn("me/applications: load reminder settings failed")
		return false
	}
	if !settings.DeadlineOptIn {
		return false
	}
	rem, created, err := d.RemindersStore.EnsureDeadlineReminder(ctx, app.ApplicationID, *deadline, d.now())
	if err != nil {
		util.Log(ctx).WithError(err).WithField("application_id", app.ApplicationID).
			Warn("me/applications: ensure deadline reminder failed")
		return false
	}
	if created {
		d.writeEvent(ctx, applications.EventKindReminderSet, app, applications.ActorSystem, map[string]any{
			"reminder_id": rem.ReminderID, "due_at": rem.DueAt, "kind": string(applications.ReminderKindDeadline),
			"deadline": deadline.UTC().Format(time.RFC3339), "scheduled": true,
		})
	}
	return created
}

// ExternalApplyPackHandler serves POST /me/applications/{id}/apply-pack: the
// explicit candidate action that prepares a grounded external application
// pack from stored profile/CV facts and the job snapshot. It never submits
// anything, never changes submission state, and persists only safe pack
// metadata on the candidate's own application.
func ExternalApplyPackHandler(deps *TrackerDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", "POST")
			httpmw.ProblemJSON(w, http.StatusMethodNotAllowed, "method_not_allowed", "use POST")
			return
		}
		if deps == nil || deps.Store == nil || deps.ApplyService == nil {
			httpmw.ProblemJSON(w, http.StatusServiceUnavailable, "unavailable", "application pack unavailable")
			return
		}
		ctx := r.Context()
		candidateID := httpmw.CandidateFromContext(ctx)
		appID := strings.TrimSpace(r.PathValue("id"))
		app, ok := loadOwnTrackerApp(w, deps, ctx, candidateID, appID)
		if !ok {
			return
		}
		if app.Source != string(applications.SourceExternal) {
			trackerProblem(w, applications.ErrNotExternal)
			return
		}
		var job *applications.JobContext
		if strings.TrimSpace(app.OpportunityID) != "" {
			if loaded, err := deps.Store.JobContext(ctx, app.OpportunityID); err == nil {
				job = loaded
			}
		}
		opp := applyengine.Opportunity{
			ID: app.OpportunityID, Title: app.JobTitle, Employer: app.EmployerName,
			ApplyURL: app.JobURL, JobSource: app.JobSource, Source: "external",
			Deadline: applications.ApplicationDeadline(app, job),
		}
		if opp.ID == "" {
			opp.ID = "external:" + app.ApplicationID
		}
		if job != nil {
			if opp.Title == "" {
				opp.Title = job.Title
			}
			if opp.Employer == "" {
				opp.Employer = job.Employer
			}
			if opp.ApplyURL == "" {
				opp.ApplyURL = job.URL
			}
		}
		if app.Metadata != nil {
			if closedAt, _ := app.Metadata["job_closed_at"].(string); strings.TrimSpace(closedAt) != "" {
				opp.Closed = true
			}
		}
		pack, err := deps.ApplyService.PreparePack(ctx, applyengine.PlanInput{
			CandidateID: candidateID, Opportunity: opp,
			Candidate: autoApplyCandidateInfo(ctx, deps.Store, candidateID),
		})
		if err != nil {
			if errors.Is(err, applyengine.ErrUnsupported) {
				httpmw.ProblemJSON(w, http.StatusUnprocessableEntity, "unsupported_target", "This job uses the Stawi CV application flow instead.")
				return
			}
			autoApplyProblem(w, err)
			return
		}
		updated, err := deps.Store.SaveApplyPackMetadata(ctx, candidateID, app.ApplicationID, pack, pack.GeneratedAt)
		if err != nil {
			trackerProblem(w, err)
			return
		}
		scheduled := deps.scheduleDeadlineReminder(ctx, updated, pack.Deadline)
		deps.writeEvent(ctx, applications.EventKindApplyPackPrepared, updated, applications.ActorUser, map[string]any{
			"mode": string(pack.Mode), "adapter_key": pack.AdapterKey,
			"facts": len(pack.Facts), "missing": len(pack.Missing),
			"deadline_reminder_scheduled": scheduled,
		})
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(pack)
	}
}
