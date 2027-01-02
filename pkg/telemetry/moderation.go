package telemetry

import (
	"context"
	"fmt"
	"time"

	"github.com/pitabwire/util"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// Held-listing gauges (exported to Prometheus as moderation_held_listings
// and moderation_held_oldest_age_seconds, label queue).
const (
	MetricHeldListings  = "moderation.held_listings"
	MetricHeldOldestAge = "moderation.held_oldest_age_seconds"
)

// HeldQueueReading is one held queue as the database holds it.
type HeldQueueReading struct {
	Queue  string
	Count  int64
	Oldest time.Time
}

// RegisterHeldQueueGauges registers the held-listing gauges. They are
// observed lazily: read runs once per metric collection (the exporter's
// interval), never on a timer of its own. Each of queues is reported, 0 when
// read does not return it; a failed read reports nothing that collection.
// now is the clock (nil: time.Now).
func RegisterHeldQueueGauges(read func(ctx context.Context) ([]HeldQueueReading, error), now func() time.Time,
	queues ...string,
) (metric.Registration, error) {
	if now == nil {
		now = time.Now
	}
	count, err := meter.Int64ObservableGauge(MetricHeldListings,
		metric.WithDescription("Listings hidden waiting for a moderator's review, by queue (posts: free posts in "+
			"\"Posts to review\"; crawled: crawled listings held as suspected scams or discriminatory ads)"))
	if err != nil {
		return nil, fmt.Errorf("telemetry: %s: %w", MetricHeldListings, err)
	}
	age, err := meter.Float64ObservableGauge(MetricHeldOldestAge,
		metric.WithDescription("Seconds since the oldest listing in the queue was held (0 when the queue is empty)"))
	if err != nil {
		return nil, fmt.Errorf("telemetry: %s: %w", MetricHeldOldestAge, err)
	}
	reg, err := meter.RegisterCallback(func(ctx context.Context, o metric.Observer) error {
		readings, rerr := read(ctx)
		if rerr != nil {
			util.Log(ctx).WithError(rerr).Warn("telemetry: held queue gauges not observed")
			return nil
		}
		byQueue := make(map[string]HeldQueueReading, len(readings))
		for _, r := range readings {
			byQueue[r.Queue] = r
		}
		t := now()
		for _, q := range queues {
			r := byQueue[q]
			attrs := metric.WithAttributes(attribute.String("queue", q))
			o.ObserveInt64(count, r.Count, attrs)
			var secs float64
			if r.Count > 0 && !r.Oldest.IsZero() {
				secs = max(t.Sub(r.Oldest).Seconds(), 0)
			}
			o.ObserveFloat64(age, secs, attrs)
		}
		return nil
	}, count, age)
	if err != nil {
		return nil, fmt.Errorf("telemetry: held queue gauges: %w", err)
	}
	return reg, nil
}

// Review notice gauges (exported to Prometheus as moderation_review_notices,
// label status, and moderation_review_notices_oldest_pending_age_seconds):
// the outbox of the notices that tell moderators a post is held.
const (
	MetricReviewNotices                 = "moderation.review_notices"
	MetricReviewNoticesOldestPendingAge = "moderation.review_notices_oldest_pending_age_seconds"
)

// ReviewNoticeReading is the review notice outbox as the database holds it.
type ReviewNoticeReading struct {
	Pending       int64
	Failed        int64
	OldestPending time.Time
}

// RegisterReviewNoticeGauges registers the review notice gauges, observed
// lazily like RegisterHeldQueueGauges: read runs once per metric
// collection; a failed read reports nothing that collection. now is the
// clock (nil: time.Now).
func RegisterReviewNoticeGauges(read func(ctx context.Context) (ReviewNoticeReading, error), now func() time.Time,
) (metric.Registration, error) {
	if now == nil {
		now = time.Now
	}
	count, err := meter.Int64ObservableGauge(MetricReviewNotices,
		metric.WithDescription("Moderator review notices by status (pending: not yet delivered, including holds "+
			"waiting for a moderator list; failed: gave up after every attempt, kept 180 days)"))
	if err != nil {
		return nil, fmt.Errorf("telemetry: %s: %w", MetricReviewNotices, err)
	}
	age, err := meter.Float64ObservableGauge(MetricReviewNoticesOldestPendingAge,
		metric.WithDescription("Seconds since the oldest pending moderator review notice was queued (0 when none is)"))
	if err != nil {
		return nil, fmt.Errorf("telemetry: %s: %w", MetricReviewNoticesOldestPendingAge, err)
	}
	reg, err := meter.RegisterCallback(func(ctx context.Context, o metric.Observer) error {
		r, rerr := read(ctx)
		if rerr != nil {
			util.Log(ctx).WithError(rerr).Warn("telemetry: review notice gauges not observed")
			return nil
		}
		o.ObserveInt64(count, r.Pending, metric.WithAttributes(attribute.String("status", "pending")))
		o.ObserveInt64(count, r.Failed, metric.WithAttributes(attribute.String("status", "failed")))
		var secs float64
		if r.Pending > 0 && !r.OldestPending.IsZero() {
			secs = max(now().Sub(r.OldestPending).Seconds(), 0)
		}
		o.ObserveFloat64(age, secs)
		return nil
	}, count, age)
	if err != nil {
		return nil, fmt.Errorf("telemetry: review notice gauges: %w", err)
	}
	return reg, nil
}
