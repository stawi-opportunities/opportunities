package telemetry

import (
	"context"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// Source-discovery observability: how hard discovery leans on the Common
// Crawl index, what sampling boards and career sites found, and how many
// sources it proposed for review.
var (
	DiscoveryCCRequests metric.Int64Counter
	DiscoverySampled    metric.Int64Counter
	DiscoveryProposed   metric.Int64Counter
	DiscoveryRuns       metric.Int64Counter
)

// InitDiscovery registers the source-discovery metrics. Called from InitCrawl.
func InitDiscovery() error {
	var err error
	if DiscoveryCCRequests, err = meter.Int64Counter("source_discovery.cc_requests.total",
		metric.WithDescription("Common Crawl index requests by HTTP status class (2xx, 4xx, 5xx, error)"),
	); err != nil {
		return err
	}
	if DiscoverySampled, err = meter.Int64Counter("source_discovery.sampled.total",
		metric.WithDescription("Candidate boards and career sites sampled, by platform and outcome (qualified, not_africa, no_board, blocked, failed)"),
	); err != nil {
		return err
	}
	if DiscoveryProposed, err = meter.Int64Counter("source_discovery.proposed.total",
		metric.WithDescription("Sources discovery inserted paused for review, by discovered_by"),
	); err != nil {
		return err
	}
	DiscoveryRuns, err = meter.Int64Counter("source_discovery.runs.total",
		metric.WithDescription("Source-discovery runs by outcome (ok, partial, failed)"),
	)
	return err
}

// RecordDiscoveryCCRequest counts one Common Crawl index request.
func RecordDiscoveryCCRequest(class string) {
	if DiscoveryCCRequests == nil {
		return
	}
	DiscoveryCCRequests.Add(context.Background(), 1, metric.WithAttributes(attribute.String("status", class)))
}

// RecordDiscoverySampled counts one sampled candidate.
func RecordDiscoverySampled(platform, outcome string) {
	if DiscoverySampled == nil {
		return
	}
	DiscoverySampled.Add(context.Background(), 1, metric.WithAttributes(
		attribute.String("platform", platform), attribute.String("outcome", outcome)))
}

// RecordDiscoveryProposed counts one source proposed for review.
func RecordDiscoveryProposed(discoveredBy string) {
	if DiscoveryProposed == nil {
		return
	}
	DiscoveryProposed.Add(context.Background(), 1, metric.WithAttributes(attribute.String("discovered_by", discoveredBy)))
}

// RecordDiscoveryRun counts one discovery run.
func RecordDiscoveryRun(outcome string) {
	if DiscoveryRuns == nil {
		return
	}
	DiscoveryRuns.Add(context.Background(), 1, metric.WithAttributes(attribute.String("outcome", outcome)))
}
