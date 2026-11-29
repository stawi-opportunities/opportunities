package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/pitabwire/frame/v3"
	"github.com/pitabwire/frame/v3/cache"

	"github.com/stawi-opportunities/opportunities/pkg/counters"
)

func beaconService(t *testing.T) (context.Context, *frame.Service) {
	t.Helper()
	ctx, svc := frame.NewServiceWithContext(context.Background())
	t.Cleanup(func() { svc.Stop(context.Background()) })
	return ctx, svc
}

func postBeacon(h http.HandlerFunc, path, slug string) int {
	req := httptest.NewRequest(http.MethodPost, path, nil)
	req.SetPathValue("slug", slug)
	rec := httptest.NewRecorder()
	h(rec, req)
	return rec.Code
}

func waitForStats(t *testing.T, ct *counters.Counters, slug string, want func(counters.Stats) bool) counters.Stats {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		s, err := ct.GetStats(context.Background(), slug)
		if err != nil {
			t.Fatal(err)
		}
		if want(s) || time.Now().After(deadline) {
			return s
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// View and apply beacons answer 204 at once and the counters are bumped on
// the service's worker pool.
func TestBeacons_IncrementCountersOnTheWorkerPool(t *testing.T) {
	ctx, svc := beaconService(t)
	ct := counters.NewFromCache(cache.NewInMemoryCache())
	bc := newBeaconCounters(ctx, ct, svc.WorkManager())

	for range 3 {
		if code := postBeacon(viewBeaconHandler(nil, bc), "/opportunities/role/view", "role"); code != http.StatusNoContent {
			t.Fatalf("view beacon = %d", code)
		}
	}
	if code := postBeacon(applyBeaconHandler(nil, bc), "/opportunities/role/apply", "role"); code != http.StatusNoContent {
		t.Fatalf("apply beacon = %d", code)
	}
	s := waitForStats(t, ct, "role", func(s counters.Stats) bool { return s.ViewsTotal == 3 && s.AppliesTotal == 1 })
	if s.ViewsTotal != 3 || s.Views24h != 3 || s.AppliesTotal != 1 || s.Applies24h != 1 {
		t.Fatalf("stats = %+v", s)
	}
}

// Once the service is stopping (its context cancelled) increments are
// dropped rather than run on a detached context.
func TestBeacons_StoppedServiceDropsIncrements(t *testing.T) {
	ctx, svc := beaconService(t)
	ct := counters.NewFromCache(cache.NewInMemoryCache())
	bc := newBeaconCounters(ctx, ct, svc.WorkManager())
	svc.Stop(context.Background())
	if ctx.Err() == nil {
		t.Fatal("service context should be cancelled after Stop")
	}

	if code := postBeacon(viewBeaconHandler(nil, bc), "/opportunities/role/view", "role"); code != http.StatusNoContent {
		t.Fatalf("view beacon = %d", code)
	}
	time.Sleep(50 * time.Millisecond)
	s, err := ct.GetStats(context.Background(), "role")
	if err != nil {
		t.Fatal(err)
	}
	if s.ViewsTotal != 0 {
		t.Fatalf("an increment ran after shutdown: %+v", s)
	}
}

// Without Valkey the beacon still answers 204 and does nothing.
func TestBeacons_NoCountersIsANoop(t *testing.T) {
	bc := newBeaconCounters(context.Background(), nil, nil)
	if bc != nil {
		t.Fatal("nil counters must give a nil incrementer")
	}
	if code := postBeacon(viewBeaconHandler(nil, bc), "/opportunities/role/view", "role"); code != http.StatusNoContent {
		t.Fatalf("view beacon = %d", code)
	}
	if code := postBeacon(applyBeaconHandler(nil, bc), "/opportunities//apply", ""); code != http.StatusNoContent {
		t.Fatalf("apply beacon without slug = %d", code)
	}
}
