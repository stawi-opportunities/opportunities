//go:build eval

// Package matchingeval measures CV-to-role matching end to end: realistic
// CVs (cases.json, cvs/) go through the production upload and refresh path
// against a snapshot of the live catalogue loaded into a pgvector container,
// and what the matches feed would show is graded by hard rules and by the
// local model as judge. Run with `make eval-matching`.
package matchingeval

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/extraction"
	"github.com/stawi-opportunities/opportunities/pkg/matching"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

var (
	flagUpdateBaseline = flag.Bool("update-baseline", false, "write the measured metrics to baseline.json")
	flagRefreshExtract = flag.Bool("refresh-extract", false, "re-run CV sectioning instead of using extracted/")
	flagOnly           = flag.String("only", "", "run only these cases (comma-separated ids)")
	flagNoJudge        = flag.Bool("no-judge", false, "rank and report without asking the judge (no thresholds)")
)

// deployedMinScore is MATCHING_MIN_SCORE as deployed (deployment.manifests,
// domains/opportunities/matching/release.yaml); EVAL_MIN_SCORE overrides it.
var deployedMinScore = func() float64 {
	if v, err := strconv.ParseFloat(os.Getenv("EVAL_MIN_SCORE"), 64); err == nil {
		return v
	}
	return 0.45
}()

func envOr(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}

func TestMatchingEval(t *testing.T) {
	catalogue := os.Getenv("EVAL_CATALOGUE")
	aiBase := os.Getenv("EVAL_AI_BASE_URL")
	if catalogue == "" || aiBase == "" {
		t.Skip("set EVAL_CATALOGUE (scripts/eval-matching-snapshot.sh) and EVAL_AI_BASE_URL (the AI gateway root)")
	}
	ctx := context.Background()

	cases, err := LoadCases(".")
	require.NoError(t, err)
	if *flagOnly != "" {
		want := map[string]bool{}
		for _, id := range strings.Split(*flagOnly, ",") {
			want[strings.TrimSpace(id)] = true
		}
		var keep []Case
		for _, c := range cases {
			if want[c.ID] {
				keep = append(keep, c)
			}
		}
		cases = keep
	}
	require.NotEmpty(t, cases)

	jobs, err := LoadCatalogue(catalogue)
	require.NoError(t, err)
	byID := make(map[string]Job, len(jobs))
	for _, j := range jobs {
		byID[j.ID] = j
	}
	takenAt := SnapshotTakenAt(jobs)
	now := time.Now().UTC()

	ex := extraction.New(extraction.Config{
		BaseURL:                 aiBase,
		Model:                   envOr("EVAL_CHAT_MODEL", "stawi-chat"),
		MaxOutputTokens:         8192,
		ContextWindowTokens:     16384,
		ChatMaxConcurrency:      2, // shares the GPU with production traffic
		EmbeddingBaseURL:        aiBase,
		EmbeddingModel:          envOr("EVAL_EMBED_MODEL", "stawi-embed"),
		EmbeddingDimensions:     1024,
		EmbeddingMaxConcurrency: 2,
	})
	// Listings stored in an older document format are embedded as the worker
	// embeds them now (cached), so the eval measures the current format.
	// EVAL_STORED_VECTORS=1 keeps the snapshot's vectors as they are.
	if os.Getenv("EVAL_STORED_VECTORS") == "" {
		n, err := ReembedCatalogue(ctx, ex, jobs, envOr("EVAL_REEMBED_CACHE", catalogue+".reembed.jsonl"))
		require.NoError(t, err)
		t.Logf("re-embedded listings at document version %d (%d new embeddings)", extraction.DocumentEmbedVersion, n)
	}

	db := testhelpers.PostgresContainer(t, ctx)
	require.NoError(t, InsertCatalogue(ctx, db, jobs, now.Sub(takenAt)))
	t.Logf("catalogue: %d listings, snapshot of %s", len(jobs), takenAt.Format(time.RFC3339))

	env := &Env{DB: db, Extractor: ex, ExtractDir: "extracted", RefreshExtract: *flagRefreshExtract,
		Now: now, MinScore: deployedMinScore, ShortlistFloor: matching.ShortlistFloor(deployedMinScore)}
	// Calibration runs lower both floors to grade what lies beneath them.
	if v, err := strconv.ParseFloat(os.Getenv("EVAL_FLOOR"), 64); err == nil {
		env.MinScore, env.ShortlistFloor, env.Calibrate = v, v, true
	}
	require.NoError(t, os.MkdirAll(env.ExtractDir, 0o750))

	judge, err := NewJudge(ex, "judgments.json")
	require.NoError(t, err)

	results := make([]CaseResult, len(cases))
	var (
		wg      sync.WaitGroup
		sem     = make(chan struct{}, 2)
		mu      sync.Mutex
		runErrs []error
	)
	for i, c := range cases {
		wg.Add(1)
		go func(i int, c Case) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			res, err := runCase(ctx, env, judge, byID, c)
			if err != nil {
				mu.Lock()
				runErrs = append(runErrs, err)
				mu.Unlock()
				return
			}
			results[i] = res
		}(i, c)
	}
	wg.Wait()
	if !*flagNoJudge {
		require.NoError(t, judge.Save())
	}
	require.Empty(t, runErrs)

	m := Compute(results)
	report := Report(m, results)

	// Feedback-derived set (EVAL_FEEDBACK_CASES, the admin export): graded
	// by real seekers' votes, reported next to the CV set.
	var fbMetrics *FeedbackMetrics
	if path := os.Getenv("EVAL_FEEDBACK_CASES"); path != "" {
		fbCases, err := LoadFeedbackCases(path)
		require.NoError(t, err)
		fbResults := make([]FeedbackCaseResult, 0, len(fbCases))
		for _, c := range fbCases {
			r, err := env.RunFeedbackCase(ctx, c, 10)
			require.NoError(t, err)
			fbResults = append(fbResults, r)
		}
		fm := ComputeFeedback(fbResults, func(id string) bool { _, ok := byID[id]; return ok })
		fbMetrics = &fm
		report += FeedbackReport(fm, fbResults)
	}
	out := envOr("EVAL_REPORT_DIR", filepath.Join(os.TempDir(), "stawi-eval"))
	require.NoError(t, os.MkdirAll(out, 0o750))
	stamp := now.Format("20060102-150405")
	require.NoError(t, os.WriteFile(filepath.Join(out, "report-"+stamp+".md"), []byte(report), 0o600))
	t.Logf("judge calls this run: %d; report: %s", judge.Asked, filepath.Join(out, "report-"+stamp+".md"))
	var pairs []map[string]any
	for _, r := range results {
		for _, g := range r.Graded {
			pairs = append(pairs, map[string]any{"case": r.Case.ID, "job": g.Job.ID, "title": g.Job.Title, "rank": g.Rank,
				"score": g.Score, "relevant": g.Relevant, "glaring": g.Glaring, "why": g.Why, "field": g.Verdict.Field,
				"seniority": g.Verdict.Seniority, "location": g.Verdict.Location, "fit": g.Fit})
		}
	}
	pj, _ := json.MarshalIndent(pairs, "", " ")
	require.NoError(t, os.WriteFile(filepath.Join(out, "pairs-"+stamp+".json"), pj, 0o600))
	mj, _ := json.MarshalIndent(m, "", "  ")
	t.Logf("metrics:\n%s", mj)
	if fbMetrics != nil {
		fj, _ := json.MarshalIndent(fbMetrics, "", "  ")
		require.NoError(t, os.WriteFile(filepath.Join(out, "feedback-metrics-"+stamp+".json"), fj, 0o600))
		t.Logf("feedback-derived set (precision@10 %.3f vs CV set %.3f):\n%s", fbMetrics.PrecisionAt10, m.PrecisionAt10, fj)
	}

	if *flagOnly != "" || *flagNoJudge {
		return
	}
	if *flagUpdateBaseline {
		require.NoError(t, os.WriteFile("baseline.json", append(mj, '\n'), 0o600))
	}
	raw, err := os.ReadFile("thresholds.json")
	require.NoError(t, err)
	var th Thresholds
	require.NoError(t, json.Unmarshal(raw, &th))
	if fails := th.Check(m); len(fails) > 0 {
		t.Fatalf("matching eval below thresholds: %v", fails)
	}
}

