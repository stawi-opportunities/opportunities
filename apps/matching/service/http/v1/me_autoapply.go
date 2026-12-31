package v1

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/pkg/applications"
	"github.com/stawi-opportunities/opportunities/pkg/applyengine"
	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
	"github.com/stawi-opportunities/opportunities/pkg/matching"
)

// ErrOpportunityNotFound is returned when a job id/slug has no keepable row.
var ErrOpportunityNotFound = errors.New("autoapply: opportunity not found")

// AutoApplyOpportunityLoader loads the listing fields target detection needs.
type AutoApplyOpportunityLoader interface {
	LoadAutoApplyOpportunity(ctx context.Context, idOrSlug string) (applyengine.Opportunity, error)
}

// SQLAutoApplyOpportunityLoader reads from the shared opportunities table.
type SQLAutoApplyOpportunityLoader struct{ DB *sql.DB }

func (s *SQLAutoApplyOpportunityLoader) LoadAutoApplyOpportunity(ctx context.Context, idOrSlug string) (applyengine.Opportunity, error) {
	if s == nil || s.DB == nil {
		return applyengine.Opportunity{}, errors.New("autoapply: opportunity loader not configured")
	}
	var (
		opp      applyengine.Opportunity
		attrs    []byte
		status   string
		hidden   bool
		closed   bool
		deadline sql.NullTime
	)
	err := s.DB.QueryRowContext(ctx, `
SELECT o.canonical_id, o.slug, o.title, COALESCE(o.issuing_entity,''), o.apply_url,
       COALESCE(o.how_to_apply,''), COALESCE(o.attributes,'{}'::jsonb), o.status, o.hidden,
       o.deadline, NOT `+matching.OpenListingSQL("o")+`
FROM opportunities o
WHERE (o.canonical_id = $1 OR o.slug = $1) AND `+matching.KeepableSQL("o")+`
LIMIT 1`, idOrSlug).Scan(&opp.ID, &opp.Slug, &opp.Title, &opp.Employer, &opp.ApplyURL,
		&opp.HowToApply, &attrs, &status, &hidden, &deadline, &closed)
	if errors.Is(err, sql.ErrNoRows) {
		return applyengine.Opportunity{}, ErrOpportunityNotFound
	}
	if err != nil {
		return applyengine.Opportunity{}, err
	}
	opp.Status = status
	opp.Hidden = hidden
	opp.Closed = closed
	if deadline.Valid {
		t := deadline.Time.UTC()
		opp.Deadline = &t
	}
	opp.Attributes = map[string]any{}
	_ = json.Unmarshal(attrs, &opp.Attributes)
	if v, ok := opp.Attributes["apply_channel"].(string); ok {
		opp.ApplyChannel = v
	}
	if v, ok := opp.Attributes["ats_job_id"].(string); ok {
		opp.ATSJobID = v
	}
	for _, key := range []string{"ats_platform", "destination_platform", "destination_method", "apply_method"} {
		if v, ok := opp.Attributes[key].(string); ok && v != "" {
			opp.ATSPlatform = strings.TrimPrefix(v, "ats:")
			break
		}
	}
	if v, ok := opp.Attributes["job_source"].(string); ok {
		opp.JobSource = v
	}
	if opp.ApplyChannel == "stawi_hire" || opp.ApplyChannel == "stawi_post" {
		opp.Source = "stawi_hire"
	} else {
		opp.Source = "external"
	}
	return opp, nil
}

// AutoApplyDeps wires the candidate auto-apply API.
type AutoApplyDeps struct {
	Service       *applyengine.Service
	Store         *applications.Store
	Opportunities AutoApplyOpportunityLoader
}

func autoApplyCandidateInfo(ctx context.Context, store *applications.Store, candidateID string) applyengine.CandidateInfo {
	info := applyengine.CandidateInfo{CandidateID: candidateID}
	if store == nil {
		return info
	}
	c, err := store.CandidateContext(ctx, candidateID)
	if err != nil || c == nil {
		return info
	}
	info.Name = c.Name
	info.CurrentTitle = c.CurrentTitle
	info.TargetJobTitle = c.TargetJobTitle
	info.Education = c.Education
	info.Certifications = c.Certifications
	info.Skills = c.Skills
	info.StrongSkills = c.StrongSkills
	info.Languages = c.Languages
	info.Summary = c.SummaryText
	if strings.TrimSpace(info.Summary) == "" {
		info.Summary = c.Bio
	}
	if strings.TrimSpace(info.Summary) == "" {
		info.Summary = c.Qualifications
	}
	return info
}

