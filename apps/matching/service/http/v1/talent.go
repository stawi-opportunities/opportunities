package v1

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
)

// Consented talent: candidates who opted in to being suggested to
// employers in Stawi CV Hire (candidate_profiles.employer_discoverable).
// The candidate controls the opt-in with GET/PUT /me/employer-discovery;
// the ATS service lists the opted-in pool for a job with
// GET /_internal/talent and re-checks one candidate's consent with
// GET /_internal/talent/consent before adding them to a pipeline. A
// candidate who never opted in, or withdrew, is never returned.

// EmployerDiscovery is the candidate's opt-in state.
type EmployerDiscovery struct {
	Discoverable bool       `json:"discoverable"`
	Since        *time.Time `json:"since,omitempty"`
}

// EmployerDiscoveryHandler serves GET and PUT /me/employer-discovery for the
// signed-in candidate. PUT {"discoverable": true} opts in (the time is
// recorded as the consent); false withdraws it.
func EmployerDiscoveryHandler(db *sql.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if db == nil {
			httpmw.ProblemJSON(w, http.StatusServiceUnavailable, "unavailable", "database not configured")
			return
		}
		ctx := r.Context()
		profileID := httpmw.ProfileIDFromContext(ctx)
		switch r.Method {
		case http.MethodGet:
		case http.MethodPut:
			var body struct {
				Discoverable *bool `json:"discoverable"`
			}
			if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&body); err != nil || body.Discoverable == nil {
				httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_body", `body must be {"discoverable": true|false}`)
				return
			}
			res, err := db.ExecContext(ctx, `
UPDATE candidate_profiles SET
  employer_discoverable = $2,
  employer_discoverable_at = CASE WHEN $2 THEN COALESCE(employer_discoverable_at, NOW()) ELSE NULL END,
  updated_at = NOW()
WHERE profile_id = $1 AND deleted_at IS NULL`, profileID, *body.Discoverable)
			if err != nil {
				util.Log(ctx).WithError(err).Error("me/employer-discovery: update")
				httpmw.ProblemJSON(w, http.StatusBadGateway, "update_failed", "could not save the preference")
				return
			}
			if n, _ := res.RowsAffected(); n == 0 {
				httpmw.ProblemJSON(w, http.StatusNotFound, "not_found", "create your profile first")
				return
			}
		default:
			w.Header().Set("Allow", "GET, PUT")
			httpmw.ProblemJSON(w, http.StatusMethodNotAllowed, "method_not_allowed", "use GET or PUT")
			return
		}
		out, err := consentOf(ctx, db, profileID)
		if err != nil {
			util.Log(ctx).WithError(err).Error("me/employer-discovery: read")
			httpmw.ProblemJSON(w, http.StatusBadGateway, "read_failed", "could not read the preference")
			return
		}
		writeJSON(w, out)
	}
}

func consentOf(ctx context.Context, db *sql.DB, profileID string) (EmployerDiscovery, error) {
	var out EmployerDiscovery
	err := db.QueryRowContext(ctx, `
SELECT employer_discoverable, employer_discoverable_at FROM candidate_profiles
WHERE profile_id = $1 AND deleted_at IS NULL ORDER BY created_at LIMIT 1`, profileID).
		Scan(&out.Discoverable, &out.Since)
	if errors.Is(err, sql.ErrNoRows) {
		return EmployerDiscovery{}, nil
	}
	if !out.Discoverable {
		out.Since = nil
	}
	return out, err
}

// TalentHit is one consented candidate for a job.
type TalentHit struct {
	ProfileID   string    `json:"profile_id"`
	CandidateID string    `json:"candidate_id"`
	Score       float32   `json:"score"`
	Summary     string    `json:"summary"`
	ConsentedAt time.Time `json:"consented_at"`
}

const (
	talentDefaultLimit = 20
	talentMaxLimit     = 50
	// talentPool bounds how many recently active opted-in candidates are
	// ranked for one query.
	talentPool = 500
)

