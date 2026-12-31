package applyengine

import (
	"fmt"
	"net/url"
	"strings"
	"time"
)

// Registry resolves a job to the first matching adapter, with one honest
// fallback adapter for generic external jobs. Core code never branches on a
// provider name; adapters register themselves.
type Registry struct {
	adapters []Adapter
	fallback Adapter
}

// NewRegistry returns an empty adapter registry.
func NewRegistry() *Registry { return &Registry{} }

// Register adds a non-fallback adapter. A duplicate key is rejected.
func (r *Registry) Register(a Adapter) error {
	if a == nil {
		return fmt.Errorf("%w: nil adapter", ErrInvalidInput)
	}
	key := a.Capabilities(Opportunity{}).Key
	if key == "" {
		return fmt.Errorf("%w: adapter key is required", ErrInvalidInput)
	}
	if r.Adapter(key) != nil {
		return fmt.Errorf("%w: duplicate adapter key %q", ErrInvalidInput, key)
	}
	r.adapters = append(r.adapters, a)
	return nil
}

// RegisterFallback sets the adapter used when no registered adapter matches
// (the generic external route).
func (r *Registry) RegisterFallback(a Adapter) error {
	if a == nil {
		return fmt.Errorf("%w: nil adapter", ErrInvalidInput)
	}
	if a.Capabilities(Opportunity{}).Key == "" {
		return fmt.Errorf("%w: adapter key is required", ErrInvalidInput)
	}
	r.fallback = a
	return nil
}

// Adapter returns the registered adapter with key, or nil.
func (r *Registry) Adapter(key string) Adapter {
	if r == nil {
		return nil
	}
	if r.fallback != nil && r.fallback.Capabilities(Opportunity{}).Key == key {
		return r.fallback
	}
	for _, a := range r.adapters {
		if a.Capabilities(Opportunity{}).Key == key {
			return a
		}
	}
	return nil
}

// Capabilities lists every registered adapter's declared capabilities.
func (r *Registry) Capabilities() []Capabilities {
	if r == nil {
		return nil
	}
	out := make([]Capabilities, 0, len(r.adapters)+1)
	for _, a := range r.adapters {
		out = append(out, a.Capabilities(Opportunity{}))
	}
	if r.fallback != nil {
		out = append(out, r.fallback.Capabilities(Opportunity{}))
	}
	return out
}

// Resolve detects the target adapter and builds a Target snapshot from the
// opportunity. Closed jobs still resolve so plans can explain the block.
func (r *Registry) Resolve(opp Opportunity, now time.Time) (Adapter, Target, error) {
	if r == nil {
		return nil, Target{}, ErrNotConfigured
	}
	var chosen Adapter
	for _, a := range r.adapters {
		if a.Matches(opp) {
			chosen = a
			break
		}
	}
	if chosen == nil {
		chosen = r.fallback
	}
	if chosen == nil {
		return nil, Target{}, ErrUnsupported
	}
	caps := chosen.Capabilities(opp)
	closed, reason := opportunityClosed(opp, now)
	return chosen, Target{
		OpportunityID: opp.ID,
		JobID:         opp.JobID(),
		Title:         opp.Title,
		Employer:      opp.Employer,
		Source:        opp.Source,
		ApplyURL:      opp.ApplyURL,
		HowToApply:    opp.HowToApply,
		ApplyChannel:  opp.ApplyChannel,
		AdapterKey:    caps.Key,
		Kind:          caps.Kind,
		Closed:        closed,
		ClosedReason:  reason,
	}, nil
}

func opportunityClosed(opp Opportunity, now time.Time) (bool, string) {
	if opp.Closed {
		return true, "job_closed"
	}
	if opp.Status != "" && opp.Status != "active" {
		return true, "opportunity_" + opp.Status
	}
	if opp.Hidden {
		return true, "listing_unavailable"
	}
	if opp.Deadline != nil && !now.IsZero() && opp.Deadline.Before(now) {
		return true, "deadline_passed"
	}
	return false, ""
}

func validHTTPURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}
