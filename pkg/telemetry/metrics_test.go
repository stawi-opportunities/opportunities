package telemetry_test

import (
	"context"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/stawi-opportunities/opportunities/pkg/telemetry"
)

var (
	readerOnce   sync.Once
	sharedReader *sdkmetric.ManualReader
)

// testReader installs one meter provider for the test binary: the
// package's meter binds to the first global provider it sees, so every
// test reads the same one (counts are compared within a test only).
func testReader(t *testing.T) *sdkmetric.ManualReader {
	t.Helper()
	readerOnce.Do(func() {
		sharedReader = sdkmetric.NewManualReader()
		otel.SetMeterProvider(sdkmetric.NewMeterProvider(sdkmetric.WithReader(sharedReader)))
	})
	require.NoError(t, telemetry.Init())
	return sharedReader
}

// A failed feedback lookup is counted per path, so an alert can fire when
// notifications are being held back.
func TestRecordFeedbackLookupFailed(t *testing.T) {
	reader := testReader(t)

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

// Accepted listings are counted per source by whether they name an
// employer, and held ones per reason.
func TestRecordAcceptedEmployerAndHeld(t *testing.T) {
	reader := testReader(t)

	telemetry.RecordAcceptedEmployer("board", "job", true)
	telemetry.RecordAcceptedEmployer("board", "job", false)
	telemetry.RecordAcceptedEmployer("board", "job", false)
	telemetry.RecordHeld("job", "fee")

	var rm metricdata.ResourceMetrics
	require.NoError(t, reader.Collect(context.Background(), &rm))
	employer, held := map[string]int64{}, map[string]int64{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			for _, dp := range m.Data.(metricdata.Sum[int64]).DataPoints {
				switch m.Name {
				case "pipeline.accepted.by_employer":
					src, _ := dp.Attributes.Value("source_id")
					e, _ := dp.Attributes.Value("employer")
					employer[src.AsString()+"/"+e.AsString()] += dp.Value
				case "pipeline.accepted.held":
					r, _ := dp.Attributes.Value("reason")
					held[r.AsString()] += dp.Value
				}
			}
		}
	}
	require.Equal(t, map[string]int64{"board/present": 1, "board/missing": 2}, employer)
	require.Equal(t, map[string]int64{"fee": 1}, held)
}

// An ATS message with no deliverable recipient is counted per outbox kind
// and reason, so an alert can fire on invites or replies that never go out.
func TestRecordATSRecipientUnresolved(t *testing.T) {
	reader := testReader(t)
	require.NoError(t, telemetry.InitATS())

	telemetry.RecordATSRecipientUnresolved("workspace.invite", telemetry.RecipientLookupFailed)
	telemetry.RecordATSRecipientUnresolved("workspace.invite", telemetry.RecipientLookupFailed)
	telemetry.RecordATSRecipientUnresolved("post.intake.reply", telemetry.RecipientNoResolver)

	var rm metricdata.ResourceMetrics
	require.NoError(t, reader.Collect(context.Background(), &rm))
	got := map[string]int64{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != "ats.notification.recipient_unresolved" {
				continue
			}
			for _, dp := range m.Data.(metricdata.Sum[int64]).DataPoints {
				kind, _ := dp.Attributes.Value("kind")
				reason, _ := dp.Attributes.Value("reason")
				got[kind.AsString()+"/"+reason.AsString()] += dp.Value
			}
		}
	}
	require.Equal(t, map[string]int64{
		"workspace.invite/lookup_failed": 2,
		"post.intake.reply/no_resolver":  1,
	}, got)
}
