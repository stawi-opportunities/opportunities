package v1

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"strings"

	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/apps/matching/service/business/cvupload"
	"github.com/stawi-opportunities/opportunities/pkg/candidatestore"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/extraction"
	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
	"github.com/stawi-opportunities/opportunities/pkg/matching"
)

// ToolsEmbedder is the narrow embed surface job-fit needs (extraction.Extractor).
type ToolsEmbedder interface {
	Embed(ctx context.Context, text string) ([]float32, error)
}

// ToolsDeps wires free career tools (job fitness). CV ATS scoring is paid
// via POST /me/tools/ats-report only — not exposed as free /me/tools/cv-score.
type ToolsDeps struct {
	DB       *sql.DB
	Embedder ToolsEmbedder
	// Index supplies the candidate's stored match embedding when present.
	Index *matching.IndexStore
}

// JobFitHandler serves POST /me/tools/job-fit — free fitness score for a role.
// Uses vector similarity when embeddings are available, blended with keyword
// overlap for explainable signals.
//
// Body: { "job_text": "...", "opportunity_id": "optional", "title": "optional" }
func JobFitHandler(deps ToolsDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", "POST")
			httpmw.ProblemJSON(w, http.StatusMethodNotAllowed, "method_not_allowed", "use POST")
			return
		}
		ctx := r.Context()
		log := util.Log(ctx)
		candidateID := httpmw.CandidateFromContext(ctx)

		var in struct {
			JobText       string `json:"job_text"`
			OpportunityID string `json:"opportunity_id"`
			Title         string `json:"title"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil && r.ContentLength != 0 {
			httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_json", "invalid request body")
			return
		}
		jobText := strings.TrimSpace(in.JobText)
		oppID := strings.TrimSpace(in.OpportunityID)
		if jobText == "" && oppID != "" && deps.DB != nil {
			var title, desc sql.NullString
			err := deps.DB.QueryRowContext(ctx, `
SELECT COALESCE(title,''), COALESCE(description,'') FROM opportunities
WHERE canonical_id = $1 OR slug = $1 LIMIT 1`, oppID).Scan(&title, &desc)
			if err == nil {
				jobText = strings.TrimSpace(title.String + "\n\n" + stripHTMLLite(desc.String))
				if in.Title == "" {
					in.Title = title.String
				}
			}
		}
		if len(jobText) < 40 {
			httpmw.ProblemJSON(w, http.StatusBadRequest, "job_text_required",
				"paste a job description (or pass opportunity_id) of at least ~40 characters")
			return
		}

		profileText := loadProfileText(ctx, deps.DB, candidateID)
		fit := heuristicJobFit(profileText, jobText, in.Title)
		kwScore := fit.Score

		// Vector path: candidate index embedding × job embedding (stored or live).
		if vec, method, ok := vectorJobFit(ctx, deps, candidateID, oppID, jobText); ok {
			// Blend: 70% vector similarity, 30% keyword score for explainability.
			blended := int(math.Round(0.70*float64(vec) + 0.30*float64(kwScore)))
			if blended > 100 {
				blended = 100
			}
			fit.Score = blended
			fit.Label = fitLabel(blended)
			fit.Method = method
			fit.VectorScore = &vec
			fit.KeywordScore = &kwScore
			fit.Signals = append([]string{"Semantic similarity (AI embeddings) used"}, fit.Signals...)
			if blended >= 65 && (len(fit.Suggestions) == 0 || fit.Suggestions[0] != "Strong fit — apply with a short note highlighting the shared keywords") {
				// Prefer a semantic-aware suggestion when vector path lifted score.
				if kwScore < 65 {
					fit.Suggestions = append([]string{
						"Strong semantic fit — tailor the first bullet of your summary to this role and apply",
					}, fit.Suggestions...)
				}
			}
		} else {
			fit.Method = "keywords"
			fit.KeywordScore = &kwScore
		}

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(fit)
		log.WithField("candidate_id", candidateID).WithField("score", fit.Score).
			WithField("method", fit.Method).Debug("tools/job-fit: scored")
	}
}

// JobFitResult is the free job-fitness tool response.
type JobFitResult struct {
	Score        int      `json:"score"`
	Label        string   `json:"label"`
	Signals      []string `json:"signals"`
	Suggestions  []string `json:"suggestions"`
	Title        string   `json:"title,omitempty"`
	Method       string   `json:"method,omitempty"` // "keywords" | "vector+stored" | "vector+live"
	VectorScore  *int     `json:"vector_score,omitempty"`
	KeywordScore *int     `json:"keyword_score,omitempty"`
	// MatchedKeywords are significant job terms present in the candidate's
	// CV/profile text, in the order they appear in the listing. MissingKeywords
	// are significant job terms not found in the CV text: gaps to check before
	// applying (only claim skills that are genuinely held).
	MatchedKeywords []string `json:"matched_keywords,omitempty"`
	MissingKeywords []string `json:"missing_keywords,omitempty"`
}

func fitLabel(score int) string {
	switch {
	case score >= 65:
		return "strong"
	case score >= 40:
		return "moderate"
	default:
		return "weak"
	}
}

// vectorJobFit returns a 0–100 semantic score when both vectors are available.
func vectorJobFit(
	ctx context.Context,
	deps ToolsDeps,
	candidateID, opportunityID, jobText string,
) (score int, method string, ok bool) {
	candVec := candidateEmbedding(ctx, deps, candidateID)
	if len(candVec) == 0 {
		return 0, "", false
	}

	// Prefer stored opportunity embedding when opportunity_id is known.
	if opportunityID != "" && deps.DB != nil {
		if oppVec, err := loadOpportunityEmbedding(ctx, deps.DB, opportunityID); err == nil && len(oppVec) == len(candVec) {
			sim := cosineSim(candVec, oppVec)
			return int(math.Round(sim * 100)), "vector+stored", true
		}
	}

	// Live-embed job text as a document, like the index (no prefix).
	if deps.Embedder == nil {
		return 0, "", false
	}
	jobVec, err := deps.Embedder.Embed(ctx, truncateRunes(jobText, 1800))
	if err != nil || len(jobVec) == 0 || len(jobVec) != len(candVec) {
		util.Log(ctx).WithError(err).Debug("tools/job-fit: live embed failed")
		return 0, "", false
	}
	sim := cosineSim(candVec, jobVec)
	return int(math.Round(sim * 100)), "vector+live", true
}

func candidateEmbedding(ctx context.Context, deps ToolsDeps, candidateID string) []float32 {
	if deps.Index != nil {
		if idx, err := deps.Index.Get(ctx, candidateID); err == nil && idx != nil && len(idx.Embedding) > 0 {
			return idx.Embedding
		}
	}
	// Fallback: embed profile text live.
	if deps.Embedder == nil || deps.DB == nil {
		return nil
	}
	profile := loadProfileText(ctx, deps.DB, candidateID)
	if len(profile) < 40 {
		return nil
	}
	vec, err := deps.Embedder.Embed(ctx, matching.SeekerQueryInstruction+truncateRunes(profile, 1800))
	if err != nil {
		return nil
	}
	return vec
}

func loadOpportunityEmbedding(ctx context.Context, db *sql.DB, idOrSlug string) ([]float32, error) {
	var embText string
	err := db.QueryRowContext(ctx, `
SELECT embedding::text FROM opportunities
WHERE (canonical_id = $1 OR slug = $1) AND embedding IS NOT NULL
LIMIT 1`, idOrSlug).Scan(&embText)
	if err != nil {
		return nil, err
	}
	vec := matching.ParseVectorLiteral(embText)
	if len(vec) == 0 {
		return nil, sql.ErrNoRows
	}
	return vec, nil
}

func cosineSim(a, b []float32) float64 {
	if len(a) == 0 || len(a) != len(b) {
		return 0
	}
	var dot, na, nb float64
	for i := range a {
		af, bf := float64(a[i]), float64(b[i])
		dot += af * bf
		na += af * af
		nb += bf * bf
	}
	if na == 0 || nb == 0 {
		return 0
	}
	sim := dot / (math.Sqrt(na) * math.Sqrt(nb))
	// Clamp to [0,1] for display (cosine can be slightly negative).
	if sim < 0 {
		return 0
	}
	if sim > 1 {
		return 1
	}
	return sim
}

func heuristicJobFit(profile, job, title string) JobFitResult {
	p := strings.ToLower(profile)
	j := strings.ToLower(job)
	if p == "" {
		return JobFitResult{
			Score: 0, Label: "weak", Method: "keywords",
			Signals:     []string{"No profile text — upload a CV for a better score"},
			Suggestions: []string{"Upload your CV in Preferences", "Set a target job title"},
			Title:       title,
		}
	}
	pTokens := significantTokens(p)
	jobTokens := significantTokenList(j)
	if len(jobTokens) == 0 {
		return JobFitResult{Score: 0, Label: "weak", Method: "keywords", Title: title}
	}
	hits := 0
	matched := make([]string, 0, 8)
	missing := make([]string, 0, 8)
	for _, t := range jobTokens {
		if pTokens[t] {
			hits++
			if len(matched) < 8 {
				matched = append(matched, t)
			}
			continue
		}
		if len(missing) < 8 {
			missing = append(missing, t)
		}
	}
	ratio := float64(hits) / float64(len(jobTokens))
	score := int(ratio * 100)
	if score > 100 {
		score = 100
	}
	titleHits := 0
	for _, w := range strings.Fields(strings.ToLower(title)) {
		if len(w) >= 4 && pTokens[w] {
			titleHits++
		}
	}
	if titleHits > 0 {
		score = minInt(100, score+10*titleHits)
	}

	var signals []string
	if len(matched) > 0 {
		signals = append(signals, "Shared keywords: "+strings.Join(matched, ", "))
	}
	if titleHits > 0 {
		signals = append(signals, "Target title words appear in your profile")
	}
	if score < 40 {
		signals = append(signals, "Low keyword overlap — tailor your CV to this posting")
	}

	var suggestions []string
	if score < 65 {
		suggestions = append(suggestions,
			"Mirror exact skill phrases from the job into your Skills section — only where they are true",
			"Quantify impact in recent roles (metrics, scale, outcomes)",
		)
	} else {
		suggestions = append(suggestions,
			"Strong fit — apply with a short note highlighting the shared keywords",
		)
	}

	return JobFitResult{
		Score: score, Label: fitLabel(score), Method: "keywords",
		Signals: signals, Suggestions: suggestions, Title: title,
		MatchedKeywords: matched, MissingKeywords: missing,
	}
}

// significantTokens returns the unique significant terms in s.
func significantTokens(s string) map[string]bool {
	list := significantTokenList(s)
	out := make(map[string]bool, len(list))
	for _, t := range list {
		out[t] = true
	}
	return out
}

// significantTokenList returns the unique significant terms in s in first
// appearance order. It is deterministic so match/gap keyword lists do not
// change between identical requests.
func significantTokenList(s string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, 12)
	for _, w := range strings.Fields(strings.ToLower(s)) {
		w = strings.Trim(w, ".,;:()[]{}\"'`“”‘’")
		if len([]rune(w)) < 4 || jobFitFiller[w] || seen[w] {
			continue
		}
		seen[w] = true
		out = append(out, w)
	}
	return out
}

