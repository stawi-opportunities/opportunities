package matching

import (
	"context"
	"math"
	"sort"
	"strings"

	"github.com/pitabwire/util"
)

// TitleSimilarity scores how close each listing title is to the seeker's own
// titles (best raw cosine per listing, -1..1).
type TitleSimilarity interface {
	TitleSimilarity(ctx context.Context, seekerTitles, jobTitles []string) ([]float64, error)
}

// BatchEmbedder embeds several short texts in one call.
type BatchEmbedder interface {
	EmbedBatch(ctx context.Context, texts []string) ([][]float32, error)
}

// EmbeddingTitleSimilarity compares titles with the embedding model: titles
// are embedded as is (symmetric, no instruction), all in one batch.
type EmbeddingTitleSimilarity struct {
	Embedder BatchEmbedder
}

// maxTitleBatch keeps seeker plus listing titles inside one embedding request.
const maxTitleBatch = 128

func (s EmbeddingTitleSimilarity) TitleSimilarity(ctx context.Context, seekerTitles, jobTitles []string) ([]float64, error) {
	if len(seekerTitles) == 0 || len(jobTitles) == 0 {
		return nil, nil
	}
	uniq := make([]string, 0, len(jobTitles))
	pos := make(map[string]int, len(jobTitles))
	for _, t := range jobTitles {
		k := strings.ToLower(strings.TrimSpace(t))
		if _, ok := pos[k]; !ok && len(seekerTitles)+len(uniq) < maxTitleBatch {
			pos[k] = len(uniq)
			uniq = append(uniq, t)
		}
	}
	vecs, err := s.Embedder.EmbedBatch(ctx, append(append([]string{}, seekerTitles...), uniq...))
	if err != nil || len(vecs) != len(seekerTitles)+len(uniq) {
		return nil, err
	}
	seeker, jobs := vecs[:len(seekerTitles)], vecs[len(seekerTitles):]
	out := make([]float64, len(jobTitles))
	for i, t := range jobTitles {
		j, ok := pos[strings.ToLower(strings.TrimSpace(t))]
		if !ok {
			out[i] = math.NaN()
			continue
		}
		best := -1.0
		for _, sv := range seeker {
			if c := cosineSimilarity(sv, jobs[j]); c > best {
				best = c
			}
		}
		out[i] = best
	}
	return out, nil
}

// seekerRerankDepth is how many rule-passing listings get a title score.
const seekerRerankDepth = 80

type seekerScored struct {
	hit OppHit
	fit FitResult
}

// rankForSeeker applies the seeker fit rules to semantic hits (nearest
// first), scores the survivors, drops repeats of the same role at the same
// employer, and returns them best first.
func rankForSeeker(ctx context.Context, p *SeekerProfile, hits []OppHit, titles TitleSimilarity, cal FitCalibration) []seekerScored {
	pass := make([]OppHit, 0, len(hits))
	for _, h := range hits {
		r := Fit(p, FitInput{Job: h.Facts(), Semantic: 1 - h.Distance}, cal)
		if !r.Blocked {
			pass = append(pass, h)
		}
	}
	if len(pass) > seekerRerankDepth {
		pass = pass[:seekerRerankDepth]
	}
	var sims []float64
	if titles != nil && len(pass) > 0 {
		jt := make([]string, len(pass))
		for i, h := range pass {
			jt[i] = h.Title
		}
		var err error
		sims, err = titles.TitleSimilarity(ctx, p.Titles, jt)
		if err != nil {
			util.Log(ctx).WithError(err).Warn("matching: title similarity unavailable; semantic score only")
			sims = nil
		}
	}
	out := make([]seekerScored, 0, len(pass))
	for i, h := range pass {
		in := FitInput{Job: h.Facts(), Semantic: 1 - h.Distance}
		if i < len(sims) && !math.IsNaN(sims[i]) {
			in.Title, in.HasTitle = sims[i], true
		}
		r := Fit(p, in, cal)
		if r.Blocked {
			continue
		}
		out = append(out, seekerScored{hit: h, fit: r})
	}
	sort.SliceStable(out, func(a, b int) bool { return out[a].fit.Score > out[b].fit.Score })
	seen := make(map[string]bool, len(out))
	dedup := out[:0]
	for _, s := range out {
		// Without an employer two same-title postings may be different roles.
		if strings.TrimSpace(s.hit.IssuingEntity) != "" {
			k := roleKey(s.hit.Title, s.hit.IssuingEntity)
			if seen[k] {
				continue
			}
			seen[k] = true
		}
		dedup = append(dedup, s)
	}
	return dedup
}

// roleKey identifies "the same role posted twice": same normalised title at
// the same employer.
func roleKey(title, employer string) string {
	norm := func(s string) string {
		var b strings.Builder
		for _, r := range strings.ToLower(s) {
			if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r > 127 {
				b.WriteRune(r)
			}
		}
		return b.String()
	}
	return norm(title) + "|" + norm(employer)
}
