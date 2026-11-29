//go:build integration

package howtoapply_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/extraction"
	"github.com/stawi-opportunities/opportunities/pkg/howtoapply"
	"github.com/stawi-opportunities/opportunities/pkg/jobqueue"
)

// fakeChat is an OpenAI-compatible chat endpoint that answers the peel
// prompt like the model should: the numbers of the segments that say "To
// apply". It records the largest max_tokens asked for and the most requests
// it saw at once.
type fakeChat struct {
	calls, inFlight, maxInFlight atomic.Int32
	mu                           sync.Mutex
	maxTokens                    float64
}

var segmentLineRe = regexp.MustCompile(`(?m)^\[(\d+)\] (.*)$`)

func (f *fakeChat) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.calls.Add(1)
	n := f.inFlight.Add(1)
	defer f.inFlight.Add(-1)
	for {
		m := f.maxInFlight.Load()
		if n <= m || f.maxInFlight.CompareAndSwap(m, n) {
			break
		}
	}
	time.Sleep(20 * time.Millisecond)
	var req struct {
		MaxTokens float64 `json:"max_tokens"`
		Messages  []struct {
			Content string `json:"content"`
		} `json:"messages"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Messages) == 0 {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	f.mu.Lock()
	f.maxTokens = max(f.maxTokens, req.MaxTokens)
	f.mu.Unlock()
	var picked []string
	for _, m := range segmentLineRe.FindAllStringSubmatch(req.Messages[0].Content, -1) {
		if strings.Contains(m[2], "To apply") {
			picked = append(picked, m[1])
		}
	}
	answer := `{"how_to_apply":[` + strings.Join(picked, ",") + `]}`
	_ = json.NewEncoder(w).Encode(map[string]any{
		"choices": []map[string]any{{"message": map[string]string{"content": answer}}},
	})
}

// The real extractor against a fake model endpoint: held rows are peeled
// with bounded concurrency, the instructions leave the public description
// verbatim, every answer is capped short, and text with no sign of
// instructions is settled without a model call.
func TestBackfill_RealExtractorAgainstAFakeModel(t *testing.T) {
	ctx := context.Background()
	db := newBackfillDB(t)
	chat := &fakeChat{}
	srv := httptest.NewServer(chat)
	defer srv.Close()
	ex := extraction.New(extraction.Config{BaseURL: srv.URL, Model: "stawi-chat", ChatMaxConcurrency: 2})

	now := time.Now()
	const role = "<h2>Role</h2><p>Build and run the platform services our customers rely on every day.</p>"
	const instr = "<p>To apply, email jobs@example.test with your CV.</p>"
	for i := range 12 {
		seedRaw(t, db, fmt.Sprintf("held-%02d", i), "Engineer", placeholder, "", role+instr,
			`{"how_to_apply_peel":"pending"}`, now.Add(-time.Duration(i)*time.Minute))
	}
	quiet := "<p>" + strings.Repeat("The team builds platform services for the region. ", 3) + "</p>"
	seed(t, db, "quiet", "Engineer", quiet, "", "", now.Add(-time.Hour))

	res, err := howtoapply.Run(ctx, db, ex, howtoapply.BackfillOptions{Limit: 50, Concurrency: 3})
	require.NoError(t, err)
	require.Equal(t, howtoapply.Result{Scanned: 13, Peeled: 12, None: 1}, res)
	require.EqualValues(t, 12, chat.calls.Load(), "the row with no sign of instructions needs no model call")
	require.LessOrEqual(t, chat.maxInFlight.Load(), int32(2), "INFERENCE_MAX_CONCURRENCY bounds the model calls")
	require.Greater(t, chat.maxTokens, float64(0))
	require.LessOrEqual(t, chat.maxTokens, float64(256), "the answer is capped short")

	desc, how, raw, mark, _ := peelState(t, db, "held-03")
	require.Equal(t, role, desc)
	require.Equal(t, instr, how)
	require.Empty(t, raw)
	require.Equal(t, jobqueue.PeelOK, mark)
	var src string
	require.NoError(t, db.QueryRow(`SELECT attributes->>'how_to_apply_peel_src' FROM opportunities WHERE canonical_id='held-03'`).Scan(&src))
	require.Equal(t, jobqueue.PeelSourceFingerprint(role+instr), src, "the peeled text is fingerprinted")

	desc, how, _, mark, _ = peelState(t, db, "quiet")
	require.Equal(t, quiet, desc)
	require.Empty(t, how)
	require.Equal(t, jobqueue.PeelNone, mark)

	backlog, err := howtoapply.CountBacklog(ctx, db)
	require.NoError(t, err)
	require.Zero(t, backlog.Total())
}
