package crawlsettings

import (
	"context"
	"fmt"
	"slices"
	"time"

	"gorm.io/gorm/clause"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
)

// EffectiveReport is what a consuming process last resolved for the settings
// it reads (override, else its env, else the default). Consumers write it on
// every refresh, so the admin surface can show the values actually in force
// (the api cannot see the workers' env) and refuse actions whose safety
// depends on them when the report is missing or stale.
type EffectiveReport struct {
	domain.BaseModel
	Component  string            `gorm:"type:varchar(64);not null;uniqueIndex:idx_crawl_settings_effective_component" json:"component"`
	Values     map[string]string `gorm:"type:jsonb;not null;default:'{}';serializer:json" json:"values"`
	ReportedAt time.Time         `gorm:"not null" json:"reported_at"`
}

// TableName is the effective-values table (crawl database).
func (EffectiveReport) TableName() string { return "crawl_settings_effective" }

// Components that report their effective values.
const (
	ComponentCrawler  = consumerCrawler
	ComponentWorker   = consumerWorker
	ComponentFrontier = consumerFrontier
)

// Report upserts component's effective values.
func (r *Repository) Report(ctx context.Context, component string, values map[string]string, at time.Time) error {
	row := EffectiveReport{Component: component, Values: values, ReportedAt: at.UTC()}
	err := r.db(ctx, false).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "component"}},
		DoUpdates: clause.AssignmentColumns([]string{"values", "reported_at", "updated_at"}),
	}).Create(&row).Error
	if err != nil {
		return fmt.Errorf("crawlsettings: report %s: %w", component, err)
	}
	return nil
}

// Reports returns every component's last report.
func (r *Repository) Reports(ctx context.Context) ([]EffectiveReport, error) {
	var rows []EffectiveReport
	if err := r.db(ctx, true).Order("component").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("crawlsettings: list reports: %w", err)
	}
	return rows, nil
}

// Reported returns component's last report (nil when it never reported).
func (r *Repository) Reported(ctx context.Context, component string) (*EffectiveReport, error) {
	var rows []EffectiveReport
	if err := r.db(ctx, true).Where("component = ?", component).Limit(1).Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("crawlsettings: load report %s: %w", component, err)
	}
	if len(rows) == 0 {
		return nil, nil
	}
	if rows[0].Values == nil {
		rows[0].Values = map[string]string{}
	}
	return &rows[0], nil
}

// reportWriter is the Repository surface a reporting Provider uses.
type reportWriter interface {
	Report(ctx context.Context, component string, values map[string]string, at time.Time) error
}

// WithReport makes the Provider write component's effective values after
// every refresh (the settings whose Consumers include component).
func WithReport(component string, w reportWriter) ProviderOption {
	return func(p *Provider) { p.component, p.reporter = component, w }
}

func (p *Provider) report(ctx context.Context) error {
	if p == nil || p.reporter == nil {
		return nil
	}
	values := map[string]string{}
	startup := p.startup.Load()
	for _, d := range defs {
		if !slices.Contains(d.Consumers, p.component) {
			continue
		}
		if d.Apply == ApplyRestart && startup != nil {
			if v, ok := (*startup)[d.Key]; ok {
				values[d.Key] = v // what the process actually runs
				continue
			}
		}
		values[d.Key] = p.Raw(d.Key)
	}
	return p.reporter.Report(ctx, p.component, values, time.Now())
}

// staleReportAfter is how old a report may be before the admin surface stops
// trusting it (several missed refreshes).
const staleReportAfter = 5 * time.Minute

// Fresh reports whether rep exists and is recent.
func (rep *EffectiveReport) Fresh(now time.Time) bool {
	return rep != nil && now.Sub(rep.ReportedAt) <= staleReportAfter
}

// ProviderFromReport serves rep's values (validated like overrides), so a
// process can resolve another component's settings exactly as it reported
// them.
func ProviderFromReport(rep *EffectiveReport) *Provider {
	p := NewProvider(nil, WithLookupEnv(func(string) (string, bool) { return "", false }))
	snap := map[string]string{}
	if rep != nil {
		for k, v := range rep.Values {
			if d, ok := Lookup(k); ok {
				if norm, err := d.Normalize(v); err == nil {
					snap[k] = norm
				}
			}
		}
	}
	p.snap.Store(&snap)
	return p
}

// ComponentValue returns key as component runs it: its latest report when
// there is one, else the stored override, else the default. For a surface
// that applies a consumer's rule (the api's recipe test-run applies the
// crawler's pass threshold). A read failure falls back to the default.
func (r *Repository) ComponentValue(ctx context.Context, component, key string) string {
	d, ok := Lookup(key)
	if !ok {
		return ""
	}
	if rep, err := r.Reported(ctx, component); err == nil && rep != nil {
		if v, ok := rep.Values[key]; ok {
			if norm, err := d.Normalize(v); err == nil {
				return norm
			}
		}
	}
	p := NewProvider(r, WithLookupEnv(func(string) (string, bool) { return "", false }))
	_ = p.Refresh(ctx)
	return p.Raw(key)
}
