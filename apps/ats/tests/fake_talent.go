package tests

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/stawi-opportunities/opportunities/apps/ats/service/business"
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

// FakePortfolios stands in for matching's /_internal/portfolio: it records
// which profiles were asked for.
type FakePortfolios struct {
	mu     sync.Mutex
	byID   map[string]*models.Portfolio
	Asked  []string
	Failed error
}

func NewFakePortfolios() *FakePortfolios {
	return &FakePortfolios{byID: map[string]*models.Portfolio{}}
}

// Set stores a profile's portfolio.
func (f *FakePortfolios) Set(profileID string, p *models.Portfolio) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.byID[profileID] = p
}

func (f *FakePortfolios) Portfolio(_ context.Context, profileID string) (*models.Portfolio, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Asked = append(f.Asked, profileID)
	if f.Failed != nil {
		return nil, f.Failed
	}
	if p, ok := f.byID[profileID]; ok {
		return p, nil
	}
	return &models.Portfolio{}, nil
}

// FakeCatalog stands in for matching's listing state: every listing is
// live unless Hide marks it held or removed.
type FakeCatalog struct {
	mu       sync.Mutex
	hidden   map[string]bool
	failing  map[string]bool
	standing business.EmployerStanding
	standErr error
}

// SetEmployerStanding sets the moderation history returned for every
// workspace (confirmed scam flags / removed listings).
func (f *FakeCatalog) SetEmployerStanding(s business.EmployerStanding) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.standing = s
}

// FailEmployerStanding makes the standing lookup fail.
func (f *FakeCatalog) FailEmployerStanding(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.standErr = err
}

func (f *FakeCatalog) EmployerStanding(_ context.Context, _, _ string) (business.EmployerStanding, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.standErr != nil {
		return business.EmployerStanding{}, f.standErr
	}
	return f.standing, nil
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
	if f.failing[id] {
		return false, fmt.Errorf("catalog unreachable for %s", id)
	}
	return !f.hidden[id], nil
}

// Fail makes the listing state of id unreadable (the catalog errors).
func (f *FakeCatalog) Fail(id string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failing == nil {
		f.failing = map[string]bool{}
	}
	f.failing[id] = true
}
