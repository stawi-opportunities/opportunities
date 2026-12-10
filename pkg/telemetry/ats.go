package telemetry

import (
	"context"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// Reasons an ATS message found no recipient service-notification can
// deliver to.
const (
	// RecipientNoAddress: the message names no profile, contact, email
	// address or phone number. It is dropped.
	RecipientNoAddress = "no_address"
	// RecipientNoResolver: the ATS has no service-profile client to look
	// the address's contact up with. It is retried.
	RecipientNoResolver = "no_resolver"
	// RecipientLookupFailed: service-profile did not return the address's
	// contact. It is retried.
	RecipientLookupFailed = "lookup_failed"
)

// ATSRecipientsUnresolved counts ATS send attempts that found no recipient
// service-notification can deliver to (a profile or contact id). A message
// retried counts once per attempt: alert on the rate.
var ATSRecipientsUnresolved metric.Int64Counter

// InitATS registers the ATS metrics. Called once from the ATS's main.
func InitATS() error {
	var err error
	ATSRecipientsUnresolved, err = meter.Int64Counter("ats.notification.recipient_unresolved",
		metric.WithDescription("ATS send attempts not sent because no profile or contact id could be resolved for the recipient, by outbox kind and reason (no_address, no_resolver, lookup_failed)"),
	)
	return err
}

// RecordATSRecipientUnresolved counts one ATS message attempt with no
// deliverable recipient.
func RecordATSRecipientUnresolved(kind, reason string) {
	if ATSRecipientsUnresolved == nil {
		return
	}
	ATSRecipientsUnresolved.Add(context.Background(), 1, metric.WithAttributes(
		attribute.String("kind", kind), attribute.String("reason", reason)))
}
