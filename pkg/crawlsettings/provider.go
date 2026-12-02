package crawlsettings

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/pitabwire/util"
)

// overrideReader is the Repository surface the Provider reads.
type overrideReader interface {
	All(ctx context.Context) ([]Setting, error)
}

// DefaultRefreshInterval is how often a Provider re-reads the overrides.
const DefaultRefreshInterval = 30 * time.Second

// Provider serves resolved setting values to a consuming process. It caches
// the overrides in memory and re-reads them every refresh interval (Run), so
// consumers that read through it pick up an admin change without a restart
// and never query the database on their hot path.
//
// Resolution: override (when it validates against the Def) > env var (when
// it validates) > Def default. A read or validation failure keeps the last
// good snapshot; a process that never reached the database serves env and
// defaults, exactly as before the store existed.
type Provider struct {
	repo     overrideReader
	env      map[string]string
	envErr   error
	snap     atomic.Pointer[map[string]string]
	interval time.Duration
	// component and reporter publish the resolved values (WithReport).
	component string
	instance  string
	reporter  reportWriter
	// startup holds the restart knobs' values as the process loaded them
	// (FreezeStartup): what it runs until it restarts, whatever the store
	// says now. Reports carry these for restart knobs.
	startup atomic.Pointer[map[string]string]
	// loaded is set by the first successful read of the store.
	loaded atomic.Bool
}

// Loaded reports whether the store has been read successfully at least once.
// Until then a consumer runs on env and defaults; callers that would act on
// a guessed policy (the worker's reconcile and expiry) stay in dry_run.
func (p *Provider) Loaded() bool { return p != nil && p.loaded.Load() }

// FreezeStartup records the restart knobs' current values as the ones this
// process runs with. Call it right after applying them at start-up.
func (p *Provider) FreezeStartup() {
	if p == nil {
		return
	}
	m := map[string]string{}
	for _, d := range defs {
		if d.Apply == ApplyRestart {
			m[d.Key] = p.Raw(d.Key)
		}
	}
	p.startup.Store(&m)
}

// ProviderOption configures a Provider.
type ProviderOption func(*Provider)

// WithRefreshInterval sets the re-read interval (non-positive keeps the default).
func WithRefreshInterval(d time.Duration) ProviderOption {
	return func(p *Provider) {
		if d > 0 {
			p.interval = d
		}
	}
}

// WithLookupEnv replaces os.LookupEnv (tests).
func WithLookupEnv(lookup func(string) (string, bool)) ProviderOption {
	return func(p *Provider) { p.env, p.envErr = envValues(lookup) }
}

// NewProvider builds a provider. repo may be nil (env and defaults only).
func NewProvider(repo overrideReader, opts ...ProviderOption) *Provider {
	p := &Provider{repo: repo, interval: DefaultRefreshInterval}
	p.env, p.envErr = envValues(os.LookupEnv)
	for _, o := range opts {
		o(p)
	}
	empty := map[string]string{}
	p.snap.Store(&empty)
	return p
}

// envValues reads and validates each Def's env var once. Invalid or
// out-of-bounds values are left out (the default would apply) and reported
// in the error, which consumers treat as fatal at start-up (EnvError).
func envValues(lookup func(string) (string, bool)) (map[string]string, error) {
	out := map[string]string{}
	var errs []error
	for _, d := range defs {
		raw, ok := lookup(d.Env)
		if !ok || raw == "" {
			continue
		}
		norm, err := d.Normalize(raw)
		if err != nil {
			errs = append(errs, fmt.Errorf("env %s: %w", d.Env, err))
			continue
		}
		out[d.Key] = norm
	}
	return out, errors.Join(errs...)
}

// EnvError reports env values that fail their Def's validation. A consumer
// refuses to start on it, as it would on any invalid env: silently running on
// the default instead of the deployed value would hide the mistake.
func (p *Provider) EnvError() error {
	if p == nil {
		return nil
	}
	return p.envErr
}

