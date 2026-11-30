//go:build eval

package matchingeval

import (
	"bufio"
	"compress/gzip"
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/rs/xid"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/extraction"
)

// sampleListing is one line of a recipe-verify -sample-out file.
type sampleListing struct {
	Kind          string         `json:"kind"`
	Title         string         `json:"title"`
	IssuingEntity string         `json:"issuing_entity"`
	Country       string         `json:"country"`
	Location      string         `json:"location"`
	Remote        bool           `json:"remote"`
	PostedAt      string         `json:"posted_at"`
	ApplyURL      string         `json:"apply_url"`
	Description   string         `json:"description"`
	Attributes    map[string]any `json:"attributes"`
}

// TestSupplementCatalogue estimates coverage before a source is seeded:
// it appends the listings a dry crawl accepted (cmd/recipe-verify
// -sample-out, every *.jsonl under EVAL_SUPPLEMENT_DIR) to the snapshot,
// embedded exactly as the worker embeds stored listings, and writes the
// result to EVAL_CATALOGUE_OUT. Run `make eval-matching` with
// EVAL_CATALOGUE pointing at that file to see the change in coverage.
func TestSupplementCatalogue(t *testing.T) {
	in, out, dir, aiBase := os.Getenv("EVAL_CATALOGUE"), os.Getenv("EVAL_CATALOGUE_OUT"),
		os.Getenv("EVAL_SUPPLEMENT_DIR"), os.Getenv("EVAL_AI_BASE_URL")
	if in == "" || out == "" || dir == "" || aiBase == "" {
		t.Skip("set EVAL_CATALOGUE, EVAL_CATALOGUE_OUT, EVAL_SUPPLEMENT_DIR and EVAL_AI_BASE_URL")
	}
	ctx := context.Background()
	jobs, err := LoadCatalogue(in)
	require.NoError(t, err)
	takenAt := SnapshotTakenAt(jobs).UTC().Format("2006-01-02 15:04:05.999999-07")

	files, err := filepath.Glob(filepath.Join(dir, "*.jsonl"))
	require.NoError(t, err)
	require.NotEmpty(t, files)
	seen := map[string]bool{}
	var samples []sampleListing
	for _, f := range files {
		rows, err := readSamples(f)
		require.NoError(t, err)
		for _, s := range rows {
			if s.ApplyURL == "" || seen[s.ApplyURL] {
				continue
			}
			seen[s.ApplyURL] = true
			samples = append(samples, s)
		}
	}

	ex := extraction.New(extraction.Config{EmbeddingBaseURL: aiBase, EmbeddingModel: "stawi-embed", EmbeddingDimensions: 1024})
	texts := make([]string, len(samples))
	for i, s := range samples {
		texts[i] = extraction.EmbedInput(s.Title, s.IssuingEntity, s.Description)
	}
	vecs := make([][]float32, 0, len(texts))
	for start := 0; start < len(texts); start += 64 {
		v, err := ex.EmbedBatch(ctx, texts[start:min(start+64, len(texts))])
		require.NoError(t, err)
		vecs = append(vecs, v...)
	}

	f, err := os.Create(out) //nolint:gosec // operator-supplied output path
	require.NoError(t, err)
	gz := gzip.NewWriter(f)
	w := csv.NewWriter(gz)
	require.NoError(t, w.Write(snapshotColumns))
	for _, j := range jobs {
		posted := ""
		if j.PostedAt != nil {
			posted = j.PostedAt.UTC().Format("2006-01-02 15:04:05.999999-07")
		}
		require.NoError(t, w.Write([]string{j.ID, j.Slug, j.Kind, j.Title, j.Description, j.IssuingEntity, j.Country,
			j.Region, j.City, strconv.FormatBool(j.Remote), j.Employment, j.Seniority, "active", "false",
			j.FirstSeenAt.UTC().Format("2006-01-02 15:04:05.999999-07"), posted, j.AttributesRaw, j.Embedding}))
	}
	for i, s := range samples {
		attrs := s.Attributes
		if attrs == nil {
			attrs = map[string]any{}
		}
		raw, err := json.Marshal(attrs)
		require.NoError(t, err)
		emp, _ := attrs["employment_type"].(string)
		id := xid.New().String()
		require.NoError(t, w.Write([]string{id, "sample-" + id, s.Kind, s.Title, s.Description, s.IssuingEntity,
			s.Country, "", s.Location, strconv.FormatBool(s.Remote), emp, "", "active", "false",
			takenAt, "", string(raw), vectorLiteral(vecs[i])}))
	}
	w.Flush()
	require.NoError(t, w.Error())
	require.NoError(t, gz.Close())
	require.NoError(t, f.Close())
	t.Logf("wrote %d listings (%d from %d sample files) to %s", len(jobs)+len(samples), len(samples), len(files), out)
}

func readSamples(path string) ([]sampleListing, error) {
	f, err := os.Open(path) //nolint:gosec // operator-supplied sample path
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	defer func() { _ = f.Close() }()
	var out []sampleListing
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 1<<20), 8<<20)
	for sc.Scan() {
		var s sampleListing
		if err := json.Unmarshal(sc.Bytes(), &s); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		out = append(out, s)
	}
	return out, sc.Err()
}

func vectorLiteral(v []float32) string {
	parts := make([]string, len(v))
	for i, x := range v {
		parts[i] = strconv.FormatFloat(float64(x), 'f', -1, 32)
	}
	return "[" + strings.Join(parts, ",") + "]"
}
