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
	"strconv"
	"strings"

	"github.com/stawi-opportunities/opportunities/pkg/extraction"
)

// ReembedCatalogue replaces the stored vector of each listing whose
// snapshot predates extraction.DocumentEmbedVersion with one built the way
// the worker builds it now (extraction.EmbedInput), so the eval always
// measures the current document format, before or after the backfill. Vectors are cached in cachePath (one
// JSON line per listing, keyed by the input text) so a rerun embeds nothing.
func ReembedCatalogue(ctx context.Context, ex *extraction.Extractor, jobs []Job, cachePath string) (embedded int, err error) {
	cache := map[string]string{}
	if f, err := os.Open(cachePath); err == nil { //nolint:gosec // operator cache path
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 1<<20), 1<<24)
		for sc.Scan() {
			var row struct{ Key, Vec string }
			if json.Unmarshal(sc.Bytes(), &row) == nil {
				cache[row.Key] = row.Vec
			}
		}
		_ = f.Close()
	}
	out, err := os.OpenFile(cachePath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600) //nolint:gosec // operator cache path
	if err != nil {
		return 0, fmt.Errorf("reembed cache: %w", err)
	}
	defer func() { _ = out.Close() }()

	keys := make([]string, len(jobs))
	var todo []int
	for i, j := range jobs {
		if j.EmbeddingVersion >= extraction.DocumentEmbedVersion {
			continue
		}
		text := extraction.EmbedInput(j.Title, j.IssuingEntity, j.Description)
		sum := sha256.Sum256([]byte(strconv.Itoa(extraction.DocumentEmbedVersion) + "|" + text))
		keys[i] = hex.EncodeToString(sum[:12])
		if v, ok := cache[keys[i]]; ok {
			jobs[i].Embedding = v
			continue
		}
		todo = append(todo, i)
	}
	for start := 0; start < len(todo); start += 64 {
		batch := todo[start:min(start+64, len(todo))]
		texts := make([]string, len(batch))
		for k, i := range batch {
			texts[k] = extraction.EmbedInput(jobs[i].Title, jobs[i].IssuingEntity, jobs[i].Description)
		}
		vecs, err := ex.EmbedBatch(ctx, texts)
		if err != nil {
			return embedded, fmt.Errorf("reembed batch: %w", err)
		}
		for k, i := range batch {
			lit := vectorText(vecs[k])
			jobs[i].Embedding = lit
			line, _ := json.Marshal(map[string]string{"Key": keys[i], "Vec": lit})
			if _, err := out.Write(append(line, '\n')); err != nil {
				return embedded, fmt.Errorf("reembed cache write: %w", err)
			}
			embedded++
		}
	}
	return embedded, nil
}

func vectorText(v []float32) string {
	parts := make([]string, len(v))
	for i, f := range v {
		parts[i] = strconv.FormatFloat(float64(f), 'g', -1, 32)
	}
	return "[" + strings.Join(parts, ",") + "]"
}
