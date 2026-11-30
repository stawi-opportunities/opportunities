package extraction

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// bodyRecorder is a chat endpoint that records each request body.
type bodyRecorder struct {
	mu     sync.Mutex
	bodies []map[string]any
}

func (b *bodyRecorder) server(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		b.mu.Lock()
		b.bodies = append(b.bodies, body)
		b.mu.Unlock()
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"{\"ok\":true}"}}]}`))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestChat_SendsSchedulingPriority(t *testing.T) {
	cases := []struct {
		name       string
		configured int
		ctx        func(context.Context) context.Context
		want       any // nil: field omitted
	}{
		{name: "unset omits the field", configured: 0, ctx: func(c context.Context) context.Context { return c }, want: nil},
		{name: "configured background", configured: PriorityBackground, ctx: func(c context.Context) context.Context { return c }, want: float64(PriorityBackground)},
		{
			name: "per-call interactive overrides a background default", configured: PriorityBackground,
			ctx:  func(c context.Context) context.Context { return WithChatPriority(c, PriorityInteractive) },
			want: nil,
		},
		{
			name: "per-call background overrides an interactive default", configured: 0,
			ctx:  func(c context.Context) context.Context { return WithChatPriority(c, PriorityBackground) },
			want: float64(PriorityBackground),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := &bodyRecorder{}
			srv := rec.server(t)
			e := New(Config{BaseURL: srv.URL, Model: "m", HTTPClient: srv.Client(), ChatPriority: tc.configured, ChatPriorityEnabled: true})

			_, err := e.Complete(tc.ctx(context.Background()), "prompt")

			require.NoError(t, err)
			require.Len(t, rec.bodies, 1)
			got, present := rec.bodies[0]["priority"]
			if tc.want == nil {
				require.False(t, present, "priority 0 must be omitted, got %v", got)
				return
			}
			require.Equal(t, tc.want, got)
		})
	}
}

func TestChat_PriorityIsNotSentUnlessEnabled(t *testing.T) {
	rec := &bodyRecorder{}
	srv := rec.server(t)
	e := New(Config{BaseURL: srv.URL, Model: "m", HTTPClient: srv.Client(), ChatPriority: PriorityBackground})

	_, err := e.Complete(WithChatPriority(context.Background(), PriorityBackground), "prompt")

	require.NoError(t, err)
	require.Len(t, rec.bodies, 1)
	require.NotContains(t, rec.bodies[0], "priority", "a vLLM not scheduling by priority may answer 400")
}

// A vLLM that is not scheduling by priority answers 400 to the field. That
// is a deployment mismatch, not a property of the prompt: it must classify
// as unavailable so callers (recipe generation) do not blame the input.
func TestChat_PriorityRejectionIsUnavailable(t *testing.T) {
	cases := map[string]string{
		"scheduling not enabled": `{"error":{"message":"Got priority 10 but Priority scheduling is not enabled.","code":400}}`,
		"validation error":       `{"error":{"message":"1 validation error","param":"body.priority","code":400}}`,
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				http.Error(w, body, http.StatusBadRequest)
			}))
			t.Cleanup(srv.Close)
			e := New(Config{BaseURL: srv.URL, Model: "m", HTTPClient: srv.Client(), ChatPriority: 10, ChatPriorityEnabled: true})

			_, err := e.Complete(context.Background(), "prompt")

			require.Error(t, err)
			require.True(t, IsUnavailable(err), "got %v", err)
			reason, status := UnavailableReason(err)
			require.Equal(t, ReasonAuthOrConfig, reason)
			require.Equal(t, http.StatusBadRequest, status)
		})
	}
	t.Run("other 400 stays a prompt error", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, `{"error":{"message":"prompt too long"}}`, http.StatusBadRequest)
		}))
		t.Cleanup(srv.Close)
		e := New(Config{BaseURL: srv.URL, Model: "m", HTTPClient: srv.Client()})

		_, err := e.Complete(context.Background(), "prompt")

		require.Error(t, err)
		require.False(t, IsUnavailable(err))
	})
}

// countingDoer counts requests and forwards them.
type countingDoer struct {
	inner HTTPDoer
	n     atomic.Int32
}

func (c *countingDoer) Do(r *http.Request) (*http.Response, error) {
	c.n.Add(1)
	return c.inner.Do(r)
}

func TestExtractor_EmbeddingsAndRerankUseTheirOwnClient(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/embeddings":
			_, _ = w.Write([]byte(`{"data":[{"embedding":[0.1,0.2]}]}`))
		case "/rerank":
			_, _ = w.Write([]byte(`[{"index":0,"score":0.9}]`))
		default:
			_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"{\"ok\":true}"}}]}`))
		}
	}))
	t.Cleanup(srv.Close)
	chat := &countingDoer{inner: srv.Client()}
	embed := &countingDoer{inner: srv.Client()}
	e := New(Config{
		BaseURL: srv.URL, Model: "m", HTTPClient: chat,
		EmbeddingBaseURL: srv.URL, EmbeddingModel: "e", RerankBaseURL: srv.URL,
		EmbeddingHTTPClient: embed,
	})
	ctx := context.Background()

	_, err := e.Complete(ctx, "p")
	require.NoError(t, err)
	_, err = e.Embed(ctx, "text")
	require.NoError(t, err)
	_, err = e.Rerank(ctx, "q", []string{"a"})
	require.NoError(t, err)

	require.EqualValues(t, 1, chat.n.Load(), "chat on the chat client")
	require.EqualValues(t, 2, embed.n.Load(), "embed and rerank on the embedding client")
}

