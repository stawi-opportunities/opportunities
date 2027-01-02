package sourceverify

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/lib/pq"

	"github.com/stawi-opportunities/opportunities/pkg/connectors"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
)

type recordingSourceStore struct {
	mu     sync.Mutex
	source *domain.Source
	saved  int
}

func (s *recordingSourceStore) GetByID(context.Context, string) (*domain.Source, error) {
	return s.source, nil
}

func (s *recordingSourceStore) SaveVerificationReport(context.Context, string, *domain.VerificationReport, domain.SourceStatus, time.Time) error {
	s.mu.Lock()
	s.saved++
	s.mu.Unlock()
	return nil
}

func (s *recordingSourceStore) Approve(context.Context, string, string, time.Time) error {
	return nil
}

func TestDispatcherLocalVerifyAsyncWaitsAndDetachesContext(t *testing.T) {
	reg := minimalRegistry(t)
	connReg := connectors.NewRegistry()
	connReg.Register(&stubConnector{
		t:     domain.SourceGenericHTML,
		items: []domain.ExternalOpportunity{{Title: "Senior Engineer", Kind: "job"}},
	})
	v := NewVerifier(Config{
		HTTP:       &stubHTTP{status: 200, body: "ok"},
		Connectors: connReg,
		Registry:   reg,
		OptOuts:    optedOut,
	})
	store := &recordingSourceStore{source: &domain.Source{
		BaseModel: domain.BaseModel{ID: "s1"},
		Type:      domain.SourceGenericHTML,
		BaseURL:   "https://example.com/jobs",
		Kinds:     pq.StringArray{"job"},
	}}
	d := NewDispatcherWithGoroutine(v, store)

	parent, cancel := context.WithCancel(context.Background())
	cancel()
	d.VerifyAsync(parent, "s1")

	if err := d.Wait(); err != nil {
		t.Fatalf("Wait() error = %v, want nil", err)
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	if store.saved != 1 {
		t.Fatalf("saved reports = %d, want 1", store.saved)
	}
}
