package v1

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/pkg/applications"
	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
	"github.com/stawi-opportunities/opportunities/pkg/matching"
)

// ApplicationStarter is the slice of business logic this handler
// depends on. Defined here so the handler test can pass an in-memory
// fake without dragging the full business package + idempotency
// store into the test binary.
type ApplicationStarter interface {
	// StartApplication creates an `applications` row in the
	// submitted state for the given (candidate, opportunity, method)
	// triple. Returns the new application ID and the canonical
	// applied_at timestamp the dashboard will display.
	StartApplication(ctx context.Context, candidateID, opportunityID, method string) (applicationID string, appliedAt time.Time, err error)
}

type ApplicationsDeps struct {
	Starter ApplicationStarter
	// Store and Outcomes feed the outcome metrics pipeline (optional).
	Store    *applications.Store
	Outcomes *applications.OutcomeStore
	// Recommendations clears a pending recommendation when the candidate
	// applies to the offered job (optional).
	Recommendations PendingRecommendationReleaser
}

func ApplicationsHandler(deps ApplicationsDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", "POST")
			httpmw.ProblemJSON(w, http.StatusMethodNotAllowed, "method_not_allowed", "use POST")
			return
		}
		ctx := r.Context()
		log := util.Log(ctx)
		candidateID := httpmw.CandidateFromContext(ctx)

		body, err := io.ReadAll(io.LimitReader(r.Body, 4*1024))
		if err != nil {
			httpmw.ProblemJSON(w, http.StatusBadRequest, "body_read_failed", "could not read request body")
			return
		}
		var in struct {
			OpportunityID string `json:"opportunity_id"`
			Method        string `json:"method"`
		}
		if err := json.Unmarshal(body, &in); err != nil {
			httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_json", "request body is not valid JSON")
			return
		}
		oppID := strings.TrimSpace(in.OpportunityID)
		if oppID == "" {
			httpmw.ProblemJSON(w, http.StatusBadRequest, "opportunity_id_required", "opportunity_id is required")
			return
		}
		method := strings.TrimSpace(in.Method)
		if method == "" {
			method = "manual"
		}

		appID, appliedAt, err := deps.Starter.StartApplication(ctx, candidateID, oppID, method)
		if err != nil {
			log.WithError(err).WithField("candidate_id", candidateID).WithField("opportunity_id", oppID).
				Error("me/applications: start failed")
			httpmw.ProblemJSON(w, http.StatusBadGateway, "apply_failed", "could not record application")
			return
		}
		progressedRecommendation(ctx, deps.Recommendations, candidateID, oppID, "applied")
		if deps.Outcomes != nil && deps.Store != nil {
			if app, getErr := deps.Store.GetByID(ctx, appID); getErr == nil && app != nil {
				_, _ = deps.Outcomes.Record(ctx, applications.OutcomeEventInput{
					CandidateID: candidateID, ApplicationID: app.ApplicationID,
					EventType: applications.OutcomeEventApplied, Outcome: applications.OutcomeApplied,
					Verification: applications.VerificationCandidateReported,
					Source:       applications.SourceExternal, Channel: app.Channel, JobSource: app.JobSource,
					Actor: applications.ActorUser, OccurredAt: appliedAt,
					AppliedAt: &appliedAt, DedupeKey: "applied:" + app.ApplicationID,
				})
			}
		}

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		// "applied" is the dashboard-facing label; storage uses submitted.
		_ = json.NewEncoder(w).Encode(map[string]any{
			"application_id": appID,
			"status":         "applied",
			"applied_at":     appliedAt,
		})
	}
}

// StageSetter changes the stage and channel of a seeker's own application.
type StageSetter interface {
	SetSeekerStage(ctx context.Context, candidateID, opportunityID string, u applications.StageUpdate) (applications.StageResult, error)
}

type ApplicationStageDeps struct {
	Stages StageSetter
	// Store and Outcomes feed the outcome metrics pipeline (optional).
	Store    *applications.Store
	Outcomes *applications.OutcomeStore
	// Recommendations clears a pending recommendation when the candidate
	// records progress or a terminal outcome on that job (optional).
	Recommendations PendingRecommendationReleaser
}