func TestExtractor_EmbeddingClientDefaultsToChatClient(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"data":[{"embedding":[0.1]}]}`))
	}))
	t.Cleanup(srv.Close)
	chat := &countingDoer{inner: srv.Client()}
	e := New(Config{EmbeddingBaseURL: srv.URL, EmbeddingModel: "e", HTTPClient: chat})

	_, err := e.Embed(context.Background(), "text")

	require.NoError(t, err)
	require.EqualValues(t, 1, chat.n.Load())
}

// With every slot but one held by background calls, an interactive call
// still runs at once, and a further background call waits.
func TestChat_SlotLimiterReservesASlotForInteractiveCalls(t *testing.T) {
	c := newSlowChat(t)
	e := New(Config{BaseURL: c.srv.URL, Model: "m", HTTPClient: c.srv.Client(), ChatMaxConcurrency: 3})
	bg := WithChatPriority(context.Background(), PriorityBackground)

	done := make(chan error, 4)
	for range 2 {
		go func() { _, err := e.Complete(bg, "background"); done <- err }()
	}
	require.Eventually(t, func() bool { return c.inFlight.Load() == 2 }, 2*time.Second, 5*time.Millisecond)

	// A third background call may not take the reserved slot.
	go func() { _, err := e.Complete(bg, "background"); done <- err }()
	time.Sleep(100 * time.Millisecond)
	require.EqualValues(t, 2, c.inFlight.Load(), "background calls are capped below the limit")

	// An interactive call gets the reserved slot at once.
	go func() { _, err := e.Complete(context.Background(), "interactive"); done <- err }()
	require.Eventually(t, func() bool { return c.inFlight.Load() == 3 }, 2*time.Second, 5*time.Millisecond)

	close(c.release)
	for range 4 {
		require.NoError(t, <-done)
	}
}

func TestChat_BackgroundOnlyProcessUsesEverySlot(t *testing.T) {
	c := newSlowChat(t)
	e := New(Config{BaseURL: c.srv.URL, Model: "m", HTTPClient: c.srv.Client(), ChatMaxConcurrency: 2, ChatPriority: PriorityBackground})

	done := make(chan error, 2)
	for range 2 {
		go func() { _, err := e.Complete(context.Background(), "background"); done <- err }()
	}
	require.Eventually(t, func() bool { return c.inFlight.Load() == 2 }, 2*time.Second, 5*time.Millisecond)
	close(c.release)
	for range 2 {
		require.NoError(t, <-done)
	}
}
