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

	"github.com/pitabwire/frame/v3"
	"github.com/pitabwire/frame/v3/frametests"

	"github.com/stawi-opportunities/opportunities/pkg/candidatestore"
	eventsv1 "github.com/stawi-opportunities/opportunities/pkg/events/v1"
	"github.com/stawi-opportunities/opportunities/pkg/frametest"
	"github.com/stawi-opportunities/opportunities/pkg/freetier"
	"github.com/stawi-opportunities/opportunities/pkg/matching"
)

// fakeCandidateStore implements the reader interface used by the match handler.
type fakeCandidateStore struct {
	emb   eventsv1.CandidateEmbeddingV1
	prefs eventsv1.PreferencesUpdatedV1
	err   error
}

func (f *fakeCandidateStore) LatestEmbedding(_ context.Context, _ string) (eventsv1.CandidateEmbeddingV1, error) {
	return f.emb, f.err
}
func (f *fakeCandidateStore) LatestPreferences(_ context.Context, _ string) (eventsv1.PreferencesUpdatedV1, error) {
	return f.prefs, nil
}

// fakeSearchIndex returns canned results.
type fakeSearchIndex struct {
	rows []SearchHit
	err  error
}

func (f *fakeSearchIndex) KNNWithFilters(_ context.Context, _ SearchRequest) ([]SearchHit, error) {
	return f.rows, f.err
}

type matchReadyCollector struct {
	mu  sync.Mutex
	got []eventsv1.Envelope[eventsv1.MatchesReadyV1]
}

func (c *matchReadyCollector) Name() string                        { return eventsv1.TopicCandidateMatchesReady }
func (c *matchReadyCollector) PayloadType() any                    { var raw json.RawMessage; return &raw }
func (c *matchReadyCollector) Validate(context.Context, any) error { return nil }
func (c *matchReadyCollector) Execute(_ context.Context, payload any) error {
	raw := payload.(*json.RawMessage)
	var env eventsv1.Envelope[eventsv1.MatchesReadyV1]
	if err := json.Unmarshal(*raw, &env); err != nil {
		return err
	}
	c.mu.Lock()
	c.got = append(c.got, env)
	c.mu.Unlock()
	return nil
}
func (c *matchReadyCollector) Len() int { c.mu.Lock(); defer c.mu.Unlock(); return len(c.got) }

func TestMatchHandlerReturnsScoredTopK(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ctx, svc := frame.NewServiceWithContext(ctx,
		frame.WithName("match-test"),
		frametests.WithNoopDriver(),
	)
	defer svc.Stop(ctx)

	col := &matchReadyCollector{}
	svc.EventsManager().Add(col)
	go func() { _ = svc.Run(ctx, "") }()
	frametest.WaitPublisherReady(t, svc, eventsv1.TopicCandidateMatchesReady, 5*time.Second)

	jobBlob, _ := json.Marshal(map[string]any{
		"target_roles": []string{"backend-engineer"},
		"salary_min":   70000,
		"currency":     "USD",
		"locations":    map[string]any{"cities": []string{"KE"}, "remote_ok": true},
	})
	handler := MatchHandler(MatchDeps{
		Svc:      svc,
		FreeTier: freetier.AllPaid(), // the paid product
		Store: &fakeCandidateStore{
			emb:   eventsv1.CandidateEmbeddingV1{CandidateID: "cnd_1", CVVersion: 2, Vector: []float32{0.1, 0.2, 0.3}},
			prefs: eventsv1.PreferencesUpdatedV1{CandidateID: "cnd_1", OptIns: map[string]json.RawMessage{"job": jobBlob}},
		},
		Search: &fakeSearchIndex{rows: []SearchHit{
			{CanonicalID: "can_a", Slug: "job-a", Title: "Senior Backend", ApplyURL: "https://example.test/apply/a", Score: 0.92},
			{CanonicalID: "can_b", Slug: "job-b", Title: "Staff Backend", ApplyURL: "https://example.test/apply/b", Score: 0.81},
			{CanonicalID: "can_c", Slug: "job-c", Title: "Mid Backend", ApplyURL: "https://example.test/apply/c", Score: 0.70},
		}},
		TopK: 2,
	})

	req := httptest.NewRequest(http.MethodGet, "/candidates/match?candidate_id=cnd_1", nil)
	rec := httptest.NewRecorder()
	handler(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}

	var resp matchResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v body=%s", err, rec.Body.String())
	}
	if len(resp.Matches) != 2 {
		t.Fatalf("matches=%d, want 2", len(resp.Matches))
	}
	if resp.Matches[0].CanonicalID != "can_a" {
		t.Fatalf("order wrong: %+v", resp.Matches)
	}
	if resp.Matches[0].ApplyURL != "https://example.test/apply/a" {
		t.Fatalf("apply_url missing from response: %+v", resp.Matches[0])
	}

	frametest.WaitUntil(ctx, func() bool { return col.Len() == 1 })
	if col.Len() != 1 {
		t.Fatalf("MatchesReadyV1 not emitted")
	}
	col.mu.Lock()
	emittedURL := col.got[0].Payload.Matches[0].ApplyURL
	col.mu.Unlock()
	if emittedURL != "https://example.test/apply/a" {
		t.Fatalf("apply_url missing from event: %q", emittedURL)
	}
}

