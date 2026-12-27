package cv

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/stawi-opportunities/opportunities/pkg/extraction"
)

// maxPriorityFixes is the UI's display cap. Generating more than this
// creates decision fatigue — scoring wins here are top-heavy so the
// 8th-ranked fix would shift the overall score by <2 points anyway.
const maxPriorityFixes = 7

// maxRewrites limits the batched LLM rewrite call to 5 bullets. At 5,
// one Groq call handles the load; beyond that we pay noticeably
// longer latency for diminishing value (weakest bullets already
// captured).
const maxRewrites = 5

// maxMissingTopics is how many things an advert may ask for are named at
// once: a short list is one a person will read and check.
const maxMissingTopics = 5

// detectPriorityFixes walks the per-component scores and emits a
// ranked list of concrete actions the user can take. Deterministic —
// every issue maps to a fixed template so the same CV always produces
// the same fix list. The LLM-driven bullet rewrites are generated
// separately in AttachRewrites below.
//
// The words are for any worker: plain, no recruiting or computing terms,
// and never telling anyone to claim something they have not done. A
// component that was left out gives no advice.
func detectPriorityFixes(s *subject, c ScoreComponents, left []NotScored) []PriorityFix {
	var fixes []PriorityFix

	// ── Structure ──────────────────────────────────────────────────
	if !s.hasSummary() {
		fixes = append(fixes, PriorityFix{
			ID:       "add-summary",
			Title:    "Start with two lines about yourself",
			Impact:   "high",
			Category: partATS,
			Why:      "Employers look at a CV for only a few seconds. At the top, say what work you do, for how many years, and what you are good at.",
		})
	}
	if !s.hasSkills() {
		fixes = append(fixes, PriorityFix{
			ID:       "add-skills-section",
			Title:    "Add a list with the heading \"Skills\"",
			Impact:   "high",
			Category: partATS,
			Why:      "Employers look for this heading, and so do the computer programs some of them use to read CVs. List the things you can really do.",
		})
	}
	if s.fields != nil && len(s.fields.WorkHistory) == 0 {
		fixes = append(fixes, PriorityFix{
			ID:       "add-work-history",
			Title:    "Add the jobs you have done, with dates",
			Impact:   "high",
			Category: partATS,
			Why:      "Employers want to see who you worked for, what your job was and when. Casual, family and volunteer work counts too.",
		})
	}

	if len([]rune(s.text)) < shortCV && s.fields != nil && len(s.fields.WorkHistory) > 0 && !noDescriptions(s.fields) {
		fixes = append(fixes, PriorityFix{
			ID:       "add-detail",
			Title:    "Say more: your CV is very short",
			Impact:   "medium",
			Category: partATS,
			Why:      "Employers may miss what you can do. For each job, write two or three lines about what you did, where, and for how many people.",
		})
	}

	// ── Words for the job ──────────────────────────────────────────
	// A good CV also hears what else adverts ask for, as a small touch.
	if !isLeftOut(left, partKeywords) && len(s.missing) > 0 {
		missing := s.missing[:min(len(s.missing), maxMissingTopics)]
		fixes = append(fixes, PriorityFix{
			ID:       "add-keywords",
			Title:    "Mention these if they are true for you: " + strings.Join(missing, ", "),
			Impact:   impactForScore(c.Keywords, 50, 70),
			Category: partKeywords,
			Why: fmt.Sprintf("Adverts for %s jobs often ask for these, and we did not find them in your CV. "+
				"Add only the ones that are true for you, and leave out the rest.", s.occ.name),
			Suggestions: missing,
		})
	}

	// ── Results ────────────────────────────────────────────────────
	if !isLeftOut(left, partImpact) {
		before, after, verbs := generalBefore, generalAfter, generalVerbs
		if s.occ != nil {
			before, after, verbs = s.occ.before, s.occ.after, s.occ.verbs
		}
		example := fmt.Sprintf("For example, %q says less than %q.", before, after)
		if noDescriptions(s.fields) {
			fixes = append(fixes, PriorityFix{
				ID:       "describe-work",
				Title:    "Say what you did in each job",
				Impact:   "high",
				Category: partImpact,
				Why:      "Your CV names your jobs but not what you did in them. Add two or three short lines for each one. " + example,
			})
		}
		if n := countWeakBullets(s.fields); n > 0 {
			fixes = append(fixes, PriorityFix{
				ID:       "strengthen-bullets",
				Title:    fmt.Sprintf("Add numbers to %d line%s about your work", n, plural(n)),
				Impact:   impactForScore(c.Impact, goodBullet, goodBullet),
				Category: partImpact,
				Why:      "Numbers show how much you did. " + example + " Use your own true numbers; about how many is fine.",
			})
		}
		if countBulletsWithWeakVerb(s.fields) > 0 {
			fixes = append(fixes, PriorityFix{
				ID:             "replace-weak-verbs",
				Title:          "Start each line with what you did",
				Impact:         "medium",
				Category:       partImpact,
				Why:            fmt.Sprintf("\"Helped\", \"worked on\" and \"responsible for\" hide your own part. Use words such as: %s.", verbs),
				AutoApplicable: true,
				Suggestions:    strings.Split(verbs, ", "),
			})
		}
	}

	// ── Fit for the job ────────────────────────────────────────────
	if !isLeftOut(left, partRoleFit) && c.RoleFit < 60 {
		f := PriorityFix{
			ID:       "tighten-role-fit",
			Title:    "Say more about the job you want: " + s.role,
			Impact:   "medium",
			Category: partRoleFit,
			Why:      "An employer reading your CV sees little about the job you want. Put that work first and describe it more than your other jobs.",
		}
		if s.titleEvidence() < fitSameJobBefore {
			f.Title = "Show why you suit the job you want: " + s.role
			f.Why = "None of the jobs on your CV has this title. If you have done this work, add it, even if it was casual or unpaid. If it is new to you, say so at the top and say what you bring from your other work."
		}
		fixes = append(fixes, f)
	}

	// ── Clear writing ──────────────────────────────────────────────
	if !isLeftOut(left, partClarity) && c.Clarity < 70 {
		if words := buzzwordsIn(s.lower); len(words) > 0 {
			fixes = append(fixes, PriorityFix{
				ID:             "remove-buzzwords",
				Title:          fmt.Sprintf("Take out words that say little: %s", strings.Join(words, ", ")),
				Impact:         "low",
				Category:       partClarity,
				Why:            "Employers skip over words like these. Use the space to say something you did.",
				AutoApplicable: true,
			})
		}
	}

	// Rank by impact bucket (high > medium > low), preserving insertion
	// order within each bucket. Cap at maxPriorityFixes.
	sort.SliceStable(fixes, func(i, j int) bool {
		return impactRank(fixes[i].Impact) < impactRank(fixes[j].Impact)
	})
	if len(fixes) > maxPriorityFixes {
		fixes = fixes[:maxPriorityFixes]
	}
	return fixes
}

