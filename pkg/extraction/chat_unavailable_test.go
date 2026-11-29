package extraction

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// Errors that say nothing about the listing (the model endpoint is down,
// overloaded, misconfigured or the caller gave up) are ErrUnavailable, so a
// backfill does not count them against the row. Errors about the request or
// the answer for this listing are not.
func TestChat_ClassifiesUnavailableErrors(t *testing.T) {
	status := func(code int, body string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(code)
			_, _ = w.Write([]byte(body))
		}
	}
	tests := []struct {
		name            string
		handler         http.HandlerFunc
		closed          bool
		wantUnavailable bool
	}{
		{name: "endpoint down", closed: true, wantUnavailable: true},
		{name: "5xx after retries", handler: status(http.StatusServiceUnavailable, "busy"), wantUnavailable: true},
		{name: "429 after retries", handler: status(http.StatusTooManyRequests, "slow down"), wantUnavailable: true},
		{name: "unauthorized", handler: status(http.StatusUnauthorized, "bad key"), wantUnavailable: true},
		{name: "not found", handler: status(http.StatusNotFound, "no model"), wantUnavailable: true},
		{name: "bad request for this prompt", handler: status(http.StatusBadRequest, "too long"), wantUnavailable: false},
		{name: "malformed answer", handler: status(http.StatusOK, "{not json"), wantUnavailable: false},
		{name: "empty choices", handler: status(http.StatusOK, `{"choices":[]}`), wantUnavailable: false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			h := tc.handler
			if h == nil {
				h = status(http.StatusOK, "{}")
			}
			srv := httptest.NewServer(h)
			if tc.closed {
				srv.Close()
			} else {
				defer srv.Close()
			}
			e := New(Config{BaseURL: srv.URL, Model: "m"})
			_, err := e.chat(context.Background(), "p", true)
			if err == nil {
				t.Fatal("expected an error")
			}
			if got := errors.Is(err, ErrUnavailable); got != tc.wantUnavailable {
				t.Fatalf("errors.Is(%v, ErrUnavailable) = %v, want %v", err, got, tc.wantUnavailable)
			}
		})
	}
}

func TestChat_SlotWaitAndCancellationAreUnavailable(t *testing.T) {
	c := newSlowChat(t)
	defer close(c.release)
	e := New(Config{BaseURL: c.srv.URL, Model: "m", ChatMaxConcurrency: 1})
	go func() { _, _ = e.chat(context.Background(), "p", true) }()
	deadline := time.Now().Add(2 * time.Second)
	for c.inFlight.Load() < 1 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	_, err := e.chat(ctx, "p", true)
	if !errors.Is(err, ErrUnavailable) || !IsUnavailable(err) {
		t.Fatalf("slot wait: %v", err)
	}
	if !IsUnavailable(context.Canceled) || IsUnavailable(errors.New("parse")) {
		t.Fatal("IsUnavailable must accept ctx errors and reject others")
	}
}

func TestPeelHowToApply_UnparseableAnswerIsAContentFailure(t *testing.T) {
	e := New(Config{BaseURL: "http://unused", Model: "m"})
	e.SetLLM(llmFunc(func(context.Context, string) (string, error) { return "not json at all", nil }))
	long := "Build and run the platform services for our customers. To apply, email jobs@example.test with a CV."
	_, _, err := e.PeelHowToApply(context.Background(), "t", "job", long)
	if err == nil || IsUnavailable(err) {
		t.Fatalf("err = %v, want a content failure", err)
	}
	e.SetLLM(llmFunc(func(context.Context, string) (string, error) { return "", ErrUnavailable }))
	_, _, err = e.PeelHowToApply(context.Background(), "t", "job", long)
	if !IsUnavailable(err) {
		t.Fatalf("err = %v, want unavailable", err)
	}
}

type llmFunc func(context.Context, string) (string, error)

func (f llmFunc) Complete(ctx context.Context, p string) (string, error) { return f(ctx, p) }
