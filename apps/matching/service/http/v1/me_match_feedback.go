package v1

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"

	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/pkg/candidatestore"
	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
	"github.com/stawi-opportunities/opportunities/pkg/matching"
	"github.com/stawi-opportunities/opportunities/pkg/telemetry"
)

// MatchFeedbackStore is what the match feedback handler needs
// (*matching.FeedbackStore in production).
type MatchFeedbackStore interface {
	Put(ctx context.Context, in matching.FeedbackInput) (matching.FeedbackResult, error)
	Delete(ctx context.Context, candidateID, opportunityID string) (matching.FeedbackResult, error)
	Get(ctx context.Context, candidateID string, opportunityIDs []string) (map[string]matching.Feedback, error)
}

// MatchFeedbackDeps bundles the handler's inputs.
type MatchFeedbackDeps struct {
	Store MatchFeedbackStore
	// Seekers loads the seeker profile (candidatestore.LoadSeekerProfile),
	// so the avoid list the seeker is told about leaves out the countries
	// they state, as matching does. Nil reports the stored list.
	Seekers func(ctx context.Context, candidateID string) (*matching.SeekerProfile, error)
	// Rematch matches the seeker again after the location nudge changed, so
	// listings it kept out come back (and ones it now keeps out go). It must
	// not block: production runs it on the worker pool. Nil skips it.
	Rematch func(ctx context.Context, candidateID string)
	// Recommendations clears a pending recommendation when the candidate
	// rejects that job as not for me (optional).
	Recommendations PendingRecommendationReleaser
}

// effectiveAvoid is the feedback-derived avoid list as matching applies it
// (stated home and acceptable countries removed) and whether it changed.
func effectiveAvoid(ctx context.Context, deps MatchFeedbackDeps, candidateID string, res matching.FeedbackResult) ([]string, bool) {
	if deps.Seekers == nil || !res.AvoidChanged {
		return nonNil(res.AvoidCountries), res.AvoidChanged
	}
	p, err := deps.Seekers(ctx, candidateID)
	if err != nil || p == nil {
		if err != nil {
			util.Log(ctx).WithError(err).WithField("candidate_id", candidateID).
				Warn("me/match-feedback: seeker profile unavailable; reporting the stored avoid list")
		}
		return nonNil(res.AvoidCountries), res.AvoidChanged
	}
	after := candidatestore.AvoidableCountries(p, res.AvoidCountries)
	before := candidatestore.AvoidableCountries(p, res.AvoidBefore)
	return nonNil(after), !slices.Equal(sortedCopy(after), sortedCopy(before))
}

func sortedCopy(s []string) []string {
	out := slices.Clone(s)
	slices.Sort(out)
	return out
}

type matchFeedbackBody struct {
	Vote       string `json:"vote"`
	Reason     string `json:"reason"`
	ReasonText string `json:"reason_text"`
	Source     string `json:"source"`
}

type matchFeedbackResp struct {
	Feedback *matching.Feedback `json:"feedback"`
	// AvoidCountries is the seeker's feedback-derived "fewer on-site roles
	// here" list after the change; AvoidChanged says it moved, so the UI
	// can tell the seeker their preference was nudged.
	AvoidCountries []string `json:"avoid_countries"`
	AvoidChanged   bool     `json:"avoid_changed"`
}

type matchFeedbackListResp struct {
	Items map[string]matching.Feedback `json:"items"`
}

// MatchFeedbackHandler serves the signed-in seeker's match feedback:
//
//	GET    /me/match-feedback?ids=a,b,c          their votes on these listings
//	PUT    /me/match-feedback/{opportunity_id}   record a vote (last vote wins)
//	DELETE /me/match-feedback/{opportunity_id}   clear it (undo)
//
// PUT body: {"vote":"good"|"not_for_me","reason":"wrong_level"|…,
// "reason_text":"…","source":"shortlist"|"listing"}. A not-for-me vote hides
// the listing from the shortlist and digests at once.
func MatchFeedbackHandler(deps MatchFeedbackDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if deps.Store == nil {
			httpmw.ProblemJSON(w, http.StatusServiceUnavailable, "feedback_unavailable", "match feedback is not available")
			return
		}
		switch r.Method {
		case http.MethodGet:
			matchFeedbackList(deps, w, r)
		case http.MethodPut:
			matchFeedbackPut(deps, w, r)
		case http.MethodDelete:
			matchFeedbackDelete(deps, w, r)
		default:
			w.Header().Set("Allow", "GET, PUT, DELETE")
			httpmw.ProblemJSON(w, http.StatusMethodNotAllowed, "method_not_allowed", "use GET, PUT or DELETE")
		}
	}
}

