package telemetry

import (
	"context"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// Destination-enrichment observability: how often a listing's real job page
// (employer site or ATS) is reached, what stopped the rest, and which hosts
// refuse us.
var (
	DestinationOutcomes metric.Int64Counter
	DestinationTraps    metric.Int64Counter
	DestinationBlocked  metric.Int64Counter
	DestinationBacklog  metric.Int64Gauge
)

// InitDestination registers the destination-enrichment metrics. Called from
// InitCrawl.
func InitDestination() error {
	var err error
	if DestinationOutcomes, err = meter.Int64Counter("destination.enrich.total",
		metric.WithDescription("Destination enrichment attempts by outcome (merged, unchanged, closed, mismatch, trap, blocked, ...) and extraction method"),
	); err != nil {
		return err
	}
	if DestinationTraps, err = meter.Int64Counter("destination.trap.total",
		metric.WithDescription("Destination fetches stopped at a trap, by reason (challenge, login, js_required, redirect_loop, shortener_chain, ...)"),
	); err != nil {
		return err
	}
	if DestinationBlocked, err = meter.Int64Counter("destination.blocked.total",
		metric.WithDescription("Destination fetches a host refused (403/429, robots.txt), by registrable domain"),
	); err != nil {
		return err
	}
	DestinationBacklog, err = meter.Int64Gauge("destination.backlog",
		metric.WithDescription("Destination-enrichment rows by status"),
	)
	return err
}

// RecordDestinationOutcome counts one enrichment attempt.
func RecordDestinationOutcome(outcome, method string) {
	if DestinationOutcomes == nil {
		return
	}
	DestinationOutcomes.Add(context.Background(), 1, metric.WithAttributes(
		attribute.String("outcome", outcome), attribute.String("method", method)))
}

// RecordDestinationTrap counts one fetch stopped at a trap.
func RecordDestinationTrap(reason string) {
	if DestinationTraps == nil {
		return
	}
	DestinationTraps.Add(context.Background(), 1, metric.WithAttributes(attribute.String("reason", reason)))
}

// RecordDestinationBlocked counts one refusal by a host (registrable domain).
func RecordDestinationBlocked(domain, reason string) {
	if DestinationBlocked == nil {
		return
	}
	DestinationBlocked.Add(context.Background(), 1, metric.WithAttributes(
		attribute.String("domain", domain), attribute.String("reason", reason)))
}

// RecordDestinationBacklog records the enrichment rows in one status.
func RecordDestinationBacklog(status string, n int64) {
	if DestinationBacklog == nil {
		return
	}
	DestinationBacklog.Record(context.Background(), n, metric.WithAttributes(attribute.String("status", status)))
}