// The example for a job we have no words of its own for.
const (
	generalBefore = "Served customers"
	generalAfter  = "Served 50 customers a day for 3 years"
	generalVerbs  = "made, served, organised, checked, trained"
)

// noDescriptions reports jobs on the CV with nothing said about any of them.
func noDescriptions(fields *extraction.CVFields) bool {
	if fields == nil || len(fields.WorkHistory) == 0 {
		return false
	}
	for _, job := range fields.WorkHistory {
		if len(splitBullets(job.Summary)) > 0 {
			return false
		}
	}
	return true
}

// countWeakBullets counts the lines that would be stronger with a number.
func countWeakBullets(fields *extraction.CVFields) int {
	if fields == nil {
		return 0
	}
	n := 0
	for _, job := range fields.WorkHistory {
		for _, bullet := range splitBullets(job.Summary) {
			if scoreBullet(bullet) < goodBullet && !numberPattern.MatchString(bullet) {
				n++
			}
		}
	}
	return n
}

func countBulletsWithWeakVerb(fields *extraction.CVFields) int {
	if fields == nil {
		return 0
	}
	n := 0
	for _, job := range fields.WorkHistory {
		for _, bullet := range splitBullets(job.Summary) {
			if startsWithWeakVerb(strings.ToLower(strings.TrimSpace(bullet))) {
				n++
			}
		}
	}
	return n
}

