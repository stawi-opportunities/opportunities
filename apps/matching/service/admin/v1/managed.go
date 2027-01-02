package v1

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/pitabwire/frame/v3/security"
	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/pkg/applications"
	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
)

// ManagedWorkbench is the admin-facing Managed-plan fulfilment surface
// (*applications.ManagedStore).
type ManagedWorkbench interface {
	ListQueue(ctx context.Context, p applications.ManagedQueueParams) (applications.ManagedQueueResult, error)
	RecordStaffApplication(ctx context.Context, in applications.StaffApplicationInput) (applications.StaffApplicationResult, error)
	RecordStaffOutcome(ctx context.Context, in applications.StaffOutcomeInput) (applications.StaffOutcomeResult, error)
}

// ManagedAdminDeps wires the Managed-plan workbench handlers.
type ManagedAdminDeps struct {
	Workbench ManagedWorkbench
}

// ManagedQueueHandler serves GET /_admin/managed/queue: active Managed
// subscribers with plan status/period, safe identity, application progress
// and SLA age. Defaults to subscribers still needing fulfilment.
func ManagedQueueHandler(deps ManagedAdminDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if deps.Workbench == nil {
			httpmw.ProblemJSON(w, http.StatusServiceUnavailable, "unavailable", "managed workbench unavailable")
			return
		}
		q := r.URL.Query()
		params := applications.ManagedQueueParams{Status: q.Get("status")}
		if raw := strings.TrimSpace(q.Get("limit")); raw != "" {
			n, err := strconv.Atoi(raw)
			if err != nil || n < 1 {
				httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_limit", "limit must be a positive integer")
				return
			}
			params.Limit = n
		}
		if raw := strings.TrimSpace(q.Get("offset")); raw != "" {
			n, err := strconv.Atoi(raw)
			if err != nil || n < 0 {
				httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_offset", "offset must be a non-negative integer")
				return
			}
			params.Offset = n
		}
		res, err := deps.Workbench.ListQueue(r.Context(), params)
		if err != nil {
			if errors.Is(err, applications.ErrInvalidManagedQueue) {
				httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_filter", err.Error())
				return
			}
			util.Log(r.Context()).WithError(err).Error("_admin/managed/queue: failed")
			httpmw.ProblemJSON(w, http.StatusBadGateway, "queue_failed", "could not load the managed queue")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(res)
	}
}

type managedRecordApplicationRequest struct {
	OpportunityID  string `json:"opportunity_id"`
	JobTitle       string `json:"job_title"`
	EmployerName   string `json:"employer_name"`
	JobURL         string `json:"job_url"`
	JobSource      string `json:"job_source"`
	Channel        string `json:"channel"`
	AppliedAt      string `json:"applied_at"`
	IdempotencyKey string `json:"idempotency_key"`
}

// staffActorID returns the verified admin profile id of the staff member
// acting. Shared-secret/service callers have no staff profile and are
// refused by the write handlers.
func staffActorID(r *http.Request) (string, bool) {
	claims := security.ClaimsFromContext(r.Context())
	if claims == nil {
		return "", false
	}
	if !slices.Contains(claims.GetRoles(), "admin") {
		return "", false
	}
	id := strings.TrimSpace(claims.GetProfileID())
	return id, id != ""
}

// ManagedRecordApplicationHandler serves
// POST /_admin/managed/subscribers/{candidate_id}/applications.
func ManagedRecordApplicationHandler(deps ManagedAdminDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if deps.Workbench == nil {
			httpmw.ProblemJSON(w, http.StatusServiceUnavailable, "unavailable", "managed workbench unavailable")
			return
		}
		actorID, ok := staffActorID(r)
		if !ok {
			httpmw.ProblemJSON(w, http.StatusForbidden, "staff_actor_required", "a verified admin staff profile is required")
			return
		}
		candidateID := strings.TrimSpace(r.PathValue("candidate_id"))
		if candidateID == "" {
			httpmw.ProblemJSON(w, http.StatusBadRequest, "candidate_id_required", "candidate_id is required")
			return
		}
		raw, err := io.ReadAll(io.LimitReader(r.Body, 32*1024))
		if err != nil {
			httpmw.ProblemJSON(w, http.StatusBadRequest, "body_read_failed", "could not read request body")
			return
		}
		var req managedRecordApplicationRequest
		if err := json.Unmarshal(raw, &req); err != nil {
			httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_json", "request body is not valid JSON")
			return
		}
		var appliedAt *time.Time
		if raw := strings.TrimSpace(req.AppliedAt); raw != "" {
			t, err := time.Parse(time.RFC3339, raw)
			if err != nil {
				httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_applied_at", "applied_at must be an RFC3339 time")
				return
			}
			appliedAt = &t
		}
		key := strings.TrimSpace(req.IdempotencyKey)
		if key == "" {
			key = strings.TrimSpace(r.Header.Get("Idempotency-Key"))
		}
		res, err := deps.Workbench.RecordStaffApplication(r.Context(), applications.StaffApplicationInput{
			CandidateKey: candidateID, ActorID: actorID, IdempotencyKey: key,
			OpportunityID: req.OpportunityID, JobTitle: req.JobTitle,
			EmployerName: req.EmployerName, JobURL: req.JobURL, JobSource: req.JobSource,
			Channel: applications.Channel(strings.TrimSpace(req.Channel)), AppliedAt: appliedAt,
		})
		switch {
		case err == nil:
		case errors.Is(err, applications.ErrInvalidManagedInput):
			httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_input", err.Error())
			return
		case errors.Is(err, applications.ErrNotFound):
			httpmw.ProblemJSON(w, http.StatusNotFound, "candidate_not_found", "candidate not found")
			return
		case errors.Is(err, applications.ErrNotManaged):
			httpmw.ProblemJSON(w, http.StatusConflict, "not_managed", "candidate is not an active Managed subscriber")
			return
		default:
			util.Log(r.Context()).WithError(err).WithField("candidate_id", candidateID).
				Error("_admin/managed/applications: record failed")
			httpmw.ProblemJSON(w, http.StatusBadGateway, "record_failed", "could not record the application")
			return
		}
		status := http.StatusOK
		if res.Created {
			status = http.StatusCreated
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(res)
	}
}