func autoApplyProblem(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, applyengine.ErrConfirmRequired):
		httpmw.ProblemJSON(w, http.StatusBadRequest, "confirmation_required", "Confirm this application before submitting.")
	case errors.Is(err, applyengine.ErrConsentRequired):
		httpmw.ProblemJSON(w, http.StatusBadRequest, "consent_required", "Enable and accept the application consent before submitting.")
	case errors.Is(err, applyengine.ErrNotOptedIn):
		httpmw.ProblemJSON(w, http.StatusForbidden, "opt_in_required", "Turn on auto-apply consent before submitting.")
	case errors.Is(err, applyengine.ErrJobClosed):
		httpmw.ProblemJSON(w, http.StatusConflict, "job_closed", "This job is closed and no longer accepts applications.")
	case errors.Is(err, applyengine.ErrUnsupported):
		httpmw.ProblemJSON(w, http.StatusUnprocessableEntity, "unsupported_target", "This job cannot be submitted through Stawi CV.")
	case errors.Is(err, applyengine.ErrIdempotencyKey):
		httpmw.ProblemJSON(w, http.StatusBadRequest, "idempotency_key_required", "Send a non-empty Idempotency-Key header or idempotency_key field.")
	case errors.Is(err, ErrOpportunityNotFound):
		httpmw.ProblemJSON(w, http.StatusNotFound, "opportunity_not_found", "job not found")
	case errors.Is(err, applyengine.ErrInvalidInput):
		httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_input", err.Error())
	case errors.Is(err, applyengine.ErrNotConfigured):
		httpmw.ProblemJSON(w, http.StatusServiceUnavailable, "unavailable", "auto-apply is unavailable")
	default:
		httpmw.ProblemJSON(w, http.StatusBadGateway, "submit_failed", "could not complete the application request")
	}
}

