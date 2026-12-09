package service

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/stawi-opportunities/opportunities/pkg/crawlpolicy"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	eventsv1 "github.com/stawi-opportunities/opportunities/pkg/events/v1"
)

type fakeSourceUpserter struct {
	upserts []string
	rows    map[string]*domain.Source
}

func newFakeUpserter() *fakeSourceUpserter {
	return &fakeSourceUpserter{rows: map[string]*domain.Source{}}
}

func (r *fakeSourceUpserter) GetByID(_ context.Context, id string) (*domain.Source, error) {
	s, ok := r.rows[id]
	if !ok {
		return nil, nil
	}
	cp := *s
	return &cp, nil
}
func (r *fakeSourceUpserter) InsertIfAbsent(_ context.Context, s *domain.Source) (bool, error) {
	r.upserts = append(r.upserts, s.BaseURL)
	if _, ok := r.rows[s.BaseURL]; ok {
		return false, nil
	}
	r.rows[s.BaseURL] = s
	return true, nil
}

func TestSourceDiscoveredUpsertsNewURL(t *testing.T) {
	repo := newFakeUpserter()
	repo.rows["s-origin"] = &domain.Source{
		BaseModel: domain.BaseModel{ID: "s-origin"},
		BaseURL:   "https://example.com",
		Status:    domain.SourceActive,
	}
	h := NewSourceDiscoveredHandler(repo, nil)

	env := eventsv1.NewEnvelope(eventsv1.TopicSourcesDiscovered, eventsv1.SourceDiscoveredV1{
		DiscoveredURL: "https://anotherboard.example/careers",
		SourceID:      "s-origin",
		Country:       "KE",
	})
	raw, _ := json.Marshal(env)
	rm := json.RawMessage(raw)
	if err := h.Execute(context.Background(), &rm); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if len(repo.upserts) != 1 {
		t.Fatalf("upserts=%v, want one", repo.upserts)
	}

	// New source must land in SourcePending so the scheduler does not
	// pick it up before an operator (or the verifier auto-promotion path)
	// has approved it.
	saved := repo.rows["https://anotherboard.example"]
	if saved == nil {
		t.Fatalf("expected upsert to record under base URL key")
	}
	if saved.Status != domain.SourcePending {
		t.Errorf("Status=%q want %q", saved.Status, domain.SourcePending)
	}
	if saved.DiscoveredBy != DiscoveredByCrawlLink || saved.DiscoveryReview != domain.DiscoveryReviewPending {
		t.Errorf("discovery = %q/%q, want %q/pending", saved.DiscoveredBy, saved.DiscoveryReview, DiscoveredByCrawlLink)
	}
	if saved.AutoApprove {
		t.Errorf("AutoApprove=true on a discovered source; should default to false")
	}
}

// TestSourceDiscoveredDropsManagedATSHosts verifies a discovered individual
// board on a multi-tenant ATS platform (greenhouse/lever/ashby) is dropped —
// those platforms are owned by a single aggregate source, and minting a
// per-company row would create a connector-less source that errors forever.
func TestSourceDiscoveredDropsManagedATSHosts(t *testing.T) {
	for _, u := range []string{
		"https://boards.greenhouse.io/stripe",
		"https://jobs.lever.co/revolut",
		"https://jobs.ashbyhq.com/openai",
		"https://job-boards.greenhouse.io/airbnb/jobs/123",
	} {
		t.Run(u, func(t *testing.T) {
			repo := newFakeUpserter()
			repo.rows["s-origin"] = &domain.Source{
				BaseModel: domain.BaseModel{ID: "s-origin"},
				BaseURL:   "https://example.com",
				Status:    domain.SourceActive,
			}
			h := NewSourceDiscoveredHandler(repo, nil)
			env := eventsv1.NewEnvelope(eventsv1.TopicSourcesDiscovered, eventsv1.SourceDiscoveredV1{
				DiscoveredURL: u, SourceID: "s-origin", Country: "KE",
			})
			raw, _ := json.Marshal(env)
			rm := json.RawMessage(raw)
			if err := h.Execute(context.Background(), &rm); err != nil {
				t.Fatalf("Execute: %v", err)
			}
			if len(repo.upserts) != 0 {
				t.Fatalf("managed ATS host should be dropped, got upserts=%v", repo.upserts)
			}
		})
	}
}