// jobFitFiller are words that carry no qualification signal in a job advert
// or a CV summary. Kept as a map so token order stays deterministic.
var jobFitFiller = map[string]bool{
	"with": true, "from": true, "that": true, "this": true, "have": true, "will": true,
	"your": true, "their": true, "about": true, "into": true, "over": true, "under": true,
	"than": true, "then": true, "them": true, "were": true, "been": true, "being": true,
	"also": true, "such": true, "more": true, "most": true, "other": true, "some": true,
	"role": true, "team": true, "work": true, "working": true, "experience": true,
	"years": true, "using": true,
	// Common advert boilerplate; not evidence of a qualification.
	"looking": true, "hiring": true, "need": true, "needs": true, "needed": true,
	"skilled": true, "skills": true, "requirements": true, "responsibilities": true,
	"benefits": true, "apply": true, "applicants": true, "candidate": true,
	"candidates": true, "company": true, "position": true, "opportunity": true,
	"required": true, "preferred": true, "join": true, "must": true, "ability": true,
	"knows": true, "knowledge": true, "strong": true, "excellent": true, "good": true,
	"great": true, "least": true, "plus": true, "bonus": true, "qualification": true,
	"qualifications": true, "duties": true, "responsible": true, "including": true,
	"across": true, "within": true, "where": true, "while": true, "which": true,
	"what": true, "when": true, "would": true, "should": true, "could": true,
	"able": true, "include": true, "includes": true, "included": true,
}

