package v1

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/pitabwire/frame/v3/security"
	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/pkg/hirestories"
	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
)

// HireStoryDeps wires the candidate hire-story consent flow, the public
// hire-stories read and the admin publish route to the shared store.
type HireStoryDeps struct {
	Store *hirestories.Store
}

func hireStoryStoreAvailable(deps HireStoryDeps) bool {
	return deps.Store != nil
}

func writeHireStoryProblem(w http.ResponseWriter, err error, fallbackTitle, fallbackDetail string) {
	switch {
	case errors.Is(err, hirestories.ErrInvalidInput):
		httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_consent", "Choose a valid display name preference and story fields.")
	case errors.Is(err, hirestories.ErrNotFound):
		httpmw.ProblemJSON(w, http.StatusNotFound, "application_not_found", "Application not found.")
	case errors.Is(err, hirestories.ErrNotEligible):
		httpmw.ProblemJSON(w, http.StatusConflict, "not_eligible", "Only a verified hired outcome can be shared as a hire story.")
	case errors.Is(err, hirestories.ErrNotActive):
		httpmw.ProblemJSON(w, http.StatusConflict, "consent_not_active", "This consent has been withdrawn.")
	default:
		httpmw.ProblemJSON(w, http.StatusBadGateway, fallbackTitle, fallbackDetail)
	}
}

// MeHireStoryConsentHandler serves the candidate's hire-story consent state
// (GET /me/hire-story-consent) and explicit consent submission or withdrawal
// for one eligible application (PUT/DELETE /me/hire-story-consent/{application_id}).
// It only exposes the candidate's own verified hired outcomes, and only lets
// a consent be recorded for one of those outcomes.
func MeHireStoryConsentHandler(deps HireStoryDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !hireStoryStoreAvailable(deps) {
			httpmw.ProblemJSON(w, http.StatusServiceUnavailable, "unavailable", "hire story consent is not available")
			return
		}
		ctx := r.Context()
		profileID := httpmw.ProfileIDFromContext(ctx)
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")

		switch r.Method {
		case http.MethodGet:
			state, err := deps.Store.ConsentState(ctx, profileID)
			if err != nil {
				util.Log(ctx).WithError(err).WithField("profile_id", profileID).Error("me/hire-story-consent: state failed")
				writeHireStoryProblem(w, err, "consent_failed", "could not load your hire story consent")
				return
			}
			writeJSON(w, state)
			return

		case http.MethodPut:
			applicationID := strings.TrimSpace(r.PathValue("application_id"))
			if applicationID == "" {
				httpmw.ProblemJSON(w, http.StatusBadRequest, "application_id_required", "application_id is required")
				return
			}
			var body struct {
				Granted        *bool    `json:"granted"`
				ConsentVersion string   `json:"consent_version"`
				DisplayMode    string   `json:"display_mode"`
				AllowedFields  []string `json:"allowed_fields"`
			}
			if err := json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&body); err != nil {
				httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_json", "request body is not valid JSON")
				return
			}
			if body.Granted == nil {
				httpmw.ProblemJSON(w, http.StatusBadRequest, "granted_required", "body must say whether consent is granted")
				return
			}
			if !*body.Granted {
				rec, _, err := deps.Store.WithdrawConsent(ctx, profileID, applicationID, profileID)
				if err != nil {
					util.Log(ctx).WithError(err).WithField("profile_id", profileID).Error("me/hire-story-consent: withdraw failed")
					writeHireStoryProblem(w, err, "consent_failed", "could not withdraw your hire story consent")
					return
				}
				writeJSON(w, rec.View())
				return
			}
			if strings.TrimSpace(body.ConsentVersion) != hirestories.ConsentVersion {
				httpmw.ProblemJSONExtra(w, http.StatusConflict, "consent_version_mismatch",
					"The consent statement changed. Read the current statement before giving consent.",
					map[string]any{"consent_version": hirestories.ConsentVersion})
				return
			}
			rec, err := deps.Store.GrantConsent(ctx, hirestories.GrantInput{
				ProfileID: profileID, ApplicationID: applicationID,
				DisplayMode: body.DisplayMode, AllowedFields: body.AllowedFields,
			})
			if err != nil {
				util.Log(ctx).WithError(err).WithField("profile_id", profileID).Error("me/hire-story-consent: grant failed")
				writeHireStoryProblem(w, err, "consent_failed", "could not save your hire story consent")
				return
			}
			writeJSON(w, rec.View())
			return

		case http.MethodDelete:
			applicationID := strings.TrimSpace(r.PathValue("application_id"))
			if applicationID == "" {
				httpmw.ProblemJSON(w, http.StatusBadRequest, "application_id_required", "application_id is required")
				return
			}
			rec, _, err := deps.Store.WithdrawConsent(ctx, profileID, applicationID, profileID)
			if err != nil {
				util.Log(ctx).WithError(err).WithField("profile_id", profileID).Error("me/hire-story-consent: withdraw failed")
				writeHireStoryProblem(w, err, "consent_failed", "could not withdraw your hire story consent")
				return
			}
			writeJSON(w, rec.View())
			return

		default:
			w.Header().Set("Allow", "GET, PUT, DELETE")
			httpmw.ProblemJSON(w, http.StatusMethodNotAllowed, "method_not_allowed", "use GET, PUT or DELETE")
			return
		}
	}
}