func runCase(ctx context.Context, env *Env, judge *Judge, byID map[string]Job, c Case) (CaseResult, error) {
	fields, err := env.Sectioned(ctx, c)
	if err != nil {
		return CaseResult{}, err
	}
	run, err := env.RunCandidate(ctx, c, fields, 10)
	if err != nil {
		return CaseResult{}, err
	}
	ranked := run.Ranked
	shown := make([]Shown, 0, len(ranked))
	listed := make([]Job, 0, len(ranked))
	for i, r := range ranked {
		j, ok := byID[r.OpportunityID]
		if !ok {
			return CaseResult{}, fmt.Errorf("%s: match on unknown listing %s", c.ID, r.OpportunityID)
		}
		shown = append(shown, Shown{Rank: i + 1, Job: j, Score: r.Score, Fit: r.Fit})
		listed = append(listed, j)
	}
	verdicts := map[string]Verdict{}
	if !*flagNoJudge {
		if verdicts, err = judge.JudgeAll(ctx, c, listed); err != nil {
			return CaseResult{}, err
		}
	}
	res := CaseResult{Case: c, Widened: run.Widened, WidenedMatches: run.WidenedMatches}
	env.mu.Lock()
	if p := env.Seekers[c.ID]; p != nil {
		res.Note = fmt.Sprintf("titles=%q band=%d years=%d home=%s accept=%v remoteOnly=%v langs=%v", p.Titles, p.Band, p.Years,
			p.HomeCountry, p.AcceptCountries, p.RemoteOnly, p.Languages)
	}
	if x := env.Explains[c.ID]; x != "" {
		res.Note += "\n\nretrieval:" + x
	}
	env.mu.Unlock()
	for _, s := range shown {
		res.Graded = append(res.Graded, Grade(c, s, verdicts[s.Job.ID]))
	}
	return res, nil
}