// ApplicationStageHandler serves PUT /me/applications/{opportunity_id}/stage:
// the seeker records where an application stands (applied, responded,
// interview, offer, hired, rejected) and how they applied (online, phone,
// in_person). Body: {"stage"?, "channel"?, "if_unset"?}. Only the caller's
// own application is touched; any other is 404.
func ApplicationStageHandler(deps ApplicationStageDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPut {
			w.Header().Set("Allow", "PUT")
			httpmw.ProblemJSON(w, http.StatusMethodNotAllowed, "method_not_allowed", "use PUT")
			return
		}
		ctx := r.Context()
		candidateID := httpmw.CandidateFromContext(ctx)
		oppID := strings.TrimSpace(r.PathValue("opportunity_id"))
		if oppID == "" {
			httpmw.ProblemJSON(w, http.StatusBadRequest, "opportunity_id_required", "opportunity_id is required")
			return
		}
		body, err := io.ReadAll(io.LimitReader(r.Body, 4*1024))
		if err != nil {
			httpmw.ProblemJSON(w, http.StatusBadRequest, "body_read_failed", "could not read request body")
			return
		}
		var in struct {
			Stage   *string `json:"stage"`
			Channel *string `json:"channel"`
			IfUnset bool    `json:"if_unset"`
		}
		if err := json.Unmarshal(body, &in); err != nil {
			httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_json", "request body is not valid JSON")
			return
		}
		u := applications.StageUpdate{IfUnset: in.IfUnset}
		if in.Stage != nil {
			st := applications.SeekerStage(strings.TrimSpace(*in.Stage))
			u.Stage = &st
		}
		if in.Channel != nil {
			ch := applications.Channel(strings.TrimSpace(*in.Channel))
			u.Channel = &ch
		}
		if err := u.Validate(); err != nil {
			httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_stage", err.Error())
			return
		}
		if deps.Stages == nil {
			httpmw.ProblemJSON(w, http.StatusServiceUnavailable, "unavailable", "applications store unavailable")
			return
		}
		res, err := deps.Stages.SetSeekerStage(ctx, candidateID, oppID, u)
		if errors.Is(err, applications.ErrNotFound) {
			httpmw.ProblemJSON(w, http.StatusNotFound, "application_not_found", "no application of yours for this opportunity")
			return
		}
		if err != nil {
			util.Log(ctx).WithError(err).WithField("candidate_id", candidateID).WithField("opportunity_id", oppID).
				Error("me/applications: set stage failed")
			httpmw.ProblemJSON(w, http.StatusBadGateway, "stage_failed", "could not save the stage")
			return
		}
		if res.Updated && deps.Outcomes != nil && deps.Store != nil {
			if app, getErr := deps.Store.GetByID(ctx, res.ApplicationID); getErr == nil && app != nil {
				canonical, ok := applications.CanonicalSeekerStage(string(res.Stage))
				if !ok {
					canonical = applications.SeekerApplied
				}
				outcome := applications.Outcome(canonical)
				eventType := applications.OutcomeEventStageChanged
				if outcome.Terminal() {
					eventType = applications.OutcomeEventOutcome
				}
				verification := applications.VerificationCandidateReported
				_, _ = deps.Outcomes.Record(ctx, applications.OutcomeEventInput{
					CandidateID: candidateID, ApplicationID: app.ApplicationID,
					EventType: eventType, Outcome: outcome, Verification: verification,
					Source: applications.Source(app.Source), Channel: app.Channel, JobSource: app.JobSource,
					Actor: applications.ActorUser, OccurredAt: time.Now().UTC(), AppliedAt: app.SubmittedAt,
					Data: map[string]any{"stage": string(res.Stage)},
				})
			}
		}
		if res.Stage == applications.SeekerHired || res.Stage == applications.SeekerRejected {
			releasePendingRecommendation(ctx, deps.Recommendations, candidateID, oppID, matching.RecommendationReleased, "stage_"+string(res.Stage))
		} else {
			progressedRecommendation(ctx, deps.Recommendations, candidateID, oppID, "stage_updated")
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(applicationStageDTO{
			OpportunityID: res.OpportunityID,
			ApplicationID: res.ApplicationID,
			Stage:         string(res.Stage),
			Channel:       string(res.Channel),
			Updated:       res.Updated,
		})
	}
}

type applicationStageDTO struct {
	OpportunityID string `json:"opportunity_id"`
	ApplicationID string `json:"application_id"`
	Stage         string `json:"stage"`
	Channel       string `json:"channel,omitempty"`
	Updated       bool   `json:"updated"`
}