// PublicHireStoriesHandler serves GET /public/hire-stories: only sealed
// stories whose consent record exists and is still active. Responses are
// uncached so a withdrawal removes the story immediately.
func PublicHireStoriesHandler(deps HireStoryDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", "GET")
			httpmw.ProblemJSON(w, http.StatusMethodNotAllowed, "method_not_allowed", "use GET")
			return
		}
		if !hireStoryStoreAvailable(deps) {
			httpmw.ProblemJSON(w, http.StatusServiceUnavailable, "unavailable", "hire stories are not available")
			return
		}
		ctx := r.Context()
		stories, err := deps.Store.PublicStories(ctx, hirestories.DefaultPublicLimit)
		if err != nil {
			util.Log(ctx).WithError(err).Error("public/hire-stories: list failed")
			httpmw.ProblemJSON(w, http.StatusBadGateway, "stories_failed", "could not load hire stories")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		_ = json.NewEncoder(w).Encode(struct {
			Stories []hirestories.PublicStory `json:"stories"`
		}{Stories: stories})
	}
}

type publishedHireStory struct {
	ID          string    `json:"id"`
	ConsentID   string    `json:"consent_id"`
	DisplayName string    `json:"display_name"`
	JobTitle    string    `json:"job_title,omitempty"`
	Employer    string    `json:"employer,omitempty"`
	Outcome     string    `json:"outcome"`
	PublishedAt time.Time `json:"published_at"`
	PublishedBy string    `json:"published_by"`
}

// AdminPublishHireStoryHandler serves POST /_admin/hire-stories/publish. It
// builds and seals a public story only from a recorded active consent id;
// the story cannot be created without that record.
func AdminPublishHireStoryHandler(deps HireStoryDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", "POST")
			httpmw.ProblemJSON(w, http.StatusMethodNotAllowed, "method_not_allowed", "use POST")
			return
		}
		if !hireStoryStoreAvailable(deps) {
			httpmw.ProblemJSON(w, http.StatusServiceUnavailable, "unavailable", "hire stories are not available")
			return
		}
		var body struct {
			ConsentID string `json:"consent_id"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&body); err != nil {
			httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_json", "request body is not valid JSON")
			return
		}
		if strings.TrimSpace(body.ConsentID) == "" {
			httpmw.ProblemJSON(w, http.StatusBadRequest, "consent_id_required", "consent_id is required to publish a hire story")
			return
		}
		actor := "admin"
		if claims := security.ClaimsFromContext(r.Context()); claims != nil {
			if subject := strings.TrimSpace(claims.Subject); subject != "" {
				actor = subject
			} else if name := strings.TrimSpace(claims.GetServiceName()); name != "" {
				actor = name
			}
		}
		story, err := deps.Store.PublishStory(r.Context(), body.ConsentID, actor)
		if err != nil {
			util.Log(r.Context()).WithError(err).Error("_admin/hire-stories/publish: failed")
			writeHireStoryProblem(w, err, "publish_failed", "could not publish the hire story")
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, publishedHireStory{
			ID: story.ID, ConsentID: story.ConsentID, DisplayName: story.DisplayName,
			JobTitle: story.JobTitle, Employer: story.Employer, Outcome: story.Outcome,
			PublishedAt: story.PublishedAt, PublishedBy: story.PublishedBy,
		})
	}
}