func loadCVForScore(ctx context.Context, db *sql.DB, candidateID string) (string, *extraction.CVFields) {
	fields := &extraction.CVFields{}
	var title, bio, skills sql.NullString
	_ = db.QueryRowContext(ctx, `
SELECT COALESCE(current_title,''), COALESCE(bio,''),
       COALESCE(array_to_string(strong_skills, ', '),'')
FROM candidate_profiles WHERE `+domain.CandidateKeyWhere+` `+domain.CandidateKeyPick, candidateID).Scan(&title, &bio, &skills)
	fields.CurrentTitle = title.String
	fields.Bio = bio.String
	if skills.String != "" {
		fields.StrongSkills = splitCSV(skills.String)
	}
	// The jobs and schools on the CV page: without them the report says the CV
	// has no dated experience.
	pf, _, err := candidatestore.GetProfileFields(ctx, db, candidateID)
	switch {
	case err == nil:
		hub := cvupload.FieldsFromProfile(pf)
		fields.WorkHistory, fields.EducationHistory = hub.WorkHistory, hub.EducationHistory
	case !errors.Is(err, candidatestore.ErrProfileNotFound):
		util.Log(ctx).WithError(err).WithField("candidate_id", candidateID).Warn("cv score: work history unread")
	}
	var summary sql.NullString
	_ = db.QueryRowContext(ctx, `
SELECT COALESCE(summary_text,'') FROM candidate_placement_profiles WHERE candidate_id = $1
ORDER BY updated_at DESC NULLS LAST LIMIT 1`, candidateID).Scan(&summary)
	if summary.String != "" {
		return summary.String, fields
	}
	return strings.TrimSpace(strings.Join([]string{title.String, bio.String, skills.String}, "\n")), fields
}

func loadProfileText(ctx context.Context, db *sql.DB, candidateID string) string {
	if db == nil {
		return ""
	}
	text, _ := loadCVForScore(ctx, db, candidateID)
	return text
}

func splitCSV(s string) []string {
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

func stripHTMLLite(s string) string {
	var b strings.Builder
	inTag := false
	for _, r := range s {
		switch {
		case r == '<':
			inTag = true
		case r == '>':
			inTag = false
			b.WriteByte(' ')
		case !inTag:
			b.WriteRune(r)
		}
	}
	return b.String()
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