type managedRecordOutcomeRequest struct {
	Stage          string `json:"stage"`
	Outcome        string `json:"outcome"`
	OccurredAt     string `json:"occurred_at"`
	IdempotencyKey string `json:"idempotency_key"`
}

// ManagedRecordOutcomeHandler serves
// POST /_admin/managed/subscribers/{candidate_id}/applications/{application_id}/outcomes.
func ManagedRecordOutcomeHandler(deps ManagedAdminDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if deps.Workbench == nil {
			httpmw.ProblemJSON(w, http.StatusServiceUnavailable, "unavailable", "managed workbench unavailable")
			return
		}
		actorID, ok := staffActorID(r)
		if !ok {
			httpmw.ProblemJSON(w, http.StatusForbidden, "staff_actor_required", "a verified admin staff profile is required")
			return
		}
		candidateID := strings.TrimSpace(r.PathValue("candidate_id"))
		applicationID := strings.TrimSpace(r.PathValue("application_id"))
		if candidateID == "" || applicationID == "" {
			httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_path", "candidate_id and application_id are required")
			return
		}
		raw, err := io.ReadAll(io.LimitReader(r.Body, 32*1024))
		if err != nil {
			httpmw.ProblemJSON(w, http.StatusBadRequest, "body_read_failed", "could not read request body")
			return
		}
		var req managedRecordOutcomeRequest
		if err := json.Unmarshal(raw, &req); err != nil {
			httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_json", "request body is not valid JSON")
			return
		}
		stage := strings.TrimSpace(req.Stage)
		if stage == "" {
			stage = strings.TrimSpace(req.Outcome)
		}
		var at *time.Time
		if raw := strings.TrimSpace(req.OccurredAt); raw != "" {
			t, err := time.Parse(time.RFC3339, raw)
			if err != nil {
				httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_occurred_at", "occurred_at must be an RFC3339 time")
				return
			}
			at = &t
		}
		key := strings.TrimSpace(req.IdempotencyKey)
		if key == "" {
			key = strings.TrimSpace(r.Header.Get("Idempotency-Key"))
		}
		res, err := deps.Workbench.RecordStaffOutcome(r.Context(), applications.StaffOutcomeInput{
			CandidateKey: candidateID, ApplicationID: applicationID, ActorID: actorID,
			Stage: applications.SeekerStage(stage), OccurredAt: at, IdempotencyKey: key,
		})
		switch {
		case err == nil:
		case errors.Is(err, applications.ErrInvalidManagedInput), errors.Is(err, applications.ErrInvalidStageUpdate):
			httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_input", err.Error())
			return
		case errors.Is(err, applications.ErrNotFound):
			httpmw.ProblemJSON(w, http.StatusNotFound, "application_not_found", "application not found for this candidate")
			return
		case errors.Is(err, applications.ErrNotManaged):
			httpmw.ProblemJSON(w, http.StatusConflict, "not_managed", "candidate is not an active Managed subscriber")
			return
		default:
			util.Log(r.Context()).WithError(err).WithField("candidate_id", candidateID).
				WithField("application_id", applicationID).Error("_admin/managed/outcomes: record failed")
			httpmw.ProblemJSON(w, http.StatusBadGateway, "outcome_failed", "could not record the outcome")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(res)
	}
}
