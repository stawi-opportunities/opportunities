package seeds

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/lib/pq"
	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/opportunity"
	"github.com/stawi-opportunities/opportunities/pkg/recipe"
	"github.com/stawi-opportunities/opportunities/pkg/recipe/stock"
	"github.com/stawi-opportunities/opportunities/pkg/repository"
)

// priorityLabel is a JSON-friendly alias for domain.Priority that accepts
// human-readable strings ("low", "normal", "hot", "urgent").
type priorityLabel string

func (p priorityLabel) toDomain() (domain.Priority, error) {
	switch strings.ToLower(string(p)) {
	case "low":
		return domain.PriorityLow, nil
	case "normal":
		return domain.PriorityNormal, nil
	case "hot", "high":
		return domain.PriorityHigh, nil
	case "urgent":
		return domain.PriorityUrgent, nil
	default:
		return domain.PriorityNormal, fmt.Errorf("unknown priority label %q", p)
	}
}

// SeedEntry is the JSON shape used in every seeds/**/*.json file.
type SeedEntry struct {
	SourceType domain.SourceType `json:"source_type"`
	BaseURL    string            `json:"base_url"`
	// Name is an optional operator-facing label.
	Name    string `json:"name,omitempty"`
	Country string `json:"country"`
	// Language is the ISO 639-1 code of postings served by this source
	// (e.g. "en", "fr", "ja"). Blank entries default to "en".
	Language         string        `json:"language"`
	Region           string        `json:"region"`
	CrawlIntervalSec int           `json:"crawl_interval_sec"`
	Priority         priorityLabel `json:"priority"`
	// Status when set ("active", "paused", …) overrides the default
	// active seed status. Use "paused" for a board an operator should
	// review (recipe, reachability) before it crawls. A site on the opt-out
	// list is refused by the crawler whatever its status.
	Status string `json:"status,omitempty"`
	// Kinds declares which opportunity kinds this seeded source emits.
	// Blank entries default to ["job"].
	Kinds []string `json:"kinds,omitempty"`
	// RequiredAttributesByKind tightens Spec.KindRequired for this source.
	// Optional; blank entries default to {}.
	RequiredAttributesByKind map[string][]string `json:"required_attributes_by_kind,omitempty"`
	// Recipe is a stock recipe name under definitions/stock-recipes/
	// (e.g. "remoteok"). When set (or when host matches a stock recipe),
	// the seed path installs that recipe onto the source after upsert.
	Recipe string `json:"recipe,omitempty"`
	// ListingPath is the definite jobs listing relative to BaseURL.
	ListingPath string `json:"listing_path,omitempty"`
	// Informal marks a board of informal classifieds (domain.Source.Informal).
	Informal bool `json:"informal,omitempty"`
}

// Report counts what a seed load did.
type Report struct {
	// Entries is the number of seed entries read and validated.
	Entries int
	// Inserted is the number of sources that did not exist yet.
	Inserted int
}

// LoadAndInsert walks seedsDir recursively, reads every .json file, unmarshals
// the entries into []SeedEntry, and inserts each one as a domain.Source unless
// a source with the same (type, base_url) already exists. Existing sources are
// never changed, so operator edits survive every reload. It runs in the
// crawler's setup Job, not at service start.
//
// reg may be nil — when nil, kind validation is skipped (useful for tests
// that don't load the opportunity registry). In production reg should
// always be non-nil so seeds with unknown kinds fail the setup Job.
func LoadAndInsert(ctx context.Context, seedsDir string, repo *repository.SourceRepository, reg *opportunity.Registry) (Report, error) {
	return LoadAndInsertWithRecipes(ctx, seedsDir, repo, reg, nil)
}

// walkSeedFiles reads every .json file under seedsDir (recursively) and
// hands its entries to fn.
func walkSeedFiles(seedsDir string, fn func(path string, entries []SeedEntry) error) error {
	return filepath.WalkDir(seedsDir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() || !strings.EqualFold(filepath.Ext(path), ".json") {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("read %s: %w", path, err)
		}
		var entries []SeedEntry
		if err := json.Unmarshal(data, &entries); err != nil {
			return fmt.Errorf("unmarshal %s: %w", path, err)
		}
		return fn(path, entries)
	})
}

// SeedKey names a seeded source: its engine type and base URL.
type SeedKey struct {
	Type    domain.SourceType
	BaseURL string
}

