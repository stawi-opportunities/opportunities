// Package analytics ships structured events to OpenObserve via its HTTP
// ingest API. We use it for user-facing telemetry (job views, apply
// clicks, engagement) rather than application logs — those still go to the
// OpenTelemetry collector. The split keeps product analytics queryable as
// SQL in its own streams while ops telemetry stays in otlp-backend.
package analytics

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	frameclient "github.com/pitabwire/frame/v3/client"

	"github.com/stawi-opportunities/opportunities/pkg/background"
)

// HTTPDoer is the minimal http.Client surface this package exercises.
// Frame's HTTPClientManager.Client(ctx) satisfies it; tests use stdlib.
type HTTPDoer interface {
	Do(req *http.Request) (*http.Response, error)
}

// Client is an OpenObserve ingest client. It batches events in memory and
// flushes either when a stream's batch reaches MaxBatchSize or when
// FlushInterval elapses — whichever comes first. The batching matters
// because each ingest request has non-trivial overhead (auth, TLS
// handshake, JSON framing), so hitting OpenObserve on every view would
// waste both CPU and connection churn under even moderate traffic.
//
// All network I/O happens on the background loop registered from Loop()
// through the service's background.Option; Close stops that loop and drains
// what is left. Send never does I/O and never starts a goroutine; a full
// batch only wakes the flusher. While OpenObserve is unreachable a batch that
// fails to ship goes back to the front of its stream's buffer and is retried
// on the next tick; a stream buffers at most MaxBuffered events and drops the
// rest (counted by Dropped), so memory stays bounded. A batch the server
// rejects for good (marshal failure, a 4xx other than 408/429) is dropped, not
// retried.
//
// Zero-value and nil Clients are safe: Send is a no-op, which lets callers
// run without analytics configured in local dev.
type Client struct {
	baseURL  string // e.g. "http://openobserve-openobserve-standalone.telemetry.svc:5080"
	org      string // OpenObserve organisation, usually "default"
	username string // Basic-auth email
	password string // Basic-auth password/token
	http     HTTPDoer

	maxBatch    int
	maxBuffered int
	flushInt    time.Duration

	// lifeCtx bounds the flusher's requests; Close cancels it once the
	// flusher has stopped.
	lifeCtx    context.Context
	lifeCancel context.CancelFunc
	kick       chan struct{} // a stream reached maxBatch
	stopCh     chan struct{}
	stopOnce   sync.Once

	mu          sync.Mutex
	buckets     map[string][]map[string]any // stream → pending events
	stopped     bool
	loopRunning bool
	loopDone    chan struct{}
	dropped     int64
}

// Config carries the fields pulled from env/Vault. An empty BaseURL turns
// the client into a silent no-op — makes it easy to run services locally
// without standing up OpenObserve.
type Config struct {
	BaseURL       string
	Org           string
	Username      string
	Password      string
	MaxBatchSize  int           // 0 → 100
	MaxBuffered   int           // per stream; 0 → 50 × MaxBatchSize
	FlushInterval time.Duration // 0 → 2s
	HTTPTimeout   time.Duration // 0 → 10s; used only when HTTPClient is nil

	// HTTPClient overrides the underlying HTTP client. Production callers
	// should pass a Frame client (svc.HTTPClientManager().Client(ctx)) so
	// OTEL trace propagation applies; nil builds a Frame client with
	// HTTPTimeout.
	HTTPClient HTTPDoer
}

