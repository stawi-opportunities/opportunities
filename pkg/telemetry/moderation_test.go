package telemetry_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/stawi-opportunities/opportunities/pkg/telemetry"
)

// gaugePoints reads the named gauge's value per queue label.
func gaugePoints[N int64 | float64](t *testing.T, rm metricdata.ResourceMetrics, name string) map[string]N {
	t.Helper()
	out := map[string]N{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != name {
				continue
			}
			g, ok := m.Data.(metricdata.Gauge[N])
			require.True(t, ok, "%s is a gauge", name)
			for _, dp := range g.DataPoints {
				q, _ := dp.Attributes.Value(attribute.Key("queue"))
				out[q.AsString()] = dp.Value
			}
		}
	}
	return out
}

func TestHeldQueueGauges_ObservedOnCollection(t *testing.T) {
	reader := testReader(t)
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	calls := 0
	var fail bool
	reg, err := telemetry.RegisterHeldQueueGauges(func(context.Context) ([]telemetry.HeldQueueReading, error) {
		calls++
		if fail {
			return nil, errors.New("db down")
		}
		return []telemetry.HeldQueueReading{{Queue: "posts", Count: 3, Oldest: now.Add(-3 * time.Hour)}}, nil
	}, func() time.Time { return now }, "posts", "crawled")
	require.NoError(t, err)
	t.Cleanup(func() { _ = reg.Unregister() })
	require.Zero(t, calls, "nothing is read until metrics are collected")

	var rm metricdata.ResourceMetrics
	require.NoError(t, reader.Collect(context.Background(), &rm))
	require.Equal(t, 1, calls, "one read per collection")
	require.Equal(t, map[string]int64{"posts": 3, "crawled": 0}, gaugePoints[int64](t, rm, telemetry.MetricHeldListings),
		"an empty queue reads 0, so an alert sees it drain")
	require.Equal(t, map[string]float64{"posts": 3 * 3600, "crawled": 0}, gaugePoints[float64](t, rm, telemetry.MetricHeldOldestAge))

	// A failed read reports nothing rather than a misleading zero.
	fail = true
	rm = metricdata.ResourceMetrics{}
	require.NoError(t, reader.Collect(context.Background(), &rm))
	require.Empty(t, gaugePoints[int64](t, rm, telemetry.MetricHeldListings))
}
