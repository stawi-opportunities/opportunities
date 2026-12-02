//go:build eval

package matchingeval

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/stawi-opportunities/opportunities/pkg/matching"
)

// Feedback-derived eval set: real seekers' "Good match" / "Not for me"
// votes, exported anonymised by GET /_admin/matches/feedback/export (one
// matching.FeedbackEvalCase per line: seeker features, listing ids,
// labels). Each case is ranked against the catalogue snapshot the way a
// refresh ranks a seeker (SeekerForMatch embeds the profile's query text),
// and the votes grade what the shortlist shows. Unlike the 41 hand-written
// CVs, the labels are what people actually said.

// LoadFeedbackCases reads an export file (JSON lines; blank lines skipped).
func LoadFeedbackCases(path string) ([]matching.FeedbackEvalCase, error) {
	f, err := os.Open(path) //nolint:gosec // operator-supplied eval input
	if err != nil {
		return nil, fmt.Errorf("open feedback cases: %w", err)
	}
	defer func() { _ = f.Close() }()
	var out []matching.FeedbackEvalCase
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	line := 0
	for sc.Scan() {
		line++
		raw := strings.TrimSpace(sc.Text())
		if raw == "" {
			continue
		}
		var c matching.FeedbackEvalCase
		if err := json.Unmarshal([]byte(raw), &c); err != nil {
			return nil, fmt.Errorf("feedback cases line %d: %w", line, err)
		}
		if c.CaseID == "" || len(c.Labels) == 0 {
			return nil, fmt.Errorf("feedback cases line %d: a case needs an id and labels", line)
		}
		out = append(out, c)
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("read feedback cases: %w", err)
	}
	return out, nil
}

// FeedbackCaseResult is what one feedback case's shortlist showed.
type FeedbackCaseResult struct {
	Case matching.FeedbackEvalCase
	// Shown are the listing ids in shortlist order (top 10).
	Shown []string
	// Skipped says why the case was not ranked ("" when it was).
	Skipped string
}

// FeedbackMetrics grade the shortlist against real votes.
type FeedbackMetrics struct {
	Cases   int `json:"cases"`
	Skipped int `json:"skipped"`
	Labels  int `json:"labels"`
	// InCatalogue labels name a listing in the snapshot (votes on expired
	// listings cannot be graded).
	InCatalogue int `json:"labels_in_catalogue"`
	// ShownLabelled are labelled listings the top 10 shows.
	ShownLabelled int `json:"shown_labelled_at_10"`
	// PrecisionAt10 is relevant / labelled among the shown top 10: the
	// share of voted-on listings we show that seekers called right.
	PrecisionAt10 float64 `json:"precision_at_10"`
	// NotForMeLeakAt10 is the share of not-relevant votes (in the
	// catalogue) whose listing still reaches the top 10 when the seeker's
	// own vote is not applied: the matcher would show it again.
	NotForMeLeakAt10 float64 `json:"not_for_me_leak_at_10"`
	// GoodRecallAt10 is the share of relevant votes (in the catalogue)
	// whose listing reaches the top 10.
	GoodRecallAt10 float64 `json:"good_recall_at_10"`
}

// ComputeFeedback grades feedback results. inCatalogue reports whether a
// listing id is in the snapshot.
func ComputeFeedback(results []FeedbackCaseResult, inCatalogue func(string) bool) FeedbackMetrics {
	var m FeedbackMetrics
	var rel, shownLab, nr, nrShown, good, goodShown float64
	for _, r := range results {
		m.Cases++
		m.Labels += len(r.Case.Labels)
		if r.Skipped != "" {
			m.Skipped++
			continue
		}
		shown := map[string]bool{}
		for i, id := range r.Shown {
			if i >= 10 {
				break
			}
			shown[id] = true
		}
		for _, l := range r.Case.Labels {
			if !inCatalogue(l.ListingID) {
				continue
			}
			m.InCatalogue++
			relevant := l.Label == matching.LabelRelevant
			if relevant {
				good++
			} else {
				nr++
			}
			if !shown[l.ListingID] {
				continue
			}
			m.ShownLabelled++
			shownLab++
			if relevant {
				rel++
				goodShown++
			} else {
				nrShown++
			}
		}
	}
	div := func(a, b float64) float64 {
		if b == 0 {
			return 0
		}
		return round3(a / b)
	}
	m.PrecisionAt10 = div(rel, shownLab)
	m.NotForMeLeakAt10 = div(nrShown, nr)
	m.GoodRecallAt10 = div(goodShown, good)
	return m
}