// New constructs a Client. Return nil when cfg.BaseURL is empty so callers
// can treat it as "no-op" without branching on config. Register Loop() with
// the service's background.Option to run the periodic flusher, and call
// Close on shutdown.
func New(cfg Config) *Client {
	if strings.TrimSpace(cfg.BaseURL) == "" {
		return nil
	}
	if cfg.Org == "" {
		cfg.Org = "default"
	}
	if cfg.MaxBatchSize <= 0 {
		cfg.MaxBatchSize = 100
	}
	if cfg.MaxBuffered <= 0 {
		cfg.MaxBuffered = 50 * cfg.MaxBatchSize
	}
	if cfg.MaxBuffered < cfg.MaxBatchSize {
		cfg.MaxBuffered = cfg.MaxBatchSize
	}
	if cfg.FlushInterval <= 0 {
		cfg.FlushInterval = 2 * time.Second
	}
	if cfg.HTTPTimeout <= 0 {
		cfg.HTTPTimeout = 10 * time.Second
	}

	// The client and its flusher are long-lived: they belong to the
	// process, not to any request, so they hang off a root context that
	// Close cancels.
	lifeCtx, lifeCancel := context.WithCancel(context.Background())
	hc := cfg.HTTPClient
	if hc == nil {
		hc = frameclient.NewHTTPClient(lifeCtx, frameclient.WithHTTPTimeout(cfg.HTTPTimeout))
	}
	c := &Client{
		baseURL:     strings.TrimRight(cfg.BaseURL, "/"),
		org:         cfg.Org,
		username:    cfg.Username,
		password:    cfg.Password,
		http:        hc,
		maxBatch:    cfg.MaxBatchSize,
		maxBuffered: cfg.MaxBuffered,
		flushInt:    cfg.FlushInterval,
		lifeCtx:     lifeCtx,
		lifeCancel:  lifeCancel,
		kick:        make(chan struct{}, 1),
		stopCh:      make(chan struct{}),
		buckets:     make(map[string][]map[string]any),
	}
	return c
}

// Loop returns the periodic flusher loop. Register it through
// background.Option alongside the service's other loops. A nil Client
// returns a loop with no Run so background.Option skips it.
func (c *Client) Loop() background.Loop {
	if c == nil {
		return background.Loop{Name: "analytics-flusher"}
	}
	return background.Loop{Name: "analytics-flusher", Run: c.runFlusher}
}

// Send enqueues an event for the named stream. The event is a flat JSON
// object; OpenObserve indexes every key. Send never blocks on the network:
// a stream that reaches MaxBatchSize wakes the flusher, and a stream
// already holding MaxBuffered events drops the new one. Returns silently
// when c is nil or closed.
func (c *Client) Send(_ context.Context, stream string, event map[string]any) {
	if c == nil || stream == "" || len(event) == 0 {
		return
	}
	// Always stamp a canonical timestamp. OpenObserve requires _timestamp
	// in microseconds; using UnixMicro keeps the events ordered even when
	// the caller forgets to set anything.
	if _, ok := event["_timestamp"]; !ok {
		event["_timestamp"] = time.Now().UnixMicro()
	}

	c.mu.Lock()
	if c.stopped {
		c.mu.Unlock()
		return
	}
	if len(c.buckets[stream]) >= c.maxBuffered {
		c.dropped++
		c.mu.Unlock()
		return
	}
	c.buckets[stream] = append(c.buckets[stream], event)
	full := len(c.buckets[stream]) >= c.maxBatch
	c.mu.Unlock()

	if full {
		select {
		case c.kick <- struct{}{}:
		default: // a wake-up is already pending
		}
	}
}

