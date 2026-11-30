package seeds

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"time"

	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/repository"
)

// retiredJSON lists seed sources that newer seeds replace. Seeds are
// insert-only, so a replaced row keeps crawling until something pauses it;
// the setup Job applies this list once per retirement.
//
//go:embed retired.json
var retiredJSON []byte

// Retirement pauses a set of earlier seed sources once.
type Retirement struct {
	// ID names the retirement (at most 52 characters): the key of its
	// seed_retirements rows, and stamped as last_stopped_by
	// ("seed-retire:<id>") on the sources it pauses.
	ID      string `json:"id"`
	Reason  string `json:"reason"`
	Sources []struct {
		SourceType domain.SourceType `json:"source_type"`
		BaseURL    string            `json:"base_url"`
	} `json:"sources"`
	// SourceTypes retires every source of these engine types, whatever
	// its base URL (an engine that can no longer crawl honestly).
	SourceTypes []domain.SourceType `json:"source_types,omitempty"`
	// Dropped marks a board given up (dead API, terms, closed engine)
	// rather than replaced by another seed: its seed entries are removed.
	Dropped bool `json:"dropped,omitempty"`
}

// Marker is the last_stopped_by value the retirement stamps.
func (r Retirement) Marker() string { return "seed-retire:" + r.ID }

// Retirements returns the bundled retirement list.
func Retirements() ([]Retirement, error) {
	var out []Retirement
	if err := json.Unmarshal(retiredJSON, &out); err != nil {
		return nil, fmt.Errorf("parse retired.json: %w", err)
	}
	return out, nil
}

// ApplyRetirements applies each listed retirement to each of its sources
// once (recorded in seed_retirements): a source still crawling is paused,
// one already paused or stopped is left alone, and after that the source is
// never touched again, so an operator's Stop then Start or re-activation
// sticks. It returns how many sources it paused.
func ApplyRetirements(ctx context.Context, repo *repository.SeedRetirementRepository, list []Retirement) (int, error) {
	now := time.Now().UTC()
	paused := 0
	for _, r := range list {
		if r.ID == "" || len(r.ID) > 52 {
			return paused, fmt.Errorf("retirement %q: id must be set and at most 52 characters", r.ID)
		}
		type target struct {
			t    domain.SourceType
			base string
		}
		var targets []target
		for _, s := range r.Sources {
			targets = append(targets, target{s.SourceType, s.BaseURL})
		}
		for _, t := range r.SourceTypes {
			urls, err := repo.BaseURLsOfType(ctx, t)
			if err != nil {
				return paused, err
			}
			for _, u := range urls {
				targets = append(targets, target{t, u})
			}
		}
		for _, s := range targets {
			ok, err := repo.ApplyOnce(ctx, r.ID, s.t, s.base, now)
			if err != nil {
				return paused, err
			}
			if ok {
				paused++
				util.Log(ctx).WithField("retirement", r.ID).WithField("type", s.t).
					WithField("base_url", s.base).Info("seeds: source retired (paused)")
			}
		}
	}
	return paused, nil
}
