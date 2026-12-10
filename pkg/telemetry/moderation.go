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
			"\"Posts to review\"; crawled: crawled listings held as suspected scams)"))
	if err != nil {
		return nil, fmt.Errorf("telemetry: %s: %w", MetricHeldListings, err)
	}
	age, err := meter.Float64ObservableGauge(MetricHeldOldestAge,
		metric.WithDescription("Seconds since the oldest held listing in the queue was created (0 when the queue is empty)"))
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
