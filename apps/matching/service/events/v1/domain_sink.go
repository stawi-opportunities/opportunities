package v1

import (
	"context"
	"encoding/json"

	"github.com/pitabwire/frame/v3/events"
	"github.com/pitabwire/util"

	eventsv1 "github.com/stawi-opportunities/opportunities/pkg/events/v1"
)

// UnconsumedDomainTopics lists the domain events matching emits on its own
// events queue for analytics and future bus bridges, but does not consume.
// User-facing side effects (match alerts, digests, nudges) are sent to the
// notification service directly at the emit site; these events carry no
// further work.
//
// Frame delivers every emitted event back to this service's events queue.
// In strict mode an event with no registered handler is nacked ("event not
// found in registry") and redelivered forever, so each topic here gets an
// acking sink. Strict mode itself stays on: an event nobody declared (a
// typo, or a newer publisher during a rolling deploy) still fails loud.
func UnconsumedDomainTopics() []string {
	return []string{
		eventsv1.TopicCandidateMatchesReady,
		eventsv1.TopicCandidateCVStaleNudge,
		eventsv1.TopicCandidateWeeklyJobsDigest,
	}
}

// DomainEventSinks returns one acking handler per UnconsumedDomainTopics
// entry, ready for frame.WithRegisterEvents.
func DomainEventSinks() []events.EventI {
	topics := UnconsumedDomainTopics()
	sinks := make([]events.EventI, 0, len(topics))
	for _, topic := range topics {
		sinks = append(sinks, domainEventSink{topic: topic})
	}
	return sinks
}

// domainEventSink acknowledges a domain event without doing any work.
type domainEventSink struct {
	topic string
}

func (s domainEventSink) Name() string { return s.topic }

func (s domainEventSink) PayloadType() any {
	var raw json.RawMessage
	return &raw
}

func (s domainEventSink) Validate(context.Context, any) error { return nil }

func (s domainEventSink) Execute(ctx context.Context, _ any) error {
	util.Log(ctx).WithField("event", s.topic).Debug("domain event acknowledged (no in-service consumer)")
	return nil
}

// DomainEventHandlers is every events-queue handler for the domain events
// matching emits: the acking sinks plus the consumers that do work
// (cv-improved → the CV fixes store). cmd/main.go registers exactly this.
func DomainEventHandlers(fixes CVFixesSaver) []events.EventI {
	return append(DomainEventSinks(), NewCVFixesStoreHandler(fixes))
}