func matchFeedbackList(deps MatchFeedbackDeps, w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	candidateID := httpmw.CandidateFromContext(ctx)
	var ids []string
	seen := map[string]bool{}
	for _, raw := range r.URL.Query()["ids"] {
		for _, id := range strings.Split(raw, ",") {
			if id = strings.TrimSpace(id); id != "" && !seen[id] {
				seen[id] = true
				ids = append(ids, id)
			}
		}
	}
	if len(ids) > matching.MaxFeedbackLookup {
		httpmw.ProblemJSON(w, http.StatusBadRequest, "too_many_ids", "ask for at most 100 listings at a time")
		return
	}
	items, err := deps.Store.Get(ctx, candidateID, ids)
	if err != nil {
		util.Log(ctx).WithError(err).WithField("candidate_id", candidateID).Error("me/match-feedback: read failed")
		httpmw.ProblemJSON(w, http.StatusBadGateway, "feedback_read_failed", "could not load your feedback")
		return
	}
	writeJSON(w, matchFeedbackListResp{Items: items})
}

func matchFeedbackPut(deps MatchFeedbackDeps, w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	candidateID := httpmw.CandidateFromContext(ctx)
	oppID := strings.TrimSpace(r.PathValue("opportunity_id"))
	if oppID == "" {
		httpmw.ProblemJSON(w, http.StatusBadRequest, "opportunity_id_required", "opportunity_id is required in the path")
		return
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 4*1024))
	if err != nil {
		httpmw.ProblemJSON(w, http.StatusBadRequest, "body_read_failed", "could not read request body")
		return
	}
	var body matchFeedbackBody
	if err := json.Unmarshal(raw, &body); err != nil {
		httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_json", "request body is not valid JSON")
		return
	}
	in := matching.FeedbackInput{CandidateID: candidateID, OpportunityID: oppID, Vote: body.Vote,
		Reason: body.Reason, ReasonText: body.ReasonText, Source: body.Source}
	if err := in.Normalize(); err != nil {
		httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_feedback", strings.TrimPrefix(err.Error(), matching.ErrFeedbackInvalid.Error()+": "))
		return
	}
	res, err := deps.Store.Put(ctx, in)
	switch {
	case errors.Is(err, matching.ErrListingNotFound):
		httpmw.ProblemJSON(w, http.StatusNotFound, "listing_not_found", "no such listing")
		return
	case errors.Is(err, matching.ErrFeedbackInvalid):
		httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_feedback", "invalid feedback")
		return
	case err != nil:
		util.Log(ctx).WithError(err).WithField("candidate_id", candidateID).WithField("opportunity_id", oppID).
			Error("me/match-feedback: record failed")
		httpmw.ProblemJSON(w, http.StatusBadGateway, "feedback_write_failed", "could not save your feedback")
		return
	}
	telemetry.RecordMatchFeedback(in.Vote, in.Reason, in.Source)
	if in.Vote == matching.VoteNotForMe {
		releasePendingRecommendation(ctx, deps.Recommendations, candidateID, oppID, matching.RecommendationReleased, "not_for_me")
	}
	avoid, changed := effectiveAvoid(ctx, deps, candidateID, res)
	if changed {
		util.Log(ctx).WithField("candidate_id", candidateID).WithField("avoid_countries", avoid).
			Info("me/match-feedback: location preference nudged by wrong-location votes")
		if deps.Rematch != nil {
			deps.Rematch(ctx, candidateID)
		}
	}
	writeJSON(w, matchFeedbackResp{Feedback: res.Feedback, AvoidCountries: avoid, AvoidChanged: changed})
}

func matchFeedbackDelete(deps MatchFeedbackDeps, w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	candidateID := httpmw.CandidateFromContext(ctx)
	oppID := strings.TrimSpace(r.PathValue("opportunity_id"))
	if oppID == "" {
		httpmw.ProblemJSON(w, http.StatusBadRequest, "opportunity_id_required", "opportunity_id is required in the path")
		return
	}
	res, err := deps.Store.Delete(ctx, candidateID, oppID)
	if err != nil {
		util.Log(ctx).WithError(err).WithField("candidate_id", candidateID).WithField("opportunity_id", oppID).
			Error("me/match-feedback: clear failed")
		httpmw.ProblemJSON(w, http.StatusBadGateway, "feedback_write_failed", "could not undo your feedback")
		return
	}
	telemetry.RecordMatchFeedbackUndo()
	avoid, changed := effectiveAvoid(ctx, deps, candidateID, res)
	if changed && deps.Rematch != nil {
		deps.Rematch(ctx, candidateID)
	}
	writeJSON(w, matchFeedbackResp{AvoidCountries: avoid, AvoidChanged: changed})
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}