// TestSourceDiscoveredDroppedFromUnapprovedOrigin verifies that the
// handler refuses to mint a new source when the origin that emitted
// the discovery is itself not yet approved. Without this gate a freshly
// discovered (and still-pending) source could mint *more* pending
// sources if a crawl ever ran against it, fanning out unverified
// domains into the platform.
func TestSourceDiscoveredDroppedFromUnapprovedOrigin(t *testing.T) {
	for _, status := range []domain.SourceStatus{
		domain.SourcePending, domain.SourceVerifying, domain.SourceVerified,
		domain.SourceRejected, domain.SourcePaused, domain.SourceBlocked,
		domain.SourceDisabled,
	} {
		t.Run(string(status), func(t *testing.T) {
			repo := newFakeUpserter()
			repo.rows["s-origin"] = &domain.Source{
				BaseModel: domain.BaseModel{ID: "s-origin"},
				BaseURL:   "https://example.com",
				Status:    status,
			}
			h := NewSourceDiscoveredHandler(repo, nil)
			env := eventsv1.NewEnvelope(eventsv1.TopicSourcesDiscovered, eventsv1.SourceDiscoveredV1{
				DiscoveredURL: "https://otherboard.example/careers",
				SourceID:      "s-origin",
			})
			raw, _ := json.Marshal(env)
			rm := json.RawMessage(raw)
			if err := h.Execute(context.Background(), &rm); err != nil {
				t.Fatalf("Execute: %v", err)
			}
			if len(repo.upserts) != 0 {
				t.Errorf("status=%s upserts=%v, want none", status, repo.upserts)
			}
		})
	}
}

// TestSourceDiscoveredAcceptedFromDegradedOrigin covers the
// "transiently unhealthy but previously approved" path. Degraded
// sources have already passed approval at least once, so the
// discovery they emit is still trustworthy.
func TestSourceDiscoveredAcceptedFromDegradedOrigin(t *testing.T) {
	repo := newFakeUpserter()
	repo.rows["s-origin"] = &domain.Source{
		BaseModel: domain.BaseModel{ID: "s-origin"},
		BaseURL:   "https://example.com",
		Status:    domain.SourceDegraded,
	}
	h := NewSourceDiscoveredHandler(repo, nil)
	env := eventsv1.NewEnvelope(eventsv1.TopicSourcesDiscovered, eventsv1.SourceDiscoveredV1{
		DiscoveredURL: "https://degraded-found.example/careers",
		SourceID:      "s-origin",
	})
	raw, _ := json.Marshal(env)
	rm := json.RawMessage(raw)
	if err := h.Execute(context.Background(), &rm); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if len(repo.upserts) != 1 {
		t.Fatalf("upserts=%v, want one", repo.upserts)
	}
}

func TestSourceDiscoveredSkipsSameDomain(t *testing.T) {
	repo := newFakeUpserter()
	repo.rows["s-origin"] = &domain.Source{
		BaseModel: domain.BaseModel{ID: "s-origin"},
		BaseURL:   "https://example.com",
	}
	h := NewSourceDiscoveredHandler(repo, nil)

	env := eventsv1.NewEnvelope(eventsv1.TopicSourcesDiscovered, eventsv1.SourceDiscoveredV1{
		DiscoveredURL: "https://example.com/another-page",
		SourceID:      "s-origin",
	})
	raw, _ := json.Marshal(env)
	rm := json.RawMessage(raw)
	_ = h.Execute(context.Background(), &rm)

	if len(repo.upserts) != 0 {
		t.Fatalf("same-domain URL must be skipped, got upserts=%v", repo.upserts)
	}
}

func TestSourceDiscoveredSkipsBlocklistedDomain(t *testing.T) {
	repo := newFakeUpserter()
	repo.rows["s-origin"] = &domain.Source{
		BaseModel: domain.BaseModel{ID: "s-origin"},
		BaseURL:   "https://example.com",
	}
	h := NewSourceDiscoveredHandler(repo, nil)

	env := eventsv1.NewEnvelope(eventsv1.TopicSourcesDiscovered, eventsv1.SourceDiscoveredV1{
		DiscoveredURL: "https://linkedin.com/jobs/apply/foo",
		SourceID:      "s-origin",
	})
	raw, _ := json.Marshal(env)
	rm := json.RawMessage(raw)
	_ = h.Execute(context.Background(), &rm)

	if len(repo.upserts) != 0 {
		t.Fatalf("blocked domain must be skipped, got upserts=%v", repo.upserts)
	}
}

func TestSourceDiscoveredDropsEventIfOriginMissing(t *testing.T) {
	// No rows seeded in the repo, so GetByID returns (nil, nil) for any id.
	repo := newFakeUpserter()
	h := NewSourceDiscoveredHandler(repo, nil)

	env := eventsv1.NewEnvelope(eventsv1.TopicSourcesDiscovered, eventsv1.SourceDiscoveredV1{
		DiscoveredURL: "https://newboard.example/careers",
		SourceID:      "origin-that-does-not-exist",
	})
	raw, _ := json.Marshal(env)
	rm := json.RawMessage(raw)

	if err := h.Execute(context.Background(), &rm); err != nil {
		t.Fatalf("Execute should return nil when origin is missing, got: %v", err)
	}
	if len(repo.upserts) != 0 {
		t.Fatalf("missing origin must not upsert, got upserts=%v", repo.upserts)
	}
}