func TestMatchHandlerMissingEmbeddingReturns404(t *testing.T) {
	ctx, svc := frame.NewServiceWithContext(context.Background(),
		frame.WithName("match-404"),
		frametests.WithNoopDriver(),
	)
	defer svc.Stop(ctx)

	handler := MatchHandler(MatchDeps{
		Svc:      svc,
		FreeTier: freetier.AllPaid(), // the paid product
		Store:    &fakeCandidateStore{err: candidatestore.ErrNotFound},
	})

	req := httptest.NewRequest(http.MethodGet, "/candidates/match?candidate_id=cnd_missing", nil)
	rec := httptest.NewRecorder()
	handler(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status=%d, want 404", rec.Code)
	}
}

// A client that goes away once its matches are computed must not drop the
// matches-ready side effects: they run on the service context.
func TestMatchHandler_SideEffectsSurviveClientDisconnect(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ctx, svc := frame.NewServiceWithContext(ctx,
		frame.WithName("match-disconnect"),
		frametests.WithNoopDriver(),
	)
	defer svc.Stop(ctx)
	col := &matchReadyCollector{}
	svc.EventsManager().Add(col)
	go func() { _ = svc.Run(ctx, "") }()
	frametest.WaitPublisherReady(t, svc, eventsv1.TopicCandidateMatchesReady, 5*time.Second)

	jobBlob, _ := json.Marshal(map[string]any{"target_roles": []string{"backend-engineer"}})
	handler := MatchHandler(MatchDeps{
		Svc:        svc,
		ServiceCtx: ctx,
		FreeTier:   freetier.AllPaid(),
		Store: &fakeCandidateStore{
			emb:   eventsv1.CandidateEmbeddingV1{CandidateID: "cnd_gone", CVVersion: 1, Vector: []float32{0.1, 0.2, 0.3}},
			prefs: eventsv1.PreferencesUpdatedV1{CandidateID: "cnd_gone", OptIns: map[string]json.RawMessage{"job": jobBlob}},
		},
		Search: &fakeSearchIndex{rows: []SearchHit{{CanonicalID: "can_a", Slug: "job-a", Title: "Backend", Score: 0.9}}},
		TopK:   1,
	})
	reqCtx, disconnect := context.WithCancel(context.Background())
	disconnect() // the client is already gone when the side effects run
	req := httptest.NewRequest(http.MethodGet, "/candidates/match?candidate_id=cnd_gone", nil).WithContext(reqCtx)
	rec := httptest.NewRecorder()

	handler(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	frametest.WaitUntil(ctx, func() bool { return col.Len() > 0 })
	if col.Len() != 1 {
		t.Fatalf("MatchesReadyV1 dropped after the client disconnected")
	}
}

type freeTierResolver struct{}

func (freeTierResolver) Paid(context.Context, string) (bool, error) { return false, nil }

type countingSearch struct{ calls int }

func (c *countingSearch) KNNWithFilters(context.Context, SearchRequest) ([]SearchHit, error) {
	c.calls++
	return []SearchHit{{CanonicalID: "can_a", Score: 0.95}}, nil
}

type lockedShortlist struct{ locked int }

func (l lockedShortlist) FreeShortlist(context.Context, string, int, int, float64) (matching.FreeShortlist, error) {
	return matching.FreeShortlist{Unlocked: []string{}, Rows: []matching.FreeShortlistRow{}, LockedCount: l.locked}, nil
}

// A free (unsubscribed) seeker is not matched on request: no search runs,
// no matches are returned, and the response says matching needs a
// subscription, with the count of matches they are missing.
func TestMatchHandler_FreeSeekerIsNotMatched(t *testing.T) {
	search := &countingSearch{}
	handler := MatchHandler(MatchDeps{
		FreeTier: &freetier.Gate{Limits: freetier.Default(), Tier: freeTierResolver{}, Shortlist: lockedShortlist{locked: 4}},
		Store: &fakeCandidateStore{
			emb: eventsv1.CandidateEmbeddingV1{CandidateID: "cnd_free", CVVersion: 1, Vector: []float32{0.1, 0.2, 0.3}},
		},
		Search: search,
		TopK:   5,
	})
	rec := httptest.NewRecorder()
	handler(rec, httptest.NewRequest(http.MethodGet, "/candidates/match?candidate_id=cnd_free", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var resp matchResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if search.calls != 0 {
		t.Fatalf("search ran %d times for a free seeker", search.calls)
	}
	if len(resp.Matches) != 0 || !resp.SubscriptionRequired || resp.LockedCount == nil || *resp.LockedCount != 4 {
		t.Fatalf("resp=%+v body=%s", resp, rec.Body.String())
	}
}

type shortlistWithRows struct {
	rows   []matching.FreeShortlistRow
	locked int
}

func (s shortlistWithRows) FreeShortlist(context.Context, string, int, int, float64) (matching.FreeShortlist, error) {
	unlocked := make([]string, 0, len(s.rows))
	for _, r := range s.rows {
		unlocked = append(unlocked, r.OpportunityID)
	}
	return matching.FreeShortlist{Unlocked: unlocked, Rows: s.rows, LockedCount: s.locked}, nil
}

// A free seeker gets their stored free shortlist rows with reasons, never a
// locked row or its reason; still no search runs on request.
func TestMatchHandler_FreeSeekerSeesStoredShortlistWithReasons(t *testing.T) {
	search := &countingSearch{}
	rows := []matching.FreeShortlistRow{{
		OpportunityID: "opp_visible", Slug: "job-visible", Title: "Visible Job", Company: "Co",
		Score: 0.91, Reason: "Matches your 4 years as Nurse · Nairobi, Kenya · Senior",
		FitExplanation: &matching.FitExplanation{
			Summary: "1 requirement matched from your CV/profile.",
			WhyNow: matching.FitWhyNow{
				Reason: matching.WhyNowProfilePreferences, Explanation: "Shown because this role matches your CV and job preferences.",
			},
		},
	}}
	handler := MatchHandler(MatchDeps{
		FreeTier: &freetier.Gate{
			Limits:    freetier.Default(),
			Tier:      freeTierResolver{},
			Shortlist: shortlistWithRows{rows: rows, locked: 4},
		},
		Store:  &fakeCandidateStore{},
		Search: search,
		TopK:   5,
	})
	rec := httptest.NewRecorder()
	handler(rec, httptest.NewRequest(http.MethodGet, "/candidates/match?candidate_id=cnd_free", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if search.calls != 0 {
		t.Fatalf("search ran %d times for a free seeker", search.calls)
	}
	var resp matchResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !resp.SubscriptionRequired || resp.LockedCount == nil || *resp.LockedCount != 4 {
		t.Fatalf("resp=%+v", resp)
	}
	if len(resp.Matches) != 1 {
		t.Fatalf("matches=%+v", resp.Matches)
	}
	row := resp.Matches[0]
	if row.CanonicalID != "opp_visible" || row.Reason != rows[0].Reason || row.FitExplanation == nil {
		t.Fatalf("visible row=%+v", row)
	}
	if row.Score != nil || row.ApplyURL != "" {
		t.Fatalf("free tier leaked score/apply: %+v", row)
	}
	if got := rec.Body.String(); !strings.Contains(got, "opp_visible") || strings.Contains(got, "Locked") {
		t.Fatalf("body=%s", got)
	}
}
