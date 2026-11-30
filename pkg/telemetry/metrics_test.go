package telemetry_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/stawi-opportunities/opportunities/pkg/telemetry"
)

// A failed feedback lookup is counted per path, so an alert can fire when
// notifications are being held back.
func TestRecordFeedbackLookupFailed(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	otel.SetMeterProvider(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)))
	require.NoError(t, telemetry.Init())

	telemetry.RecordFeedbackLookupFailed(telemetry.FeedbackPathFanout)
	telemetry.RecordFeedbackLookupFailed(telemetry.FeedbackPathFanout)
	telemetry.RecordFeedbackLookupFailed(telemetry.FeedbackPathAlerts)

	var rm metricdata.ResourceMetrics
	require.NoError(t, reader.Collect(context.Background(), &rm))
	got := map[string]int64{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != "matching.feedback.lookup_failed" {
				continue
			}
			for _, dp := range m.Data.(metricdata.Sum[int64]).DataPoints {
				path, _ := dp.Attributes.Value("path")
				got[path.AsString()] += dp.Value
			}
		}
	}
	require.Equal(t, map[string]int64{"fanout": 2, "alerts": 1}, got)
}
