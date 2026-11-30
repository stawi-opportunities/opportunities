//go:build eval

package matchingeval

import (
	"context"
	"math"
	"os"
	"sort"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/extraction"
)

// TestCatalogueSupply estimates, per case, how many live listings a person
// would accept: the eval's own location and language rules pass and the
// listing title is close (embedding cosine >= 0.80) to one of the case's
// hand-written expected roles. It bounds what any matcher could show and
// separates "the matcher missed it" from "the catalogue has none".
func TestCatalogueSupply(t *testing.T) {
	catalogue, aiBase := os.Getenv("EVAL_CATALOGUE"), os.Getenv("EVAL_AI_BASE_URL")
	if catalogue == "" || aiBase == "" || os.Getenv("EVAL_SUPPLY") == "" {
		t.Skip("set EVAL_SUPPLY=1, EVAL_CATALOGUE and EVAL_AI_BASE_URL")
	}
	ctx := context.Background()
	cases, err := LoadCases(".")
	require.NoError(t, err)
	jobs, err := LoadCatalogue(catalogue)
	require.NoError(t, err)
	ex := extraction.New(extraction.Config{EmbeddingBaseURL: aiBase, EmbeddingModel: "stawi-embed", EmbeddingDimensions: 1024})

	embed := func(texts []string) [][]float32 {
		out := make([][]float32, 0, len(texts))
		for start := 0; start < len(texts); start += 128 {
			v, err := ex.EmbedBatch(ctx, texts[start:min(start+128, len(texts))])
			require.NoError(t, err)
			out = append(out, v...)
		}
		return out
	}
	titles := make([]string, len(jobs))
	for i, j := range jobs {
		titles[i] = j.Title
	}
	jobVecs := embed(titles)

	type row struct {
		id   string
		n    int
		best []string
	}
	var rows []row
	for _, c := range cases {
		roles := embed(append(append([]string{}, c.RelevantRoles...), c.AdjacentRoles...))
		r := row{id: c.ID}
		type hit struct {
			title string
			sim   float64
		}
		var hits []hit
		for i, j := range jobs {
			if LocationCompat(c, j) == LocIncompatible || !LanguageOK(c, j) || abs(SeniorityGap(c, j)) >= 2 {
				continue
			}
			best := -1.0
			for _, rv := range roles {
				best = math.Max(best, cos(rv, jobVecs[i]))
			}
			if best >= 0.80 {
				r.n++
				hits = append(hits, hit{j.Title, best})
			}
		}
		sort.Slice(hits, func(a, b int) bool { return hits[a].sim > hits[b].sim })
		for _, h := range hits[:min(3, len(hits))] {
			r.best = append(r.best, h.title)
		}
		rows = append(rows, r)
	}
	sort.Slice(rows, func(a, b int) bool { return rows[a].id < rows[b].id })
	for _, r := range rows {
		t.Logf("%-40s supply=%3d e.g. %q", r.id, r.n, r.best)
	}
}

func cos(a, b []float32) float64 {
	var d, na, nb float64
	for i := range a {
		d += float64(a[i]) * float64(b[i])
		na += float64(a[i]) * float64(a[i])
		nb += float64(b[i]) * float64(b[i])
	}
	return d / math.Sqrt(na*nb)
}
