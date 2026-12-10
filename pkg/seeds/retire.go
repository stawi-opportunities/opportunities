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

// unretiredJSON lists retirements taken back: sources a retirement paused
// that should crawl again (pkg/seeds/unretired.json).
//
//go:embed unretired.json
var unretiredJSON []byte

// Unretirement resumes the sources a retirement paused.
type Unretirement struct {
	// RetirementID is the retirement taken back; its marker
	// ("seed-retire:<id>") is what the resume looks for.
	RetirementID string `json:"retirement_id"`
	Reason       string `json:"reason"`
	// Attribution records the duties the board's terms set on how its
	// listings are shown (credit, link back, sync rate).
	Attribution []string `json:"attribution,omitempty"`
	Sources     []struct {
		SourceType domain.SourceType `json:"source_type"`
		BaseURL    string            `json:"base_url"`
	} `json:"sources"`
}

// Marker is the last_stopped_by value the taken-back retirement stamped.
func (u Unretirement) Marker() string { return Retirement{ID: u.RetirementID}.Marker() }

// Unretirements returns the bundled list of retirements taken back.
func Unretirements() ([]Unretirement, error) {
	var out []Unretirement
	if err := json.Unmarshal(unretiredJSON, &out); err != nil {
		return nil, fmt.Errorf("parse unretired.json: %w", err)
	}
	return out, nil
}

// ApplyUnretirements resumes each listed source that is still paused by the
// retirement taken back (status paused and its seed-retire marker). A source
// paused or stopped for any other reason (an operator, failures, a
// takedown, another retirement) or brought back since is left alone, so
// running it again changes nothing. It returns how many sources it resumed.
func ApplyUnretirements(ctx context.Context, repo *repository.SeedRetirementRepository, list []Unretirement) (int, error) {
	now := time.Now().UTC()
	resumed := 0
	for _, u := range list {
		if u.RetirementID == "" {
			return resumed, fmt.Errorf("unretirement: retirement_id must be set")
		}
		for _, s := range u.Sources {
			ok, err := repo.ResumeRetired(ctx, u.RetirementID, s.SourceType, s.BaseURL, now)
			if err != nil {
				return resumed, err
			}
			if ok {
				resumed++
				util.Log(ctx).WithField("retirement", u.RetirementID).WithField("type", s.SourceType).
					WithField("base_url", s.BaseURL).Info("seeds: retired source resumed")
			}
		}
	}
	return resumed, nil
}

// Dropped is the set of boards a dropped retirement gave up for good (a dead
// API, terms, an engine that cannot crawl honestly), less any source a
// taken-back retirement (unretired.json) resumes.
type Dropped struct {
	sources map[SeedKey]string
	types   map[domain.SourceType]string
}

// DroppedBoards returns the boards the bundled dropped retirements give up.
func DroppedBoards() (Dropped, error) {
	list, err := Retirements()
	if err != nil {
		return Dropped{}, err
	}
	back, err := Unretirements()
	if err != nil {
		return Dropped{}, err
	}
	resumed := map[string]bool{}
	for _, u := range back {
		for _, s := range u.Sources {
			resumed[u.RetirementID+" "+string(s.SourceType)+" "+s.BaseURL] = true
		}
	}
	d := Dropped{sources: map[SeedKey]string{}, types: map[domain.SourceType]string{}}
	for _, r := range list {
		if !r.Dropped {
			continue
		}
		for _, s := range r.Sources {
			key := SeedKey{Type: s.SourceType, BaseURL: s.BaseURL}
			if _, seen := d.sources[key]; seen || resumed[r.ID+" "+string(s.SourceType)+" "+s.BaseURL] {
				continue
			}
			d.sources[key] = r.ID
		}
		for _, t := range r.SourceTypes {
			if _, seen := d.types[t]; !seen {
				d.types[t] = r.ID
			}
		}
	}
	return d, nil
}

// Match reports the dropped retirement that gave the (type, base_url) source
// up, if any.
func (d Dropped) Match(t domain.SourceType, baseURL string) (string, bool) {
	if id, ok := d.sources[SeedKey{Type: t, BaseURL: baseURL}]; ok {
		return id, true
	}
	id, ok := d.types[t]
	return id, ok
}
