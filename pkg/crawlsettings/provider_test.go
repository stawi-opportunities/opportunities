package crawlsettings

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeOverrides struct {
	mu   sync.Mutex
	rows []Setting
	err  error
}

func (f *fakeOverrides) All(context.Context) ([]Setting, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]Setting(nil), f.rows...), f.err
}

func (f *fakeOverrides) set(rows []Setting, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rows, f.err = rows, err
}

func env(m map[string]string) func(string) (string, bool) {
	return func(k string) (string, bool) { v, ok := m[k]; return v, ok }
}

func TestProviderResolutionOrder(t *testing.T) {
	repo := &fakeOverrides{}
	p := NewProvider(repo, WithLookupEnv(env(map[string]string{
		"RECONCILE_MODE":     "dry_run",
		"RECONCILE_MAX_ROWS": "999999999", // out of bounds: ignored
	})))
	if got := p.String(KeyReconcileMode); got != "dry_run" {
		t.Fatalf("env should win over default, got %q", got)
	}
	if got := p.Int(KeyReconcileMaxRows); got != 500 {
		t.Fatalf("out-of-bounds env is not served, got %d", got)
	}
	if err := p.EnvError(); err == nil || !strings.Contains(err.Error(), "RECONCILE_MAX_ROWS") {
		t.Fatalf("out-of-bounds env must be reported for a fatal boot, got %v", err)
	}
	if got := p.Duration(KeyReconcileGrace); got != 48*time.Hour {
		t.Fatalf("default grace, got %s", got)
	}
	repo.set([]Setting{{Key: KeyReconcileMode, Value: "off"}}, nil)
	if err := p.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := p.String(KeyReconcileMode); got != "off" {
		t.Fatalf("override should win over env, got %q", got)
	}
}

func TestProviderKeepsLastGoodSnapshotAndSkipsInvalidRows(t *testing.T) {
	repo := &fakeOverrides{rows: []Setting{{Key: KeyExpiryMaxTotal, Value: "42"}}}
	p := NewProvider(repo, WithLookupEnv(env(nil)))
	if err := p.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	repo.set(nil, errors.New("db down"))
	if err := p.Refresh(context.Background()); err == nil {
		t.Fatal("want refresh error")
	}
	if got := p.Int(KeyExpiryMaxTotal); got != 42 {
		t.Fatalf("a failed refresh keeps the last values, got %d", got)
	}
	repo.set([]Setting{{Key: KeyExpiryMaxTotal, Value: "0"}, {Key: "unknown.key", Value: "1"}}, nil)
	if err := p.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := p.Int(KeyExpiryMaxTotal); got != 1000 {
		t.Fatalf("an invalid stored value never reaches consumers, got %d", got)
	}
}