// RunFeedbackCase ranks one feedback case's seeker against the catalogue
// and returns the shortlist's listing ids (at most limit). The seeker's own
// votes are not applied (no feedback rows exist in the eval database), so
// the numbers measure the matcher, not the hiding.
func (e *Env) RunFeedbackCase(ctx context.Context, c matching.FeedbackEvalCase, limit int) (FeedbackCaseResult, error) {
	res := FeedbackCaseResult{Case: c}
	seeker := c.Features.Seeker()
	q := seeker.QueryText()
	if !seeker.Known() || q == "" {
		res.Skipped = "no usable profile"
		return res, nil
	}
	sum := sha256.Sum256([]byte(c.CaseID))
	candidateID := "fb" + hex.EncodeToString(sum[:9])
	vec, err := e.Extractor.Embed(ctx, q)
	if err != nil {
		return res, fmt.Errorf("embed %s: %w", c.CaseID, err)
	}
	now := func() time.Time { return e.Now }
	if _, err := matching.MatchInvoke(ctx, matching.InvokeInput{
		CandidateID:    candidateID,
		Embedding:      vec,
		Seeker:         seeker,
		Kinds:          []string{"job"},
		Since:          e.Now.Add(-90 * 24 * time.Hour),
		MinScore:       e.MinScore,
		Reason:         matching.InvokeUserRefresh,
		SemanticRecall: matching.DefaultReverseKNNLimit,
		MaxDistance:    matching.DefaultSemanticMaxDistance,
	}, matching.InvokeDeps{
		GapFill: matching.GapFillDeps{
			KNN:      matching.NewKNN(e.DB),
			Store:    matching.NewStore(e.DB),
			EventLog: matching.NewEventLog(e.DB),
			Reranker: matching.NoopReranker{},
			Weights:  matching.DefaultWeights(),
			Titles:   matching.EmbeddingTitleSimilarity{Embedder: e.Extractor},
			Now:      now,
		},
		Now: now,
	}); err != nil {
		return res, fmt.Errorf("match %s: %w", c.CaseID, err)
	}
	ranked, err := e.shortlist(ctx, candidateID, limit)
	if err != nil {
		return res, err
	}
	for _, r := range ranked {
		res.Shown = append(res.Shown, r.OpportunityID)
	}
	return res, nil
}

// FeedbackReport renders the feedback set's numbers and each case's labels.
func FeedbackReport(m FeedbackMetrics, results []FeedbackCaseResult) string {
	var b strings.Builder
	fmt.Fprintf(&b, "\n# Feedback-derived set\n\n| metric | value |\n|---|---|\n")
	for _, kv := range [][2]string{
		{"cases", fmt.Sprint(m.Cases)}, {"skipped", fmt.Sprint(m.Skipped)},
		{"labels", fmt.Sprint(m.Labels)}, {"labels in catalogue", fmt.Sprint(m.InCatalogue)},
		{"labelled shown@10", fmt.Sprint(m.ShownLabelled)}, {"precision@10 (labelled shown)", fmt.Sprint(m.PrecisionAt10)},
		{"not-for-me leak@10", fmt.Sprint(m.NotForMeLeakAt10)}, {"good recall@10", fmt.Sprint(m.GoodRecallAt10)},
	} {
		fmt.Fprintf(&b, "| %s | %s |\n", kv[0], kv[1])
	}
	for _, r := range results {
		fmt.Fprintf(&b, "\n## %s\n", r.Case.CaseID)
		if r.Skipped != "" {
			fmt.Fprintf(&b, "skipped: %s\n", r.Skipped)
			continue
		}
		rank := map[string]int{}
		for i, id := range r.Shown {
			rank[id] = i + 1
		}
		for _, l := range r.Case.Labels {
			where := "not shown"
			if n, ok := rank[l.ListingID]; ok {
				where = fmt.Sprintf("rank %d", n)
			}
			fmt.Fprintf(&b, "- %s %s (%s %s): %s\n", l.ListingID, l.Label, l.Vote, l.Reason, where)
		}
	}
	return b.String()
}
