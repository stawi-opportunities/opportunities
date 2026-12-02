package v1

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/chatagentclient"
)

type fakeClock struct{ t time.Time }

func (c *fakeClock) now() time.Time { return c.t }

func testStore(size int, ttl time.Duration) (*ChatSessionStore, *fakeClock) {
	s := newSessionStore(size, ttl)
	clk := &fakeClock{t: time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC)}
	s.now = clk.now
	return s, clk
}

func TestSessionStore_EvictsLeastRecentlyUsed(t *testing.T) {
	t.Parallel()
	s, _ := testStore(2, time.Hour)
	s.set("a", chatSession{ID: "s_a"})
	s.set("b", chatSession{ID: "s_b"})
	s.release(s.acquire("a").ID) // a is now the most recent
	s.set("c", chatSession{ID: "s_c"})

	require.Equal(t, "s_a", s.get("a").ID)
	require.Empty(t, s.get("b").ID, "least recently used evicted")
	require.Equal(t, []string{"s_b"}, s.takeRetired(), "an evicted session is queued to be ended")
	require.Empty(t, s.takeRetired())
}

func TestSessionStore_ExpiresIdleSessions(t *testing.T) {
	t.Parallel()
	s, clk := testStore(10, time.Hour)
	s.set("a", chatSession{ID: "s_a"})
	s.set("b", chatSession{ID: "s_b"})
	clk.t = clk.t.Add(2 * time.Hour)

	require.Empty(t, s.acquire("a").ID, "an idle-expired session is gone")
	require.Equal(t, []string{"s_a"}, s.takeRetired())
	s.sweep()
	require.Equal(t, []string{"s_b"}, s.takeRetired(), "the sweep retires idle sessions nobody touched")
}

func TestSessionStore_ReplacingAnExpiredSessionRetiresIt(t *testing.T) {
	t.Parallel()
	s, clk := testStore(10, time.Hour)
	s.set("a", chatSession{ID: "s_1"})
	clk.t = clk.t.Add(2 * time.Hour) // expired, not swept
	s.set("a", chatSession{ID: "s_2"})
	require.Equal(t, []string{"s_1"}, s.takeRetired(), "the old session is never overwritten silently")
	require.Equal(t, "s_2", s.get("a").ID)
}

func TestSessionStore_ReplacingOrDroppingRetires(t *testing.T) {
	t.Parallel()
	s, _ := testStore(10, time.Hour)
	s.set("a", chatSession{ID: "s_1"})
	s.set("a", chatSession{ID: "s_1", LastJobID: "job"}) // same session, updated
	require.Empty(t, s.takeRetired())
	s.set("a", chatSession{ID: "s_2"})
	require.Equal(t, []string{"s_1"}, s.takeRetired())
	s.drop("a")
	require.Equal(t, []string{"s_2"}, s.takeRetired())
}

func TestSessionStore_InFlightSessionIsEndedAfterRelease(t *testing.T) {
	t.Parallel()
	s, _ := testStore(10, time.Hour)
	s.set("a", chatSession{ID: "s_1"})
	first := s.acquire("a")
	second := s.acquire("a")
	s.drop("a") // rotated while two turns use it
	require.Empty(t, s.takeRetired(), "not ended while in use")
	s.release(first.ID)
	require.Empty(t, s.takeRetired())
	s.release(second.ID)
	require.Equal(t, []string{"s_1"}, s.takeRetired(), "ended once the last turn releases it")
}

func TestSessionStore_PendingEndsAreBoundedAndCounted(t *testing.T) {
	t.Parallel()
	s, _ := testStore(10, time.Hour)
	dropped := 0
	s.dropped = func(n int) { dropped += n }
	s.mu.Lock()
	for i := 0; i < maxPendingEnds+5; i++ {
		s.retireLocked("x")
	}
	s.mu.Unlock()
	require.Len(t, s.takeRetired(), maxPendingEnds)
	require.Equal(t, 5, dropped, "drops are reported, not silent")
}

func TestSessionStore_ConcurrentUse(t *testing.T) {
	t.Parallel()
	s, _ := testStore(4, time.Hour)
	var wg sync.WaitGroup
	for i := range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			key := string(rune('a' + i%6))
			sess := s.acquire(key)
			if sess.ID == "" {
				sess = chatSession{ID: key + "_s"}
				s.set(key, sess)
				s.hold(sess.ID)
			}
			s.release(sess.ID)
		}()
	}
	wg.Wait()
	s.mu.Lock()
	defer s.mu.Unlock()
	require.Empty(t, s.inUse, "every hold released")
}

func TestSessionStore_EndRetiredCallsEndSession(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	var ended []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.True(t, strings.HasSuffix(r.URL.Path, "/EndSession"))
		var req struct {
			SessionID string `json:"session_id"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		mu.Lock()
		ended = append(ended, req.SessionID)
		mu.Unlock()
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(srv.Close)

	s, clk := testStore(10, time.Hour)
	s.set("a", chatSession{ID: "s_a"})
	s.set("b", chatSession{ID: "s_b"})
	s.drop("a")
	clk.t = clk.t.Add(2 * time.Hour)
	s.EndRetired(context.Background(), chatagentclient.New(srv.URL, srv.Client()))
	require.ElementsMatch(t, []string{"s_a", "s_b"}, ended)
}

func TestSessionStore_RecachedSessionIsNotEndedByAnOldDeferral(t *testing.T) {
	t.Parallel()
	s, _ := testStore(10, time.Hour)
	s.set("a", chatSession{ID: "s_1"})
	held := s.acquire("a")
	s.drop("a")                                        // retirement deferred: in use
	s.set("a", chatSession{ID: "s_1", LastJobID: "j"}) // cached again (same session)
	s.release(held.ID)
	require.Empty(t, s.takeRetired(), "a re-cached session is not ended")
	require.Equal(t, "s_1", s.get("a").ID)
}