// TalentSearchHandler serves GET /_internal/talent?q=<job text>&limit=N:
// opted-in, active candidates ranked by how many job keywords their title,
// skills and bio share. Service callers only (the ATS).
func TalentSearchHandler(db *sql.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if db == nil {
			httpmw.ProblemJSON(w, http.StatusServiceUnavailable, "unavailable", "database not configured")
			return
		}
		ctx := r.Context()
		limit := talentDefaultLimit
		if v, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && v > 0 {
			limit = min(v, talentMaxLimit)
		}
		q := r.URL.Query().Get("q")
		if len(q) > 20000 {
			q = q[:20000]
		}
		hits, err := searchTalent(ctx, db, q, limit)
		if err != nil {
			util.Log(ctx).WithError(err).Error("_internal/talent: search")
			httpmw.ProblemJSON(w, http.StatusBadGateway, "search_failed", "could not search talent")
			return
		}
		writeJSON(w, map[string]any{"talent": hits})
	}
}

// TalentConsentHandler serves GET /_internal/talent/consent?profile_id=:
// whether the profile is opted in to employer discovery now.
func TalentConsentHandler(db *sql.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if db == nil {
			httpmw.ProblemJSON(w, http.StatusServiceUnavailable, "unavailable", "database not configured")
			return
		}
		profileID := strings.TrimSpace(r.URL.Query().Get("profile_id"))
		if profileID == "" {
			httpmw.ProblemJSON(w, http.StatusBadRequest, "profile_id_required", "profile_id is required")
			return
		}
		out, err := consentOf(r.Context(), db, profileID)
		if err != nil {
			util.Log(r.Context()).WithError(err).Error("_internal/talent/consent: read")
			httpmw.ProblemJSON(w, http.StatusBadGateway, "read_failed", "could not read consent")
			return
		}
		writeJSON(w, out)
	}
}

func searchTalent(ctx context.Context, db *sql.DB, query string, limit int) ([]TalentHit, error) {
	rows, err := db.QueryContext(ctx, `
SELECT id, COALESCE(NULLIF(profile_id, ''), id), COALESCE(name, ''), COALESCE(current_title, ''),
       COALESCE(array_to_string(skills, ' '), ''), COALESCE(bio, ''), employer_discoverable_at
FROM candidate_profiles
WHERE employer_discoverable AND employer_discoverable_at IS NOT NULL
  AND deleted_at IS NULL AND status IN ('active', 'unverified')
ORDER BY updated_at DESC NULLS LAST
LIMIT $1`, talentPool)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	tokens := keywordTokens(query)
	var hits []TalentHit
	for rows.Next() {
		var id, profileID, name, title, skills, bio string
		var since time.Time
		if err := rows.Scan(&id, &profileID, &name, &title, &skills, &bio, &since); err != nil {
			return nil, err
		}
		score := keywordScore(tokens, strings.ToLower(title+" "+skills+" "+bio))
		if len(tokens) > 0 && score == 0 {
			continue
		}
		summary := title
		if name != "" {
			summary = name
			if title != "" {
				summary += " — " + title
			}
		}
		if r := []rune(summary); len(r) > 200 {
			summary = string(r[:200]) + "…"
		}
		hits = append(hits, TalentHit{
			ProfileID: profileID, CandidateID: id, Score: score, Summary: summary, ConsentedAt: since,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	sort.SliceStable(hits, func(i, j int) bool { return hits[i].Score > hits[j].Score })
	if len(hits) > limit {
		hits = hits[:limit]
	}
	return hits, nil
}

// keywordTokens is the distinct lower-case words of s with 3+ letters.
func keywordTokens(s string) []string {
	seen := map[string]bool{}
	var out []string
	for _, p := range strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '+' && r != '#'

	}) {
		if len(p) >= 3 && !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	return out
}

// keywordScore is the share of tokens found in doc (1 when no tokens).
func keywordScore(tokens []string, doc string) float32 {
	if len(tokens) == 0 {
		return 1
	}
	hit := 0
	for _, t := range tokens {
		if strings.Contains(doc, t) {
			hit++
		}
	}
	return float32(hit) / float32(len(tokens))
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}