// AutoApplyPreferencesHandler serves GET/PATCH
// /me/applications/auto-apply/preferences. Auto-apply defaults off; enabling
// requires accepting the current consent statement.
func AutoApplyPreferencesHandler(deps AutoApplyDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if deps.Service == nil {
			httpmw.ProblemJSON(w, http.StatusServiceUnavailable, "unavailable", "auto-apply is unavailable")
			return
		}
		ctx := r.Context()
		candidateID := httpmw.ProfileIDFromContext(ctx)
		switch r.Method {
		case http.MethodGet:
			p, err := deps.Service.GetPreferences(ctx, candidateID)
			if err != nil {
				autoApplyProblem(w, err)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(p)
		case http.MethodPatch:
			var in applyengine.UpdatePreferencesInput
			if err := json.NewDecoder(io.LimitReader(r.Body, 8*1024)).Decode(&in); err != nil {
				httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_json", "request body is not valid JSON")
				return
			}
			p, err := deps.Service.UpdatePreferences(ctx, candidateID, in)
			if err != nil {
				autoApplyProblem(w, err)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(p)
		default:
			w.Header().Set("Allow", "GET, PATCH")
			httpmw.ProblemJSON(w, http.StatusMethodNotAllowed, "method_not_allowed", "use GET or PATCH")
		}
	}
}

// AutoApplyPlanHandler serves POST /me/applications/auto-apply/plan with
// {opportunity_id}: a consent-first preview of mode, requirements, missing
// items, warnings and the grounded candidate pack.
func AutoApplyPlanHandler(deps AutoApplyDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", "POST")
			httpmw.ProblemJSON(w, http.StatusMethodNotAllowed, "method_not_allowed", "use POST")
			return
		}
		if deps.Service == nil || deps.Opportunities == nil {
			httpmw.ProblemJSON(w, http.StatusServiceUnavailable, "unavailable", "auto-apply is unavailable")
			return
		}
		ctx := r.Context()
		candidateID := httpmw.ProfileIDFromContext(ctx)
		var in struct {
			OpportunityID string `json:"opportunity_id"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 8*1024)).Decode(&in); err != nil {
			httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_json", "request body is not valid JSON")
			return
		}
		oppID := strings.TrimSpace(in.OpportunityID)
		if oppID == "" {
			httpmw.ProblemJSON(w, http.StatusBadRequest, "opportunity_id_required", "opportunity_id is required")
			return
		}
		opp, err := deps.Opportunities.LoadAutoApplyOpportunity(ctx, oppID)
		if err != nil {
			if errors.Is(err, ErrOpportunityNotFound) {
				httpmw.ProblemJSON(w, http.StatusNotFound, "opportunity_not_found", "job not found")
				return
			}
			util.Log(ctx).WithError(err).Error("me/auto-apply: load opportunity failed")
			autoApplyProblem(w, err)
			return
		}
		plan, err := deps.Service.Plan(ctx, applyengine.PlanInput{
			CandidateID: candidateID, Opportunity: opp,
			Candidate: autoApplyCandidateInfo(ctx, deps.Store, candidateID),
		})
		if err != nil {
			autoApplyProblem(w, err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(plan)
	}
}

// AutoApplySubmitHandler serves POST /me/applications/auto-apply/submit with
// {opportunity_id, confirmed, consent, cover_note?, idempotency_key?}. The
// Idempotency-Key header is preferred when present. An explicit confirmation
// and accepted consent are mandatory; replays return the same attempt.
func AutoApplySubmitHandler(deps AutoApplyDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", "POST")
			httpmw.ProblemJSON(w, http.StatusMethodNotAllowed, "method_not_allowed", "use POST")
			return
		}
		if deps.Service == nil || deps.Opportunities == nil {
			httpmw.ProblemJSON(w, http.StatusServiceUnavailable, "unavailable", "auto-apply is unavailable")
			return
		}
		ctx := r.Context()
		candidateID := httpmw.ProfileIDFromContext(ctx)
		var in struct {
			OpportunityID  string `json:"opportunity_id"`
			IdempotencyKey string `json:"idempotency_key"`
			CoverNote      string `json:"cover_note"`
			Confirmed      bool   `json:"confirmed"`
			Consent        bool   `json:"consent"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&in); err != nil {
			httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_json", "request body is not valid JSON")
			return
		}
		key := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
		if key == "" {
			key = strings.TrimSpace(in.IdempotencyKey)
		}
		oppID := strings.TrimSpace(in.OpportunityID)
		if oppID == "" {
			httpmw.ProblemJSON(w, http.StatusBadRequest, "opportunity_id_required", "opportunity_id is required")
			return
		}
		note := strings.TrimSpace(in.CoverNote)
		if len([]rune(note)) > 4000 {
			httpmw.ProblemJSON(w, http.StatusBadRequest, "cover_note_too_long", "cover_note must be 4000 characters or fewer")
			return
		}
		opp, err := deps.Opportunities.LoadAutoApplyOpportunity(ctx, oppID)
		if err != nil {
			if errors.Is(err, ErrOpportunityNotFound) {
				httpmw.ProblemJSON(w, http.StatusNotFound, "opportunity_not_found", "job not found")
				return
			}
			autoApplyProblem(w, err)
			return
		}
		sub, err := deps.Service.Submit(ctx, applyengine.SubmitInput{
			CandidateID: candidateID, Opportunity: opp,
			Candidate:      autoApplyCandidateInfo(ctx, deps.Store, candidateID),
			IdempotencyKey: key, CoverNote: note,
			Consent: in.Consent, Confirmed: in.Confirmed,
		})
		if err != nil {
			autoApplyProblem(w, err)
			return
		}
		code := http.StatusCreated
		if sub.Replayed || sub.Status == applyengine.StatusAlreadyApplied {
			code = http.StatusOK
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(sub)
	}
}

// AutoApplySubmissionsHandler serves GET
// /me/applications/auto-apply/submissions and
// GET /me/applications/auto-apply/submissions/{attempt_id}, enforcing
// ownership of the candidate's own attempts.
func AutoApplySubmissionsHandler(deps AutoApplyDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", "GET")
			httpmw.ProblemJSON(w, http.StatusMethodNotAllowed, "method_not_allowed", "use GET")
			return
		}
		if deps.Service == nil {
			httpmw.ProblemJSON(w, http.StatusServiceUnavailable, "unavailable", "auto-apply is unavailable")
			return
		}
		ctx := r.Context()
		candidateID := httpmw.ProfileIDFromContext(ctx)
		if id := strings.TrimSpace(r.PathValue("attempt_id")); id != "" {
			sub, err := deps.Service.GetAttempt(ctx, candidateID, id)
			if errors.Is(err, applyengine.ErrNotFound) {
				httpmw.ProblemJSON(w, http.StatusNotFound, "submission_not_found", "submission not found")
				return
			}
			if err != nil {
				autoApplyProblem(w, err)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(sub)
			return
		}
		items, err := deps.Service.ListAttempts(ctx, candidateID)
		if err != nil {
			autoApplyProblem(w, err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(struct {
			Items []applyengine.Submission `json:"items"`
		}{Items: items})
	}
}
