package extraction

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestEmbedBatch_OneRequestInInputOrder(t *testing.T) {
	var calls int
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &got)
		_, _ = w.Write([]byte(`{"data":[{"embedding":[1,0]},{"embedding":[0,1]}]}`))
	}))
	defer srv.Close()

	e := New(Config{EmbeddingBaseURL: srv.URL, EmbeddingModel: "stawi-embed"})
	vecs, err := e.EmbedBatch(context.Background(), []string{"Nurse", strings.Repeat("x", 5000)})
	require.NoError(t, err)
	require.Equal(t, 1, calls)
	require.Equal(t, [][]float32{{1, 0}, {0, 1}}, vecs)
	input, ok := got["input"].([]any)
	require.True(t, ok, "batch sends an input array, got %T", got["input"])
	require.Len(t, input, 2)
	require.Len(t, []rune(input[1].(string)), maxEmbedChars, "each input is truncated like Embed")
}

func TestEmbedBatch_RejectsMismatchedReplyAndOversizeBatch(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"data":[{"embedding":[1,0]}]}`))
	}))
	defer srv.Close()
	e := New(Config{EmbeddingBaseURL: srv.URL, EmbeddingModel: "stawi-embed"})

	_, err := e.EmbedBatch(context.Background(), []string{"a", "b"})
	require.ErrorContains(t, err, "1 embeddings for 2 inputs")

	_, err = e.EmbedBatch(context.Background(), make([]string, maxEmbedBatch+1))
	require.Error(t, err)

	vecs, err := New(Config{}).EmbedBatch(context.Background(), []string{"a"})
	require.NoError(t, err)
	require.Nil(t, vecs, "unconfigured embeddings return nothing, like Embed")
}

// Only statuses that blame the input are rejections (the caller marks that
// input failed); auth, routing and unknown statuses are faults the caller
// must treat as an outage and retry later, without burning the input.
func TestEmbedBatch_OnlyInputStatusesAreRejections(t *testing.T) {
	for _, tc := range []struct {
		status   int
		rejected bool
	}{
		{http.StatusBadRequest, true},
		{http.StatusRequestEntityTooLarge, true},
		{http.StatusUnprocessableEntity, true},
		{http.StatusUnauthorized, false},
		{http.StatusForbidden, false},
		{http.StatusNotFound, false},
		{http.StatusMethodNotAllowed, false},
		{http.StatusConflict, false},
		{http.StatusFound, false},
	} {
		t.Run(http.StatusText(tc.status), func(t *testing.T) {
			var calls int
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				calls++
				w.WriteHeader(tc.status)
			}))
			defer srv.Close()
			e := New(Config{EmbeddingBaseURL: srv.URL, EmbeddingModel: "stawi-embed"})
			_, err := e.EmbedBatch(context.Background(), []string{"a"})
			require.Error(t, err)
			require.Equal(t, tc.rejected, IsEmbedRejection(err), "status %d: %v", tc.status, err)
			require.Equal(t, 1, calls, "neither a rejection nor a config fault is retried in-call")
		})
	}
}
