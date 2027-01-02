package handlers

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/apps/ats/service/business"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/models"
	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
)

// InternalHiresHandler serves GET /_internal/hires?profile_id= for the
// service-tradeflow account: hired candidates across the employer's owned
// Stawi CV Hire workspaces. Authentication is applied by the route wrapper
// (RequireServiceCaller); the caller is never trusted for another profile
// beyond the owner check performed by HiresForOwner.
type InternalHiresHandler struct {
	Service *business.Service
}

func (h InternalHiresHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	profileID := strings.TrimSpace(r.URL.Query().Get("profile_id"))
	if profileID == "" {
		httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_request", "profile_id is required")
		return
	}
	if h.Service == nil {
		httpmw.ProblemJSON(w, http.StatusServiceUnavailable, "unavailable", "hire lookup is not configured")
		return
	}
	rows, err := h.Service.HiresForOwner(r.Context(), profileID)
	if err != nil {
		switch {
		case errors.Is(err, models.ErrInvalid):
			httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_request", "profile_id is required")
		case errors.Is(err, models.ErrUnavailable):
			httpmw.ProblemJSON(w, http.StatusServiceUnavailable, "unavailable", "hire lookup is unavailable")
		default:
			util.Log(r.Context()).WithError(err).Warn("ats: internal hires read failed")
			httpmw.ProblemJSON(w, http.StatusInternalServerError, "internal_error", "could not read hires")
		}
		return
	}
	if rows == nil {
		rows = []models.HiredCandidateDTO{}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"hires": rows})
}