// Refresh re-reads the overrides. On error the previous snapshot stays.
func (p *Provider) Refresh(ctx context.Context) error {
	if p == nil || p.repo == nil {
		return nil
	}
	rows, err := p.repo.All(ctx)
	if err != nil {
		return err
	}
	next := make(map[string]string, len(rows))
	for _, r := range rows {
		d, ok := Lookup(r.Key)
		if !ok || !r.active() {
			continue
		}
		norm, nerr := d.Normalize(r.Value)
		if nerr != nil {
			util.Log(ctx).WithError(nerr).WithField("key", r.Key).
				Error("crawl settings: stored override is invalid; using env/default")
			continue
		}
		next[r.Key] = norm
	}
	prev := p.snap.Swap(&next)
	p.loaded.Store(true)
	logChanges(ctx, *prev, next)
	if err := p.report(ctx); err != nil {
		util.Log(ctx).WithError(err).Warn("crawl settings: effective values not reported")
	}
	return nil
}

func logChanges(ctx context.Context, prev, next map[string]string) {
	for k, v := range next {
		if prev[k] != v {
			util.Log(ctx).WithField("key", k).WithField("value", v).Info("crawl settings: override applied")
		}
	}
	for k := range prev {
		if _, ok := next[k]; !ok {
			util.Log(ctx).WithField("key", k).Info("crawl settings: override removed")
		}
	}
}

// Run refreshes every interval until ctx ends (a Frame background loop).
// Errors are logged, never returned: a failed read keeps the last snapshot.
func (p *Provider) Run(ctx context.Context) error {
	t := time.NewTicker(p.interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
			if err := p.Refresh(ctx); err != nil && ctx.Err() == nil {
				util.Log(ctx).WithError(err).Warn("crawl settings: refresh failed; keeping the last values")
			}
		}
	}
}

// Values is one consistent view of every setting: read a policy made of
// several knobs from one Values, so a refresh between two reads cannot mix
// old and new values.
type Values struct {
	snap map[string]string
	env  map[string]string
}

// Snapshot returns the current values.
func (p *Provider) Snapshot() Values {
	if p == nil {
		return Values{}
	}
	return Values{snap: *p.snap.Load(), env: p.env}
}

// Raw returns the resolved canonical value of key ("" for an unknown key).
func (v Values) Raw(key string) string {
	d, ok := Lookup(key)
	if !ok {
		return ""
	}
	if s, ok := v.snap[key]; ok {
		return s
	}
	if s, ok := v.env[key]; ok {
		return s
	}
	return d.Default
}

// String returns key's value.
func (v Values) String(key string) string { return v.Raw(key) }

// Int returns key's value as an int.
func (v Values) Int(key string) int {
	n, _ := strconv.Atoi(v.Raw(key))
	return n
}

// Float returns key's value as a float64.
func (v Values) Float(key string) float64 {
	f, _ := strconv.ParseFloat(v.Raw(key), 64)
	return f
}

// Duration returns key's value as a duration.
func (v Values) Duration(key string) time.Duration {
	d, _ := time.ParseDuration(v.Raw(key))
	return d
}

// Bool returns key's value as a bool.
func (v Values) Bool(key string) bool {
	b, _ := strconv.ParseBool(v.Raw(key))
	return b
}

// Raw returns the resolved canonical value of key ("" for an unknown key).
func (p *Provider) Raw(key string) string { return p.Snapshot().Raw(key) }

// String returns key's resolved value.
func (p *Provider) String(key string) string { return p.Raw(key) }

// Int returns key's resolved value as an int.
func (p *Provider) Int(key string) int { return p.Snapshot().Int(key) }

// Float returns key's resolved value as a float64.
func (p *Provider) Float(key string) float64 { return p.Snapshot().Float(key) }

// Duration returns key's resolved value as a duration.
func (p *Provider) Duration(key string) time.Duration { return p.Snapshot().Duration(key) }

// Bool returns key's resolved value as a bool.
func (p *Provider) Bool(key string) bool { return p.Snapshot().Bool(key) }
