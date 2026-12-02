package crawlsettings

import (
	"context"
	"errors"
	"fmt"
	"os"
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
	Component string `gorm:"type:varchar(64);not null;uniqueIndex:idx_crawl_settings_effective_instance,priority:1" json:"component"`
	// Instance is the reporting process (its pod name): every replica
	// reports, so a rollout in progress shows as a disagreement.
	Instance   string            `gorm:"type:varchar(128);not null;default:'';uniqueIndex:idx_crawl_settings_effective_instance,priority:2" json:"instance"`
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

// reportRetention is how long a report row of a process that stopped
// reporting (a replaced pod) is kept.
const reportRetention = 24 * time.Hour

// Report upserts one instance's effective values for component and removes
// the component's rows not refreshed within reportRetention.
func (r *Repository) Report(ctx context.Context, component, instance string, values map[string]string, at time.Time) error {
	row := EffectiveReport{Component: component, Instance: instance, Values: values, ReportedAt: at.UTC()}
	err := r.db(ctx, false).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "component"}, {Name: "instance"}},
		DoUpdates: clause.AssignmentColumns([]string{"values", "reported_at", "updated_at"}),
	}).Create(&row).Error
	if err != nil {
		return fmt.Errorf("crawlsettings: report %s/%s: %w", component, instance, err)
	}
	if err := r.db(ctx, false).Unscoped().Where("component = ? AND reported_at < ?", component, at.Add(-reportRetention)).
		Delete(&EffectiveReport{}).Error; err != nil {
		return fmt.Errorf("crawlsettings: prune reports of %s: %w", component, err)
	}
	return nil
}

// Reports returns every instance's last report.
func (r *Repository) Reports(ctx context.Context) ([]EffectiveReport, error) {
	var rows []EffectiveReport
	if err := r.db(ctx, true).Order("component, instance").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("crawlsettings: list reports: %w", err)
	}
	for i := range rows {
		if rows[i].Values == nil {
			rows[i].Values = map[string]string{}
		}
	}
	return rows, nil
}

// freshReports returns component's reports refreshed within
// staleReportAfter of now.
func (r *Repository) freshReports(ctx context.Context, component string, now time.Time) ([]EffectiveReport, error) {
	var rows []EffectiveReport
	if err := r.db(ctx, true).Where("component = ? AND reported_at >= ?", component, now.Add(-staleReportAfter)).
		Order("instance").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("crawlsettings: load reports of %s: %w", component, err)
	}
	return rows, nil
}

// reportWriter is the Repository surface a reporting Provider uses.
type reportWriter interface {
	Report(ctx context.Context, component, instance string, values map[string]string, at time.Time) error
}

// WithReport makes the Provider write component's effective values after
// every refresh (the settings whose Consumers include component), as this
// process: its pod name (HOSTNAME).
func WithReport(component string, w reportWriter) ProviderOption {
	return func(p *Provider) {
		p.component, p.reporter = component, w
		p.instance, _ = os.Hostname()
	}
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
	return p.reporter.Report(ctx, p.component, p.instance, values, time.Now())
}

// staleReportAfter is how old a report may be before the admin surface stops
// trusting it (several missed refreshes).
const staleReportAfter = 5 * time.Minute

// Fresh reports whether rep exists and is recent.
func (rep *EffectiveReport) Fresh(now time.Time) bool {
	return rep != nil && now.Sub(rep.ReportedAt) <= staleReportAfter
}

// ErrReportsDisagree: the component's instances report different values
// (a rollout in progress, or a pod on an old setting).
var ErrReportsDisagree = errors.New("crawlsettings: the component's instances report different values")

// agreedValues merges reports that must agree on keys: it returns the
// common values, or ErrReportsDisagree.
func agreedValues(reports []EffectiveReport, keys []string) (map[string]string, error) {
	out := map[string]string{}
	for _, k := range keys {
		for i, rep := range reports {
			v := rep.Values[k]
			if i == 0 {
				out[k] = v
				continue
			}
			if !sameValue(k, out[k], v) {
				return nil, fmt.Errorf("%w: %s", ErrReportsDisagree, k)
			}
		}
	}
	return out, nil
}

// sameValue compares two reported values of key as the Def reads them.
func sameValue(key, a, b string) bool {
	if a == b {
		return true
	}
	d, ok := Lookup(key)
	if !ok {
		return false
	}
	na, errA := d.Normalize(a)
	nb, errB := d.Normalize(b)
	return errA == nil && errB == nil && na == nb
}

// ProviderFromValues serves values (validated like overrides), so a process
// can resolve another component's settings exactly as it reported them.
func ProviderFromValues(values map[string]string) *Provider {
	p := NewProvider(nil, WithLookupEnv(func(string) (string, bool) { return "", false }))
	snap := map[string]string{}
	for k, v := range values {
		if d, ok := Lookup(k); ok {
			if norm, err := d.Normalize(v); err == nil {
				snap[k] = norm
			}
		}
	}
	p.snap.Store(&snap)
	return p
}

// ComponentValues returns keys as every running instance of component runs
// them: the values its fresh reports agree on. No fresh report is
// ErrNoFreshReport; instances that differ is ErrReportsDisagree.
func (r *Repository) ComponentValues(ctx context.Context, component string, keys []string) (map[string]string, error) {
	reports, err := r.freshReports(ctx, component, time.Now())
	if err != nil {
		return nil, err
	}
	if len(reports) == 0 {
		return nil, ErrNoFreshReport
	}
	return agreedValues(reports, keys)
}

// ComponentValue returns key as component runs it (ComponentValues), else
// the stored override, else the default, for a surface that applies a
// consumer's rule (the recipe test-run applies the crawler's pass
// threshold). When the instances disagree the strictest is not knowable,
// so the override-or-default applies.
func (r *Repository) ComponentValue(ctx context.Context, component, key string) string {
	if vals, err := r.ComponentValues(ctx, component, []string{key}); err == nil {
		if v, ok := vals[key]; ok && v != "" {
			return v
		}
	}
	p := NewProvider(r, WithLookupEnv(func(string) (string, bool) { return "", false }))
	_ = p.Refresh(ctx)
	return p.Raw(key)
}
