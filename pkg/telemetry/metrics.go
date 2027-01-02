package telemetry

import (
	"context"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

var (
	meter = otel.Meter("stawi.opportunities.pipeline")

	OpportunitiesReady      metric.Int64Counter
	VerifyRejections        metric.Int64Counter
	ExtractionLatency       metric.Float64Histogram
	AIExtractions           metric.Int64Counter
	AIFailures              metric.Int64Counter
	PreferenceTriggeredRuns metric.Int64Counter
	MatchSideEffectsDropped metric.Int64Counter
	ChatSessionEndsDropped  metric.Int64Counter
	MatchFeedbackVotes      metric.Int64Counter
	MatchFeedbackUndos      metric.Int64Counter
	ShortlistItemsServed    metric.Int64Counter
	FeedbackLookupFailed    metric.Int64Counter
	AcceptedByEmployer      metric.Int64Counter
	HeldListings            metric.Int64Counter
	// BillingDuplicateSubscriptions counts second billing subscriptions
	// paid while the candidate held another (cancelled, owed a refund).
	BillingDuplicateSubscriptions metric.Int64Counter
	// BillingRefundEventsMissed counts refunded subscription payments whose
	// subscription.refunded event never arrived within the grace window
	// (the reconciler applied them instead).
	BillingRefundEventsMissed metric.Int64Counter
)

// Init registers all pipeline metrics with the global OTel meter provider.
// It should be called once early in main(), before any pipeline handlers run.
func Init() error {
	var err error

	OpportunitiesReady, err = meter.Int64Counter("pipeline.opportunities.ready",
		metric.WithDescription("Opportunities that reached ready stage (per kind)"),
	)
	if err != nil {
		return err
	}

	AcceptedByEmployer, err = meter.Int64Counter("pipeline.accepted.by_employer",
		metric.WithDescription("Accepted listings per source and whether they name an employer; a jump in the missing share on a board that names employers is a broken company selector"),
	)
	if err != nil {
		return err
	}

	HeldListings, err = meter.Int64Counter("pipeline.accepted.held",
		metric.WithDescription("Accepted listings held from publishing for review (scams or discriminatory ads, per kind/reason)"),
	)
	if err != nil {
		return err
	}

	VerifyRejections, err = meter.Int64Counter("pipeline.verify.rejections",
		metric.WithDescription("Variants rejected by opportunity.Verify (per kind/reason)"),
	)
	if err != nil {
		return err
	}

	ExtractionLatency, err = meter.Float64Histogram("pipeline.extraction.latency_seconds",
		metric.WithDescription("Extraction stage latency in seconds (per kind)"),
	)
	if err != nil {
		return err
	}

	AIExtractions, err = meter.Int64Counter("pipeline.ai.extractions",
		metric.WithDescription("AI extraction attempts"),
	)
	if err != nil {
		return err
	}

	AIFailures, err = meter.Int64Counter("pipeline.ai.failures",
		metric.WithDescription("AI extraction failures"),
	)
	if err != nil {
		return err
	}

	PreferenceTriggeredRuns, err = meter.Int64Counter("pipeline.matching.preference_triggered_runs",
		metric.WithDescription("Match runs triggered by a preferences-updated event, labelled by kind"),
	)
	if err != nil {
		return err
	}

	MatchSideEffectsDropped, err = meter.Int64Counter("pipeline.matching.side_effects_dropped",
		metric.WithDescription("Matches-ready events and alerts dropped because the worker pool refused them"),
	)
	if err != nil {
		return err
	}

	ChatSessionEndsDropped, err = meter.Int64Counter("matching.chat.session_ends_dropped",
		metric.WithDescription("Retired chat-agent sessions not ended because the end queue was full"),
	)
	if err != nil {
		return err
	}

	MatchFeedbackVotes, err = meter.Int64Counter("matching.feedback.votes",
		metric.WithDescription("Match feedback votes recorded, by vote (good|not_for_me), reason and source; "+
			"feedback rate = votes / matching.shortlist.items_served, not-for-me rate by reason = votes{vote=not_for_me,reason} / votes"),
	)
	if err != nil {
		return err
	}

	MatchFeedbackUndos, err = meter.Int64Counter("matching.feedback.undos",
		metric.WithDescription("Match feedback votes cleared (undo)"),
	)
	if err != nil {
		return err
	}

	BillingDuplicateSubscriptions, err = meter.Int64Counter("billing.subscriptions.duplicate",
		metric.WithDescription("Second seeker billing subscriptions paid while another was active: cancelled in billing, "+
			"owed a refund (candidate_checkouts.activation_outcome='duplicate_subscription')"),
	)
	if err != nil {
		return err
	}

	BillingRefundEventsMissed, err = meter.Int64Counter("billing.refund_events.missed",
		metric.WithDescription("Refunded seeker subscription payments whose subscription.refunded event never arrived "+
			"within the grace window; the reconciler applied them"),
	)
	if err != nil {
		return err
	}

	ShortlistItemsServed, err = meter.Int64Counter("matching.shortlist.items_served",
		metric.WithDescription("Matches served on the shortlist feed (the denominator of the feedback rate)"),
	)
	if err != nil {
		return err
	}

	FeedbackLookupFailed, err = meter.Int64Counter("matching.feedback.lookup_failed",
		metric.WithDescription("Match feedback lookups that failed, by path (alerts|fanout|weekly_jobs_digest|matches_digest); "+
			"each one held a notification back (fail closed)"),
	)
	if err != nil {
		return err
	}

	if err = InitCrawl(); err != nil {
		return err
	}

	return nil
}

// RecordOpportunityReady increments the per-kind ready counter. Safe to
// call before Init (e.g. from tests); the no-op branch keeps unwired
// callsites from panicking.
func RecordOpportunityReady(kind string) {
	if OpportunitiesReady == nil {
		return
	}
	OpportunitiesReady.Add(context.Background(), 1,
		metric.WithAttributes(attribute.String("kind", kind)))
}

// RecordVerifyRejection increments the verify-rejection counter with
// the kind and the categorised reason ("mismatch", "missing_<field>",
// "unknown").
func RecordVerifyRejection(kind, reason string) {
	if VerifyRejections == nil {
		return
	}
	VerifyRejections.Add(context.Background(), 1,
		metric.WithAttributes(
			attribute.String("kind", kind),
			attribute.String("reason", reason),
		))
}

// RecordExtractionLatency observes the extraction-stage duration for a
// given kind. seconds is the elapsed time in seconds (use
// time.Since(t).Seconds()).
func RecordExtractionLatency(kind string, seconds float64) {
	if ExtractionLatency == nil {
		return
	}
	ExtractionLatency.Record(context.Background(), seconds,
		metric.WithAttributes(attribute.String("kind", kind)))
}

// RecordPreferenceTriggeredRun increments the preference-triggered-runs
// counter. kind is the matcher kind whose preferences fired the rerun.
func RecordPreferenceTriggeredRun(kind string) {
	if PreferenceTriggeredRuns == nil {
		return
	}
	PreferenceTriggeredRuns.Add(context.Background(), 1,
		metric.WithAttributes(attribute.String("kind", kind)))
}

// RecordMatchSideEffectsDropped counts matches-ready side effects the
// worker pool refused.
func RecordMatchSideEffectsDropped() {
	if MatchSideEffectsDropped == nil {
		return
	}
	MatchSideEffectsDropped.Add(context.Background(), 1)
}

// RecordChatSessionEndsDropped counts retired chat-agent sessions dropped
// from the full end queue (they are left to the agent's own lifecycle).
func RecordChatSessionEndsDropped(n int) {
	if ChatSessionEndsDropped == nil || n <= 0 {
		return
	}
	ChatSessionEndsDropped.Add(context.Background(), int64(n))
}

// RecordMatchFeedback counts one recorded vote. reason is "" for a good
// match or a not-for-me without a reason ("none" is recorded then).
func RecordMatchFeedback(vote, reason, source string) {
	if MatchFeedbackVotes == nil {
		return
	}
	if reason == "" {
		reason = "none"
	}
	if source == "" {
		source = "unknown"
	}
	MatchFeedbackVotes.Add(context.Background(), 1,
		metric.WithAttributes(
			attribute.String("vote", vote),
			attribute.String("reason", reason),
			attribute.String("source", source),
		))
}

// RecordMatchFeedbackUndo counts one cleared vote.
func RecordMatchFeedbackUndo() {
	if MatchFeedbackUndos == nil {
		return
	}
	MatchFeedbackUndos.Add(context.Background(), 1)
}

// RecordShortlistItemsServed counts matches served on the shortlist feed.
func RecordShortlistItemsServed(n int) {
	if ShortlistItemsServed == nil || n <= 0 {
		return
	}
	ShortlistItemsServed.Add(context.Background(), int64(n))
}

// Feedback lookup paths (RecordFeedbackLookupFailed).
const (
	FeedbackPathAlerts           = "alerts"
	FeedbackPathFanout           = "fanout"
	FeedbackPathWeeklyJobsDigest = "weekly_jobs_digest"
	FeedbackPathMatchesDigest    = "matches_digest"
)

// RecordFeedbackLookupFailed counts one failed vote lookup on a notification
// path; the notification was held back (fail closed).
func RecordFeedbackLookupFailed(path string) {
	if FeedbackLookupFailed == nil {
		return
	}
	FeedbackLookupFailed.Add(context.Background(), 1, metric.WithAttributes(attribute.String("path", path)))
}

// RecordAcceptedEmployer counts one accepted listing of a source by whether
// it names an employer ("present" / "missing"). Informal ads legitimately
// name none; a board of professional jobs whose missing share jumps has a
// broken company extractor.
func RecordAcceptedEmployer(sourceID, kind string, hasEmployer bool) {
	if AcceptedByEmployer == nil {
		return
	}
	employer := "present"
	if !hasEmployer {
		employer = "missing"
	}
	AcceptedByEmployer.Add(context.Background(), 1, metric.WithAttributes(
		attribute.String("source_id", sourceID),
		attribute.String("kind", kind),
		attribute.String("employer", employer),
	))
}

// RecordHeld counts one listing held from publishing (crawlaccept hold
// reasons: "fee", "mlm", "phone_only", "gender", "age", "tribe",
// "religion").
func RecordHeld(kind, reason string) {
	if HeldListings == nil {
		return
	}
	HeldListings.Add(context.Background(), 1, metric.WithAttributes(
		attribute.String("kind", kind),
		attribute.String("reason", reason),
	))
}

// RecordBillingDuplicateSubscription counts one duplicate seeker billing
// subscription that was cancelled and is owed a refund.
func RecordBillingDuplicateSubscription() {
	if BillingDuplicateSubscriptions == nil {
		return
	}
	BillingDuplicateSubscriptions.Add(context.Background(), 1)
}

// RecordBillingRefundEventMissed counts a refunded subscription payment the
// reconciler applied because billing's subscription.refunded never came.
func RecordBillingRefundEventMissed() {
	if BillingRefundEventsMissed == nil {
		return
	}
	BillingRefundEventsMissed.Add(context.Background(), 1)
}
