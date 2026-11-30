package v1

import (
	"context"
	"sync"
	"time"

	"github.com/hashicorp/golang-lru/v2/simplelru"
	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/pkg/background"
	"github.com/stawi-opportunities/opportunities/pkg/chatagentclient"
	"github.com/stawi-opportunities/opportunities/pkg/telemetry"
)

// Session cache bounds: at most sessionCacheSize sessions, each forgotten
// after sessionCacheTTL idle. A forgotten session is ended in chat-agent and
// the seeker's next turn opens a fresh one.
const (
	sessionCacheSize = 10_000
	sessionCacheTTL  = 2 * time.Hour
	// maxPendingEnds bounds retired sessions waiting to be ended.
	maxPendingEnds = 1_000
	// sessionEndInterval is how often retired sessions are ended and idle
	// ones swept.
	sessionEndInterval = 15 * time.Second
)

// chatSession is the cached chat-agent session for one (candidate,
// context_key). LastJobID is the job the transcript's latest reference
// names, so consecutive turns about the same job record it once.
type chatSession struct {
	ID        string
	LastJobID string
}

type sessionEntry struct {
	sess     chatSession
	lastUsed time.Time
}

// ChatSessionStore is an in-process LRU of chat-agent sessions per (candidate,
// context_key) with an idle TTL. Every operation holds one mutex, so a
// replace, an eviction or an expiry is atomic with the lookup that caused
// it. A session that leaves the cache is retired: queued to be ended in
// chat-agent by the store's background loop, never on a request path, and
// only once no turn is still using it.
type ChatSessionStore struct {
	mu       sync.Mutex
	lru      *simplelru.LRU[string, sessionEntry]
	ttl      time.Duration
	now      func() time.Time
	inUse    map[string]int  // session id → turns in flight
	deferred map[string]bool // retired while in use
	pending  []string
	dropped  func(n int)
}

func newSessionStore(size int, ttl time.Duration) *ChatSessionStore {
	s := &ChatSessionStore{
		ttl:      ttl,
		now:      time.Now,
		inUse:    map[string]int{},
		deferred: map[string]bool{},
		dropped:  telemetry.RecordChatSessionEndsDropped,
	}
	// NewLRU only fails for a non-positive size.
	s.lru, _ = simplelru.NewLRU[string, sessionEntry](size, func(_ string, e sessionEntry) {
		s.retireLocked(e.sess.ID)
	})
	return s
}

// NewChatSessionStore returns the session cache the chat handler and its
// background loop share.
func NewChatSessionStore() *ChatSessionStore {
	return newSessionStore(sessionCacheSize, sessionCacheTTL)
}

func (s *ChatSessionStore) retireLocked(id string) {
	if id == "" {
		return
	}
	if s.inUse[id] > 0 {
		s.deferred[id] = true
		return
	}
	s.pending = append(s.pending, id)
	if over := len(s.pending) - maxPendingEnds; over > 0 {
		s.pending = s.pending[over:]
		if s.dropped != nil {
			s.dropped(over)
		}
	}
}

func (s *ChatSessionStore) expired(e sessionEntry) bool {
	return s.ttl > 0 && s.now().Sub(e.lastUsed) > s.ttl
}

// acquire returns the live session for key and marks it in use until
// release. An idle-expired session is retired and reported as absent.
func (s *ChatSessionStore) acquire(key string) chatSession {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.lru.Get(key)
	if !ok {
		return chatSession{}
	}
	if s.expired(e) {
		s.lru.Remove(key)
		return chatSession{}
	}
	e.lastUsed = s.now()
	s.lru.Add(key, e)
	s.inUse[e.sess.ID]++
	return e.sess
}

// hold marks a session in use (one just created by this request).
func (s *ChatSessionStore) hold(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.inUse[id]++
}

// release ends one turn's use of a session; a session retired meanwhile is
// queued to be ended once its last turn releases it.
func (s *ChatSessionStore) release(id string) {
	if id == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.inUse[id]--; s.inUse[id] > 0 {
		return
	}
	delete(s.inUse, id)
	if s.deferred[id] {
		delete(s.deferred, id)
		s.retireLocked(id)
	}
}

// set stores sess under key. A different session already there (live or
// idle-expired) is retired.
func (s *ChatSessionStore) set(key string, sess chatSession) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if old, ok := s.lru.Peek(key); ok && old.sess.ID != sess.ID {
		s.lru.Remove(key)
	}
	// Cached again: a retirement deferred while it was in use no longer
	// applies, or its release would end a live session.
	delete(s.deferred, sess.ID)
	s.lru.Add(key, sessionEntry{sess: sess, lastUsed: s.now()})
}

// get returns the session for key without marking it in use.
func (s *ChatSessionStore) get(key string) chatSession {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.lru.Peek(key)
	if !ok || s.expired(e) {
		return chatSession{}
	}
	return e.sess
}

// drop forgets a session so the next turn opens a fresh one.
func (s *ChatSessionStore) drop(key string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lru.Remove(key)
}

// sweep retires every idle-expired session.
func (s *ChatSessionStore) sweep() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, k := range s.lru.Keys() {
		if e, ok := s.lru.Peek(k); ok && s.expired(e) {
			s.lru.Remove(k)
		}
	}
}

// takeRetired returns and clears the sessions waiting to be ended.
func (s *ChatSessionStore) takeRetired() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.pending
	s.pending = nil
	return out
}

// EndRetired sweeps idle sessions and ends every retired one in chat-agent.
// Best effort: a failure is logged and the session is left to the agent's
// own lifecycle.
func (s *ChatSessionStore) EndRetired(ctx context.Context, client *chatagentclient.Client) {
	s.sweep()
	for _, id := range s.takeRetired() {
		if ctx.Err() != nil {
			return
		}
		if err := client.EndSession(ctx, id, "retired by matching"); err != nil {
			util.Log(ctx).WithError(err).WithField("session_id", id).Debug("me/chat: end retired session failed")
		}
	}
}

// Loop ends retired sessions every interval. Register it through
// background.Option; it stops with the service, and the cache itself runs
// no goroutine.
func (s *ChatSessionStore) Loop(client *chatagentclient.Client, interval time.Duration) background.Loop {
	return background.Loop{Name: "chat-session-ends", Run: func(ctx context.Context) error {
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return nil
			case <-t.C:
				s.EndRetired(ctx, client)
			}
		}
	}}
}

// SessionEndLoop is the chat handler's background loop for its session
// store.
func SessionEndLoop(store *ChatSessionStore, client *chatagentclient.Client) background.Loop {
	return store.Loop(client, sessionEndInterval)
}
