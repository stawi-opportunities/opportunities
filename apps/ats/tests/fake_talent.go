package tests

import (
	"context"
	"sync"
	"time"

	"github.com/stawi-opportunities/opportunities/apps/ats/service/models"
)

// FakeTalent stands in for opportunities-matching's consented talent API
// (an external service to the ATS): Consent opts a profile in.
type FakeTalent struct {
	mu      sync.Mutex
	consent map[string]time.Time
}

func NewFakeTalent() *FakeTalent { return &FakeTalent{consent: map[string]time.Time{}} }

// Consent opts profileID in to employer discovery.
func (f *FakeTalent) Consent(profileID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.consent[profileID] = time.Now().UTC()
}

func (f *FakeTalent) ListForJob(_ context.Context, _, _, _, _, _ string, limit int) ([]models.TalentHit, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]models.TalentHit, 0, len(f.consent))
	for p := range f.consent {
		if len(out) == limit {
			break
		}
		out = append(out, models.TalentHit{ProfileID: p, CandidateID: "cand-" + p, Score: 0.9, Summary: "consented " + p})
	}
	return out, nil
}

func (f *FakeTalent) ConsentedAt(_ context.Context, profileID string) (*time.Time, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	t, ok := f.consent[profileID]
	if !ok {
		return nil, nil
	}
	return &t, nil
}

// FakeCatalog stands in for matching's listing state: every listing is
// live unless Hide marks it held or removed.
type FakeCatalog struct {
	mu     sync.Mutex
	hidden map[string]bool
}

// Hide makes id not live (held for review, removed, expired).
func (f *FakeCatalog) Hide(id string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.hidden == nil {
		f.hidden = map[string]bool{}
	}
	f.hidden[id] = true
}

func (f *FakeCatalog) ListingLive(_ context.Context, id string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return !f.hidden[id], nil
}