// Hot reload: Run picks up a change without a restart.
func TestProviderRunHotReloads(t *testing.T) {
	repo := &fakeOverrides{}
	p := NewProvider(repo, WithLookupEnv(env(nil)), WithRefreshInterval(5*time.Millisecond))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- p.Run(ctx) }()
	repo.set([]Setting{{Key: KeyHowToApplyBackfillLimit, Value: "77"}}, nil)
	deadline := time.Now().Add(2 * time.Second)
	for p.Int(KeyHowToApplyBackfillLimit) != 77 {
		if time.Now().After(deadline) {
			t.Fatal("override not picked up by the refresh loop")
		}
		time.Sleep(5 * time.Millisecond)
	}
	repo.set(nil, nil)
	for p.Int(KeyHowToApplyBackfillLimit) != 25 {
		if time.Now().After(deadline) {
			t.Fatal("removed override not dropped")
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestNilProviderServesDefaults(t *testing.T) {
	var p *Provider
	if got := p.Int(KeyCrawlSliceMaxPages); got != 50 {
		t.Fatalf("got %d", got)
	}
	if p.Raw("nope") != "" {
		t.Fatal("unknown key must be empty")
	}
}

type fakeReports struct {
	mu        sync.Mutex
	component string
	values    map[string]string
}

func (f *fakeReports) Report(_ context.Context, component, _ string, values map[string]string, _ time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.component, f.values = component, values
	return nil
}

// A consumer reports exactly the values it resolved, for the settings it reads.
func TestProviderReportsEffectiveValues(t *testing.T) {
	repo := &fakeOverrides{rows: []Setting{{Key: KeyExpiryMode, Value: "off"}, {Key: KeyExpiryMinAge, Value: "200h", Cleared: true}}}
	w := &fakeReports{}
	p := NewProvider(repo, WithLookupEnv(env(map[string]string{"RECONCILE_GRACE": "36h"})), WithReport(ComponentWorker, w))
	if err := p.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	if w.component != ComponentWorker || w.values[KeyExpiryMode] != "off" || w.values[KeyReconcileGrace] != "36h" ||
		w.values[KeyExpiryMinAge] != "168h" {
		t.Fatalf("report %s %v", w.component, w.values)
	}
	if _, ok := w.values[KeyCrawlSliceMaxPages]; ok {
		t.Fatal("a crawler-only setting is not part of the worker's report")
	}
	rp := ProviderFromValues(w.values)
	if rp.String(KeyExpiryMode) != "off" || rp.Duration(KeyReconcileGrace) != 36*time.Hour {
		t.Fatal("ProviderFromReport must serve the reported values")
	}
}

// M1: a restart knob is reported as the process loaded it at start-up, not
// as the store says now; a live knob is reported as it is now.
func TestReportCarriesStartupValuesForRestartKnobs(t *testing.T) {
	repo := &fakeOverrides{rows: []Setting{{Key: KeyRecipePassThreshold, Value: "0.9"}}}
	w := &fakeReports{}
	p := NewProvider(repo, WithLookupEnv(env(nil)), WithReport(ComponentCrawler, w))
	if err := p.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	p.FreezeStartup()
	repo.set([]Setting{{Key: KeyRecipePassThreshold, Value: "0.7"}, {Key: KeyCrawlSliceMaxPages, Value: "10"}}, nil)
	if err := p.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	if w.values[KeyRecipePassThreshold] != "0.9" {
		t.Fatalf("restart knob: reported %q, the crawler runs 0.9", w.values[KeyRecipePassThreshold])
	}
	if w.values[KeyCrawlSliceMaxPages] != "10" {
		t.Fatalf("live knob: reported %q", w.values[KeyCrawlSliceMaxPages])
	}
}

// Instances of a component that run different values disagree; the api
// refuses to act on a policy they do not share.
func TestAgreedValues(t *testing.T) {
	a := EffectiveReport{Instance: "pod-a", Values: map[string]string{KeyExpiryMode: "enforce", KeyExpiryMinAge: "168h"}}
	b := EffectiveReport{Instance: "pod-b", Values: map[string]string{KeyExpiryMode: "enforce", KeyExpiryMinAge: "168h0m0s"}}
	got, err := agreedValues([]EffectiveReport{a, b}, []string{KeyExpiryMode, KeyExpiryMinAge})
	if err != nil || got[KeyExpiryMode] != "enforce" {
		t.Fatalf("equal values (differently written) must agree: %v %v", got, err)
	}
	b.Values[KeyExpiryMode] = "dry_run"
	if _, err := agreedValues([]EffectiveReport{a, b}, []string{KeyExpiryMode}); !errors.Is(err, ErrReportsDisagree) {
		t.Fatalf("want disagreement, got %v", err)
	}
	now := time.Now()
	a.Component, b.Component = "worker", "worker"
	a.ReportedAt, b.ReportedAt = now, now
	e := effectiveOf(KeyExpiryMode, []EffectiveReport{a, b}, now)["worker"]
	if !e.Disagree || e.Instances != 2 || len(e.Values) != 2 {
		t.Fatalf("view %+v", e)
	}
}