// PausedSeeds returns every seed entry seeded paused (a board held for an
// operator's review, such as seeds/policy/formerly-excluded-2026-12.json),
// mapped to the seed file that holds it relative to seedsDir.
func PausedSeeds(seedsDir string) (map[SeedKey]string, error) {
	out := map[SeedKey]string{}
	err := walkSeedFiles(seedsDir, func(path string, entries []SeedEntry) error {
		rel, err := filepath.Rel(seedsDir, path)
		if err != nil {
			rel = path
		}
		for _, e := range entries {
			if strings.EqualFold(strings.TrimSpace(e.Status), string(domain.SourcePaused)) {
				out[SeedKey{Type: e.SourceType, BaseURL: e.BaseURL}] = rel
			}
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("paused seeds in %s: %w", seedsDir, err)
	}
	return out, nil
}

// LoadAndInsertWithRecipes is LoadAndInsert plus stock-recipe attach: when
// recipes is non-nil, a source that has never had a recipe gets the stock
// recipe the seed names (or that matches its base_url host).
func LoadAndInsertWithRecipes(ctx context.Context, seedsDir string, repo *repository.SourceRepository, reg *opportunity.Registry, recipes *repository.RecipeRepository) (Report, error) {
	var rep Report

	err := walkSeedFiles(seedsDir, func(path string, entries []SeedEntry) error {
		for i, e := range entries {
			prio, err := e.Priority.toDomain()
			if err != nil {
				return fmt.Errorf("%s entry %d: %w", path, i, err)
			}

			kinds := e.Kinds
			if len(kinds) == 0 {
				kinds = []string{"job"}
			}
			if reg != nil {
				for _, k := range kinds {
					if _, ok := reg.Lookup(k); !ok {
						return fmt.Errorf("%s entry %d (%s %s): unknown kind %q (known: %v)",
							path, i, e.SourceType, e.BaseURL, k, reg.Known())
					}
				}
			}

			reqByKind := e.RequiredAttributesByKind
			if reqByKind == nil {
				reqByKind = map[string][]string{}
			}

			now := time.Now().UTC()
			lang := strings.ToLower(strings.TrimSpace(e.Language))
			if lang == "" {
				lang = "en"
			}
			status := domain.SourceActive
			switch strings.ToLower(strings.TrimSpace(e.Status)) {
			case "paused":
				status = domain.SourcePaused
			case "pending":
				status = domain.SourcePending
			case "degraded":
				status = domain.SourceDegraded
			case "active", "":
				status = domain.SourceActive
			}
			// Cap seed intervals to the production min crawl floor (12h)
			// so overdue sweeps and Trustage schedules stay aligned.
			interval := e.CrawlIntervalSec
			if interval > 0 && interval < 12*3600 {
				interval = 12 * 3600
			}
			if !domain.IsKnownSourceType(e.SourceType) {
				return fmt.Errorf("%s entry %d: unknown engine type %q (known: %v)",
					path, i, e.SourceType, domain.KnownEngineTypes)
			}
			src := &domain.Source{
				Type:                     e.SourceType,
				Name:                     e.Name,
				BaseURL:                  e.BaseURL,
				Country:                  e.Country,
				Language:                 lang,
				Status:                   status,
				Priority:                 prio,
				CrawlIntervalSec:         interval,
				HealthScore:              1.0,
				Config:                   "{}",
				NextCrawlAt:              now,
				Kinds:                    pq.StringArray(kinds),
				RequiredAttributesByKind: reqByKind,
				ListingPath:              e.ListingPath,
				Informal:                 e.Informal,
			}

			inserted, err := repo.InsertIfAbsent(ctx, src)
			if err != nil {
				return fmt.Errorf("%s entry %d: %w", path, i, err)
			}
			rep.Entries++
			row := src
			if inserted {
				rep.Inserted++
			} else if row, err = repo.GetByTypeAndURL(ctx, src.Type, src.BaseURL); err != nil {
				return fmt.Errorf("%s entry %d: %w", path, i, err)
			}
			if recipes != nil && row != nil {
				if err := attachSeedRecipe(ctx, recipes, row, e.Recipe); err != nil {
					return fmt.Errorf("%s entry %d recipe: %w", path, i, err)
				}
			}
		}
		return nil
	})

	if err != nil {
		return rep, err
	}
	return rep, nil
}

// attachSeedRecipe installs a stock recipe on a source that has never had a
// recipe: no active recipe and no recipe history. A source with either keeps
// what it has, so an operator who set, replaced or removed a recipe is not
// overridden. A retried setup Job still attaches a recipe the previous
// attempt failed to write. Recipe name comes from the seed field, then host
// lookup.
//
// A source whose active recipe is still the stock recipe as installed by a
// setup Job (model "stock:<name>", nobody replaced it since) follows that
// stock recipe: when the bundled version changed (new tenants, a pagination
// fix, list.window), the new version is activated.
func attachSeedRecipe(ctx context.Context, recipes *repository.RecipeRepository, row *domain.Source, recipeName string) error {
	active, err := recipes.Active(ctx, row.ID)
	if err != nil {
		return fmt.Errorf("active recipe: %w", err)
	}
	history, err := recipes.History(ctx, row.ID)
	if err != nil {
		return fmt.Errorf("recipe history: %w", err)
	}
	name := strings.TrimSpace(recipeName)
	var rec = stock.Get(name)
	if rec == nil {
		name, rec = stock.LookupByBaseURL(row.BaseURL)
	}
	if rec == nil {
		return nil
	}
	switch {
	case active == nil && len(history) == 0:
		// Never had a recipe: install the stock one.
	case active != nil && len(history) > 0 && history[0].Status == "active" &&
		history[0].Model == "stock:"+name && !sameRecipe(active, rec):
		// Still on an older version of the same stock recipe: refresh.
	default:
		return nil
	}
	if err := recipes.Activate(ctx, row.ID, rec, 1.0, "stock:"+name, map[string]any{
		"source": "seed", "stock": name,
	}); err != nil {
		return err
	}
	util.Log(ctx).WithField("source_id", row.ID).WithField("stock", name).
		Info("seeds: stock recipe activated")
	return nil
}

// sameRecipe compares two recipes ignoring the version Activate stamps.
func sameRecipe(a, b *recipe.Recipe) bool {
	ca, cb := *a, *b
	ca.Version, cb.Version = 0, 0
	ja, errA := json.Marshal(ca)
	jb, errB := json.Marshal(cb)
	return errA == nil && errB == nil && string(ja) == string(jb)
}