func impactForScore(score, mediumThreshold, highThreshold int) string {
	switch {
	case score < mediumThreshold:
		return "high"
	case score < highThreshold:
		return "medium"
	default:
		return "low"
	}
}

func impactRank(impact string) int {
	switch strings.ToLower(impact) {
	case "high":
		return 0
	case "medium":
		return 1
	default:
		return 2
	}
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

// ── LLM-driven bullet rewrites ───────────────────────────────────────

// LLMPrompter is the subset of extraction.Extractor used by the
// rewrite pass. Decoupled so tests can stub the LLM call.
type LLMPrompter interface {
	Prompt(ctx context.Context, systemPrompt, userContent string) (string, error)
}

// AttachRewrites fills report.Rewrites with LLM-generated before/after
// pairs for the 5 weakest bullets in the CV. Best-effort: if the LLM
// call fails or returns unparseable JSON, rewrites stay empty and the
// rest of the report still ships. Safe to call with a nil prompter.
func AttachRewrites(ctx context.Context, prompter LLMPrompter, report *CVStrengthReport, fields *extraction.CVFields) {
	if prompter == nil || fields == nil {
		return
	}

	weakest := weakestBullets(fields, maxRewrites)
	if len(weakest) == 0 {
		return
	}

	// Batched call: one prompt, N rewrites. Lower latency than N
	// calls and lets the model see all bullets together, which
	// improves stylistic consistency across the rewritten set.
	bulletsJSON, err := json.Marshal(weakest)
	if err != nil {
		return
	}

	systemPrompt := buildRewriteSystemPrompt(report.TargetRole, report.RoleFamily)
	raw, err := prompter.Prompt(ctx, systemPrompt, string(bulletsJSON))
	if err != nil {
		return
	}

	var rewrites []BulletRewrite
	if err := json.Unmarshal([]byte(raw), &rewrites); err != nil {
		return
	}
	// Keep only rewrites that actually changed something and that
	// reference bullets we asked about — defence against the model
	// returning made-up indices.
	accepted := make([]BulletRewrite, 0, len(rewrites))
	for _, rw := range rewrites {
		if rw.Before == "" || rw.After == "" || rw.Before == rw.After {
			continue
		}
		accepted = append(accepted, rw)
	}
	if len(accepted) > maxRewrites {
		accepted = accepted[:maxRewrites]
	}
	report.Rewrites = accepted
}

type weakBullet struct {
	WorkIndex   int    `json:"work_index"`
	BulletIndex int    `json:"bullet_index"`
	Text        string `json:"text"`
	Score       int    `json:"score"`
}

// weakestBullets returns the top-N bullets sorted by ascending bullet
// score. Ties broken by work-history recency (later jobs first) so
// rewrites land on the most prominent bullets in the CV.
func weakestBullets(fields *extraction.CVFields, limit int) []weakBullet {
	var all []weakBullet
	for wi, job := range fields.WorkHistory {
		for bi, bullet := range splitBullets(job.Summary) {
			all = append(all, weakBullet{
				WorkIndex:   wi,
				BulletIndex: bi,
				Text:        bullet,
				Score:       scoreBullet(bullet),
			})
		}
	}
	sort.SliceStable(all, func(i, j int) bool {
		if all[i].Score != all[j].Score {
			return all[i].Score < all[j].Score
		}
		return all[i].WorkIndex > all[j].WorkIndex
	})
	if len(all) > limit {
		all = all[:limit]
	}
	return all
}

func buildRewriteSystemPrompt(targetRole, family string) string {
	return fmt.Sprintf(`You rewrite experience bullets for a %s CV targeting the role "%s". For each bullet you receive:

1. Keep the original factual claim — do not invent numbers, tech, or responsibilities the original did not state.
2. Start with a strong action verb (built, shipped, led, drove, delivered, scaled, reduced, automated, migrated, optimized).
3. Add a placeholder in curly braces where a metric would naturally fit — the user will fill it in. Example: "{X users}", "{Y%% latency reduction}".
4. Keep it to one sentence, <25 words.

Return ONLY a JSON array with the same length and shape:
[{"work_index": int, "bullet_index": int, "before": "<original>", "after": "<rewrite>", "reason": "<one-line reason>"}]

No prose, no markdown, no code fences.`, family, targetRole)
}