// Re-discovering a known domain must not touch the existing source: the
// operator's name, kinds and status stay.
func TestSourceDiscoveredKeepsExistingSource(t *testing.T) {
	repo := newFakeUpserter()
	repo.rows["s-origin"] = &domain.Source{
		BaseModel: domain.BaseModel{ID: "s-origin"},
		BaseURL:   "https://example.com",
		Status:    domain.SourceActive,
	}
	existing := &domain.Source{BaseURL: "https://anotherboard.example", Name: "Operator name", Status: domain.SourceActive}
	repo.rows["https://anotherboard.example"] = existing
	h := NewSourceDiscoveredHandler(repo, nil)

	raw, _ := json.Marshal(eventsv1.NewEnvelope(eventsv1.TopicSourcesDiscovered, eventsv1.SourceDiscoveredV1{
		DiscoveredURL: "https://anotherboard.example/careers", SourceID: "s-origin", Country: "KE",
	}))
	rm := json.RawMessage(raw)
	if err := h.Execute(context.Background(), &rm); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if got := repo.rows["https://anotherboard.example"]; got != existing || got.Name != "Operator name" || got.Status != domain.SourceActive {
		t.Fatalf("existing source changed: %+v", got)
	}
}

// A discovered link to a career site on the opt-out list mints no source,
// even on a host other employers share; another employer's site on that host
// still does. A site whose terms once kept it out is not skipped for that.
func TestSourceDiscoveredSkipsOptedOutSite(t *testing.T) {
	optOuts := crawlpolicy.StaticOptOuts(crawlpolicy.NewOptOutList([]crawlpolicy.OptOutRule{
		{Kind: crawlpolicy.OptOutURLPrefix, Value: "https://estm.fa.em2.oraclecloud.com/hcmUI/CandidateExperience/en/sites/CX_1"},
	}))
	for u, want := range map[string]int{
		"https://estm.fa.em2.oraclecloud.com/hcmUI/CandidateExperience/en/sites/CX_1/job/38332": 0,
		"https://estm.fa.em2.oraclecloud.com/hcmUI/CandidateExperience/en/sites/CX_5001/job/12": 1,
		"https://www.brightermonday.co.ke/listings/accountant-1":                                1,
	} {
		repo := newFakeUpserter()
		repo.rows["s-origin"] = &domain.Source{
			BaseModel: domain.BaseModel{ID: "s-origin"},
			BaseURL:   "https://example.com",
			Status:    domain.SourceActive,
		}
		h := NewSourceDiscoveredHandler(repo, nil).WithOptOuts(optOuts)
		env := eventsv1.NewEnvelope(eventsv1.TopicSourcesDiscovered, eventsv1.SourceDiscoveredV1{
			DiscoveredURL: u,
			SourceID:      "s-origin",
		})
		raw, _ := json.Marshal(env)
		rm := json.RawMessage(raw)
		if err := h.Execute(context.Background(), &rm); err != nil {
			t.Fatalf("%s: %v", u, err)
		}
		if len(repo.upserts) != want {
			t.Errorf("%s: upserts=%v, want %d", u, repo.upserts, want)
		}
	}
}

type brokenOptOuts struct{}

func (brokenOptOuts) OptOutList(context.Context) (crawlpolicy.OptOutList, error) {
	return crawlpolicy.OptOutList{}, errors.New("db down")
}

// An unreadable opt-out list fails the event (redelivered), minting nothing.
func TestSourceDiscoveredRetriesWhenOptOutListUnreadable(t *testing.T) {
	repo := newFakeUpserter()
	repo.rows["s-origin"] = &domain.Source{BaseModel: domain.BaseModel{ID: "s-origin"}, BaseURL: "https://example.com", Status: domain.SourceActive}
	h := NewSourceDiscoveredHandler(repo, nil).WithOptOuts(brokenOptOuts{})
	raw, _ := json.Marshal(eventsv1.NewEnvelope(eventsv1.TopicSourcesDiscovered, eventsv1.SourceDiscoveredV1{
		DiscoveredURL: "https://jobs.newboard.example/", SourceID: "s-origin"}))
	rm := json.RawMessage(raw)
	err := h.Execute(context.Background(), &rm)
	if !errors.Is(err, crawlpolicy.ErrOptOutUnavailable) {
		t.Fatalf("err = %v, want ErrOptOutUnavailable", err)
	}
	if len(repo.upserts) != 0 {
		t.Fatalf("upserts = %v", repo.upserts)
	}
}