// Dropped reports how many events were discarded because a stream's
// buffer was full.
func (c *Client) Dropped() int64 {
	if c == nil {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.dropped
}

// Close stops the flusher, then drains every buffered event with ctx (the
// caller's shutdown deadline). Later Sends are no-ops. Safe to call on a
// nil Client and more than once.
func (c *Client) Close(ctx context.Context) error {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	if c.stopped {
		c.mu.Unlock()
		return nil
	}
	c.stopped = true
	c.mu.Unlock()

	// If the shutdown deadline passes while the flusher is mid-request,
	// abort that request instead of outliving the caller.
	stopAbort := context.AfterFunc(ctx, c.lifeCancel)
	defer stopAbort()
	defer c.lifeCancel()
	c.stopOnce.Do(func() { close(c.stopCh) })
	c.mu.Lock()
	done := c.loopDone
	c.mu.Unlock()
	if done != nil {
		<-done
	}

	var firstErr error
	for stream, batch := range c.takeAll() {
		if err := c.flush(ctx, stream, batch); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// runFlusher drains the buffers on every tick and whenever a stream fills
// a batch. Ticks are cheap — if nothing is buffered the loop iteration
// exits before touching the network. It runs under Frame's background
// consumer and returns when ctx is cancelled or Close stops the client.
func (c *Client) runFlusher(ctx context.Context) error {
	c.mu.Lock()
	if c.stopped {
		c.mu.Unlock()
		return nil
	}
	if c.loopRunning {
		c.mu.Unlock()
		return errors.New("analytics: flusher loop already running")
	}
	c.loopRunning = true
	done := make(chan struct{})
	c.loopDone = done
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		c.loopRunning = false
		close(done)
		c.mu.Unlock()
	}()

	t := time.NewTicker(c.flushInt)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-c.stopCh:
			return nil
		case <-t.C:
		case <-c.kick:
		}
		for stream, batch := range c.takeAll() {
			// Errors are non-fatal: analytics loss is better than
			// cascading failure. The HTTP client's timeout bounds each
			// request. A transient failure keeps the batch for the next
			// tick; a permanent one drops it.
			if err := c.flush(c.lifeCtx, stream, batch); err != nil {
				if errors.Is(err, errPermanent) {
					c.countDropped(len(batch))
				} else {
					c.requeue(stream, batch)
				}
			}
		}
	}
}

// takeAll swaps out every non-empty bucket.
func (c *Client) takeAll() map[string][]map[string]any {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make(map[string][]map[string]any, len(c.buckets))
	for stream, batch := range c.buckets {
		if len(batch) > 0 {
			out[stream] = batch
			delete(c.buckets, stream)
		}
	}
	return out
}

// errPermanent marks a flush failure that retrying cannot fix.
var errPermanent = errors.New("permanent")

func (c *Client) countDropped(n int) {
	c.mu.Lock()
	c.dropped += int64(n)
	c.mu.Unlock()
}

// requeue puts a failed batch back at the front of its stream's buffer, so
// the oldest events go out first. The buffer stays bounded by maxBuffered:
// what does not fit (the newest events) is dropped and counted.
func (c *Client) requeue(stream string, batch []map[string]any) {
	c.mu.Lock()
	defer c.mu.Unlock()
	merged := append(batch[:len(batch):len(batch)], c.buckets[stream]...)
	if over := len(merged) - c.maxBuffered; over > 0 {
		c.dropped += int64(over)
		merged = merged[:c.maxBuffered]
	}
	c.buckets[stream] = merged
}

// flush posts a single batch. Errors are non-fatal — analytics loss is
// better than cascading failure into the caller's request path. Callers
// can check the return in tests; production ignores it.
func (c *Client) flush(ctx context.Context, stream string, batch []map[string]any) error {
	if len(batch) == 0 {
		return nil
	}
	body, err := json.Marshal(batch)
	if err != nil {
		return fmt.Errorf("analytics: marshal batch: %w: %w", errPermanent, err)
	}

	url := fmt.Sprintf("%s/api/%s/%s/_json", c.baseURL, c.org, stream)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("analytics: build request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if c.username != "" {
		req.SetBasicAuth(c.username, c.password)
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("analytics: do %s: %w", stream, err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode >= 300 {
		err := fmt.Errorf("analytics: %s status %d", stream, resp.StatusCode)
		if resp.StatusCode >= 400 && resp.StatusCode < 500 &&
			resp.StatusCode != http.StatusRequestTimeout && resp.StatusCode != http.StatusTooManyRequests {
			err = fmt.Errorf("%w: %w", errPermanent, err)
		}
		return err
	}
	return nil
}

// ErrDisabled is returned by configuration helpers when required fields
// are missing and strict mode is on. Services should treat this as a
// warning rather than a fatal — the client just won't ingest.
var ErrDisabled = errors.New("analytics: disabled (missing BaseURL)")
