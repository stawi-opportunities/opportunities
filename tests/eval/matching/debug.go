//go:build eval

package matchingeval

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/stawi-opportunities/opportunities/pkg/matching"
)

// Explain re-runs retrieval for a seeker and tallies why listings were
// dropped, with the nearest few of each outcome (EVAL_DEBUG=1).
func (e *Env) Explain(ctx context.Context, seeker *matching.SeekerProfile, embedding []float32) string {
	if !seeker.Known() {
		return "no seeker profile"
	}
	hits, err := matching.NewKNN(e.DB).ReverseKNN(ctx, matching.ReverseKNNParams{
		CandidateEmbedding: embedding, Kinds: []string{"job"}, Since: e.Now.Add(-90 * 24 * time.Hour),
		Limit: matching.DefaultReverseKNNLimit, MaxDistance: matching.DefaultSemanticMaxDistance,
	})
	if err != nil {
		return err.Error()
	}
	titles := make([]string, len(hits))
	for i, h := range hits {
		titles[i] = h.Title
	}
	var sims []float64
	for start := 0; start < len(titles); start += 100 {
		s, err := matching.EmbeddingTitleSimilarity{Embedder: e.Extractor}.TitleSimilarity(ctx, seeker.Titles, titles[start:min(start+100, len(titles))])
		if err != nil {
			return err.Error()
		}
		sims = append(sims, s...)
	}
	cal := matching.DefaultFitCalibration()
	counts := map[string]int{}
	examples := map[string][]string{}
	for i, h := range hits {
		in := matching.FitInput{Job: h.Facts(), Semantic: 1 - h.Distance}
		if i < len(sims) && !math.IsNaN(sims[i]) {
			in.Title, in.HasTitle = sims[i], true
		}
		r := matching.Fit(seeker, in, cal)
		k := r.Reason
		if !r.Blocked {
			k = "pass"
			if r.Score < 0.70 {
				k = "pass<0.70"
			}
		}
		counts[k]++
		if len(examples[k]) < 4 {
			examples[k] = append(examples[k], fmt.Sprintf("%q@%s sem=%.2f title=%.2f fit=%.2f", h.Title, h.LocationText, in.Semantic, in.Title, r.Score))
		}
	}
	keys := make([]string, 0, len(counts))
	for k := range counts {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, k := range keys {
		fmt.Fprintf(&b, "\n  %s=%d: %s", k, counts[k], strings.Join(examples[k], " | "))
	}
	return b.String()
}
