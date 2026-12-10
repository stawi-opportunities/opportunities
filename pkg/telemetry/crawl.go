package telemetry

import (
	"context"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// Crawl-dispatch observability. Both the 2026-06-03 and 2026-06-11 crawl
// outages were silent because nothing counted dispatches: the pipeline
// can stop crawling entirely with every component "healthy". These
// counters make "zero crawls dispatched" and "gate closed" alertable.
var (
	CrawlDispatches    metric.Int64Counter
	CrawlCompletions   metric.Int64Counter
	CrawlSilentLoss    metric.Int64Counter
	SourceHealthEvents metric.Int64Counter
	RetentionExpired   metric.Int64Counter
	// AgeRetentionChanged counts listings the age retention rule expired or
	// revived (attribute change=expired|revived).
	AgeRetentionChanged metric.Int64Counter
	HowToApplyBacklog   metric.Int64Gauge
	HowToApplyUnavail   metric.Int64Counter
	PDFAdvertDocuments  metric.Int64Counter
	PDFAdvertPosts      metric.Int64Counter
)

// InitCrawl registers the crawl-pipeline metrics. Called from Init().
func InitCrawl() error {
	var err error

	CrawlDispatches, err = meter.Int64Counter("crawl.dispatch.total",
		metric.WithDescription("Crawl dispatch attempts by outcome (emitted/denied/skipped) and driver (schedule/overdue)"),
	)
	if err != nil {
		return err
	}

	CrawlCompletions, err = meter.Int64Counter("crawl.completed.total",
		metric.WithDescription("Completed crawls by outcome (success/failure)"),
	)
	if err != nil {
		return err
	}

	CrawlSilentLoss, err = meter.Int64Counter("crawl.silent_loss.total",
		metric.WithDescription("Best-effort crawl paths that dropped data"),
	)
	if err != nil {
		return err
	}

	SourceHealthEvents, err = meter.Int64Counter("crawl.source.health.total",
		metric.WithDescription("Source health transitions (failure/recovered/degraded/needs_tuning)"),
	)
	if err != nil {
		return err
	}

	RetentionExpired, err = meter.Int64Counter("retention.jobs.expired",
		metric.WithDescription("Opportunities hidden by the stale-job retention sweep"),
	)
	if err != nil {
		return err
	}

	AgeRetentionChanged, err = meter.Int64Counter("retention.age.changed",
		metric.WithDescription("Listings the age retention rule expired or revived (change attribute)"),
	)
	if err != nil {
		return err
	}

	HowToApplyBacklog, err = meter.Int64Gauge("howtoapply.backlog.rows",
		metric.WithDescription("Active opportunities waiting for the how-to-apply peel, by state (pending/stale/legacy)"),
	)
	if err != nil {
		return err
	}

	HowToApplyUnavail, err = meter.Int64Counter("howtoapply.peel.unavailable",
		metric.WithDescription("How-to-apply peels that failed because inference was unavailable, by reason (transport/rate_or_5xx/auth_or_config/cancelled)"),
	)
	if err != nil {
		return err
	}

	PDFAdvertDocuments, err = meter.Int64Counter("crawl.pdf_adverts.documents.total",
		metric.WithDescription("Advert PDFs read by the pdf_adverts engine, by profile and outcome (parsed/scanned/too_large/malformed/not_pdf/fetch_failed/closed/no_posts; index_empty counts a pass whose index yielded none)"),
	)
	if err != nil {
		return err
	}

	PDFAdvertPosts, err = meter.Int64Counter("crawl.pdf_adverts.posts.total",
		metric.WithDescription("Posts found in advert PDFs, by profile and outcome (emitted, or why not: expired/no_title/no_closing_date/closing_date_out_of_range/short_body/duplicate_number)"),
	)
	if err != nil {
		return err
	}
	if err := InitDestination(); err != nil {
		return err
	}
	return InitDiscovery()
}

// RecordPDFAdvertDocument counts one advert PDF by outcome. A profile whose
// documents keep ending in no_posts has a layout the profile no longer
// matches.
func RecordPDFAdvertDocument(profile, outcome string) {
	if PDFAdvertDocuments == nil {
		return
	}
	PDFAdvertDocuments.Add(context.Background(), 1, metric.WithAttributes(
		attribute.String("profile", profile), attribute.String("outcome", outcome)))
}

// RecordPDFAdvertPost counts one post found in an advert PDF by outcome.
func RecordPDFAdvertPost(profile, outcome string) {
	if PDFAdvertPosts == nil {
		return
	}
	PDFAdvertPosts.Add(context.Background(), 1, metric.WithAttributes(
		attribute.String("profile", profile), attribute.String("outcome", outcome)))
}

// RecordHowToApplyUnavailable counts one peel that failed because inference
// was unavailable.
func RecordHowToApplyUnavailable(reason string) {
	if HowToApplyUnavail == nil {
		return
	}
	HowToApplyUnavail.Add(context.Background(), 1, metric.WithAttributes(attribute.String("reason", reason)))
}

// RecordHowToApplyBacklog records the rows waiting for the how-to-apply
// peel in one state.
func RecordHowToApplyBacklog(state string, n int64) {
	if HowToApplyBacklog == nil {
		return
	}
	HowToApplyBacklog.Record(context.Background(), n, metric.WithAttributes(attribute.String("state", state)))
}

// RecordCrawlDispatch counts one dispatch attempt. outcome is
// "emitted", "denied" (backpressure) or "skipped" (inactive source);
// driver is "schedule" (per-source Trustage cron) or "overdue" (catch-up
// sweep).
func RecordCrawlDispatch(outcome, driver string) {
	if CrawlDispatches == nil {
		return
	}
	CrawlDispatches.Add(context.Background(), 1,
		metric.WithAttributes(
			attribute.String("outcome", outcome),
			attribute.String("driver", driver),
		))
}

// RecordCrawlCompletion counts one finished crawl. outcome is "success"
// or "failure".
func RecordCrawlCompletion(outcome string) {
	if CrawlCompletions == nil {
		return
	}
	CrawlCompletions.Add(context.Background(), 1,
		metric.WithAttributes(attribute.String("outcome", outcome)))
}

// RecordCrawlSilentLoss counts a best-effort drop that previously left no
// signal. kind is a short, low-cardinality tag: "detail_fetch_skip",
// Values are bounded failure-reason labels defined by callers.
func RecordCrawlSilentLoss(kind string) {
	if CrawlSilentLoss == nil {
		return
	}
	CrawlSilentLoss.Add(context.Background(), 1,
		metric.WithAttributes(attribute.String("kind", kind)))
}

// RecordSourceHealthEvent counts a source health transition. event is
// "failure", "recovered", "degraded" or "needs_tuning".
func RecordSourceHealthEvent(event string) {
	if SourceHealthEvents == nil {
		return
	}
	SourceHealthEvents.Add(context.Background(), 1,
		metric.WithAttributes(attribute.String("event", event)))
}

// RecordAgeRetention counts listings the age retention sweep expired and
// revived.
func RecordAgeRetention(expired, revived int64) {
	if AgeRetentionChanged == nil {
		return
	}
	if expired > 0 {
		AgeRetentionChanged.Add(context.Background(), expired, metric.WithAttributes(attribute.String("change", "expired")))
	}
	if revived > 0 {
		AgeRetentionChanged.Add(context.Background(), revived, metric.WithAttributes(attribute.String("change", "revived")))
	}
}

// RecordRetentionExpired counts opportunities hidden by the stale-job
// sweep.
func RecordRetentionExpired(n int64) {
	if RetentionExpired == nil || n <= 0 {
		return
	}
	RetentionExpired.Add(context.Background(), n)
}
