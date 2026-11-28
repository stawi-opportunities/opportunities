package extraction

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// chatCapture is an OpenAI-compatible chat endpoint that records the
// max_tokens of the last request.
type chatCapture struct {
	srv       *httptest.Server
	maxTokens atomic.Int64
	calls     atomic.Int32
}

func newChatCapture(t *testing.T) *chatCapture {
	t.Helper()
	c := &chatCapture{}
	c.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c.calls.Add(1)
		var body struct {
			MaxTokens int64 `json:"max_tokens"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		c.maxTokens.Store(body.MaxTokens)
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"{\"ok\":true}"}}]}`))
	}))
	t.Cleanup(c.srv.Close)
	return c
}

func TestChat_MaxOutputTokens(t *testing.T) {
	longPrompt := strings.Repeat("experience ", 12000) // ~132k chars
	tests := []struct {
		name          string
		maxOutput     int
		contextWindow int
		prompt        string
		wantMax       int64
		wantErr       string
	}{
		{name: "default keeps 8192", prompt: "short", wantMax: 8192},
		{name: "configured output cap", maxOutput: 2048, prompt: "short", wantMax: 2048},
		{name: "small prompt fits the window", contextWindow: 16384, prompt: "short", wantMax: 8192},
		{name: "long prompt is clamped to the remaining window", contextWindow: 24576, prompt: longPrompt[:60000], wantMax: 24576 - 20032},
		{name: "prompt larger than the window fails before calling the model", contextWindow: 16384, prompt: longPrompt, wantErr: "context window"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c := newChatCapture(t)
			e := New(Config{BaseURL: c.srv.URL, Model: "m", MaxOutputTokens: tc.maxOutput, ContextWindowTokens: tc.contextWindow})

			_, err := e.chat(context.Background(), tc.prompt, true)

			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, want %q", err, tc.wantErr)
				}
				if c.calls.Load() != 0 {
					t.Fatal("an oversized prompt must not be sent (the model answers 400)")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			got := c.maxTokens.Load()
			if tc.wantMax != 0 && got != tc.wantMax {
				t.Fatalf("max_tokens = %d, want %d", got, tc.wantMax)
			}
			if tc.contextWindow > 0 && got+estimatePromptTokens(tc.prompt) > int64(tc.contextWindow) {
				t.Fatalf("max_tokens %d + prompt estimate %d exceeds window %d", got, estimatePromptTokens(tc.prompt), tc.contextWindow)
			}
			if got <= 0 {
				t.Fatalf("max_tokens = %d", got)
			}
		})
	}
}
