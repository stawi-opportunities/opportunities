package v1

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/pkg/billing"
	"github.com/stawi-opportunities/opportunities/pkg/extraction"
	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
	"github.com/stawi-opportunities/opportunities/pkg/jobqueue"
	"github.com/stawi-opportunities/opportunities/pkg/matching"
)

// ApplyDetails is the subscriber-only payload for application instructions.
// Public GET /api/jobs/{slug} never includes how_to_apply — only has_how_to_apply.
type ApplyDetails struct {
	OpportunityID string `json:"opportunity_id"`
	Slug          string `json:"slug"`
	ApplyURL      string `json:"apply_url"`
	HowToApply    string `json:"how_to_apply,omitempty"`
	// Ended: the job has closed. Neither the link nor the instructions are sent.
	Ended bool `json:"ended,omitempty"`
	// Locked is true when the candidate is authenticated but not on an
	// active/trial plan — the body is omitted and the UI shows a paywall.
	Locked bool `json:"locked,omitempty"`
}

// ApplyDetailsReader loads the apply fields of one opportunity, how_to_apply
// included (the handler decides who reads it). An ended one carries neither
// link nor instructions.
type ApplyDetailsReader interface {
	GetApplyDetails(ctx context.Context, idOrSlug string) (ApplyDetails, error)
}

// ApplyDetailsDeps wires GET /me/opportunities/{id}/apply.
type ApplyDetailsDeps struct {
	Candidates CandidateProfileReader
	Store      ApplyDetailsReader
}

// ApplyDetailsHandler serves application instructions behind the subscription
// paywall.
//
//	GET /me/opportunities/{id}/apply
//	→ 200 { opportunity_id, slug, apply_url, how_to_apply } when active/trial
//	→ 200 { …, locked: true } without how_to_apply when free/cancelled
//	→ 200 { …, ended: true } without a link or instructions once it has closed
//	→ 404 when the opportunity is missing or was removed
func ApplyDetailsHandler(deps ApplyDetailsDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", "GET")
			httpmw.ProblemJSON(w, http.StatusMethodNotAllowed, "method_not_allowed", "use GET")
			return
		}
		ctx := r.Context()
		log := util.Log(ctx)
		profileID := httpmw.ProfileIDFromContext(ctx)
		idOrSlug := strings.TrimSpace(r.PathValue("id"))
		if idOrSlug == "" {
			httpmw.ProblemJSON(w, http.StatusBadRequest, "id_required", "opportunity id or slug is required")
			return
		}
		if deps.Store == nil || deps.Candidates == nil {
			httpmw.ProblemJSON(w, http.StatusBadGateway, "apply_details_unavailable", "apply details store is not configured")
			return
		}

		cand, err := loadCandidateByProfileID(ctx, deps.Candidates, profileID)
		if err != nil {
			log.WithError(err).WithField("profile_id", profileID).
				Error("me/apply: candidate lookup failed")
			httpmw.ProblemJSON(w, http.StatusBadGateway, "candidate_lookup_failed", "could not load candidate profile")
			return
		}

		out, err := deps.Store.GetApplyDetails(ctx, idOrSlug)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				httpmw.ProblemJSON(w, http.StatusNotFound, "not_found", "opportunity not found")
				return
			}
			log.WithError(err).WithField("id", idOrSlug).Error("me/apply: opportunity lookup failed")
			httpmw.ProblemJSON(w, http.StatusBadGateway, "opportunity_lookup_failed", "could not load opportunity")
			return
		}

		if !out.Ended && (cand == nil || !billing.Entitled(string(cand.Subscription))) {
			out.HowToApply, out.Locked = "", true
		}

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)
	}
}

// SQLApplyDetails implements ApplyDetailsReader against the shared
// opportunities table.
type SQLApplyDetails struct {
	DB *sql.DB
}

func (s *SQLApplyDetails) GetApplyDetails(ctx context.Context, idOrSlug string) (ApplyDetails, error) {
	if s == nil || s.DB == nil {
		return ApplyDetails{}, errors.New("apply details: database not configured")
	}
	// A job that ended is still found, so a page left open can say so; one a
	// moderator removed or holds is not.
	q := `
SELECT o.canonical_id, o.slug, o.apply_url, COALESCE(o.how_to_apply, ''),
       COALESCE(NULLIF(o.description_raw, ''), o.description, ''),
       COALESCE(o.attributes->>'how_to_apply_peel', ''),
       NOT ` + matching.OpenListingSQL("o") + `
  FROM opportunities o
 WHERE (o.canonical_id = $1 OR o.slug = $1)
   AND ` + matching.KeepableSQL("o") + `
 LIMIT 1`
	var (
		d            ApplyDetails
		source, mark string
	)
	if err := s.DB.QueryRowContext(ctx, q, idOrSlug).Scan(&d.OpportunityID, &d.Slug, &d.ApplyURL, &d.HowToApply,
		&source, &mark, &d.Ended); err != nil {
		return ApplyDetails{}, err
	}
	if d.Ended {
		d.ApplyURL, d.HowToApply = "", ""
		return d, nil
	}
	d.HowToApply = subscriberHowToApply(d.HowToApply, source, mark)
	return d, nil
}

// subscriberHowToApply is what a subscriber reads for a listing: the peeled
// instructions, plus, while the model peel has not handled the current text
// (no marker, pending, stale or failed), the contacts and instructions the
// deterministic peel finds in it. The public description hides those in
// every state (the api runs the same peel), so they must reach subscribers
// here or no one would see them.
func subscriberHowToApply(stored, source, mark string) string {
	stored = strings.TrimSpace(stored)
	if mark == jobqueue.PeelOK || mark == jobqueue.PeelNone {
		return stored
	}
	_, found := extraction.DeterministicPeel(source)
	found = strings.TrimSpace(found)
	switch {
	case found == "" || strings.Contains(stored, found):
		return stored
	case stored == "":
		return found
	default:
		return stored + "\n\n" + found
	}
}
