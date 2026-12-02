package service

import (
	"context"
	"encoding/json"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/pkg/sourcediscovery"
)

// SourceDiscovery runs automatic source discovery one run at a time in the
// crawler's background loop. Trustage POSTs /admin/sources/discovery/run
// (definitions/trustage/sources-discovery.json); the endpoint only signals
// the loop and returns, so a run (Common Crawl reads paced seconds apart,
// boards and sites sampled per host) is never bound to the request. A
// signal while a run is going is coalesced into at most one more run.
type SourceDiscovery struct {
	enabled bool
	run     func(ctx context.Context) (sourcediscovery.RunReport, error)
	wake    chan struct{}
	running atomic.Bool
	last    atomic.Pointer[sourcediscovery.RunReport]
}

// NewSourceDiscovery wires the runner; run is one discovery run.
func NewSourceDiscovery(enabled bool, run func(ctx context.Context) (sourcediscovery.RunReport, error)) *SourceDiscovery {
	return &SourceDiscovery{enabled: enabled, run: run, wake: make(chan struct{}, 1)}
}

// Handler is POST /admin/sources/discovery/run.
func (d *SourceDiscovery) Handler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if !d.enabled {
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "skipped": "source discovery disabled"})
			return
		}
		queued := d.Trigger()
		resp := map[string]any{"ok": true, "queued": queued, "running": d.running.Load()}
		if last := d.last.Load(); last != nil {
			resp["last_run"] = last
		}
		w.WriteHeader(http.StatusAccepted)
		_ = json.NewEncoder(w).Encode(resp)
		util.Log(r.Context()).WithField("queued", queued).Info("source discovery: run requested")
	}
}

// Trigger asks for a run; false when one is already waiting.
func (d *SourceDiscovery) Trigger() bool {
	select {
	case d.wake <- struct{}{}:
		return true
	default:
		return false
	}
}

// Loop runs discovery each time it is triggered, until ctx ends.
func (d *SourceDiscovery) Loop(ctx context.Context) error {
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-d.wake:
		}
		d.running.Store(true)
		start := time.Now()
		rep, err := d.run(ctx)
		d.running.Store(false)
		d.last.Store(&rep)
		log := util.Log(ctx).WithField("proposed", rep.Proposed).WithField("candidates", rep.Candidates).
			WithField("by_country", rep.ByCountry).WithField("by_discovered_by", rep.ByMethod).
			WithField("duration", time.Since(start).String())
		switch {
		case ctx.Err() != nil:
			return nil
		case err != nil:
			log.WithError(err).Error("source discovery: run failed")
		default:
			log.Info("source discovery: run done")
		}
	}
}
