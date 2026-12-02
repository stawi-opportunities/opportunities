package main

import (
	"context"
	"testing"
	"time"

	"github.com/pitabwire/frame/v3"
	"github.com/pitabwire/frame/v3/frametests"

	candidatesconfig "github.com/stawi-opportunities/opportunities/apps/matching/config"
	eventsv1 "github.com/stawi-opportunities/opportunities/pkg/events/v1"
	"github.com/stawi-opportunities/opportunities/pkg/frametest"
)

type dlqSink struct{ got chan []byte }

func (s *dlqSink) Handle(_ context.Context, _ map[string]string, msg []byte) error {
	s.got <- msg
	return nil
}

func TestDeadLetterPublisher_DeliversPoisonedMessages(t *testing.T) {
	// The DLQ guard publishes onto SubjectMatchingDeadletter through the
	// queue manager. Frame resolves the name to a registered publisher, so
	// without one every dead-letter publish failed.
	cfg := candidatesconfig.CandidatesConfig{MatchingDeadletterQueueURL: "mem://test.matching.deadletter"}
	sink := &dlqSink{got: make(chan []byte, 1)}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ctx, svc := frame.NewServiceWithContext(ctx,
		frame.WithName("matching-dlq-test"),
		frametests.WithNoopDriver(),
		deadLetterPublisherOption(&cfg),
		frame.WithRegisterSubscriber("dlq-sink", cfg.MatchingDeadletterQueueURL, sink),
	)
	defer svc.Stop(ctx)
	go func() { _ = svc.Run(ctx, "") }()
	frametest.WaitPublisherReady(t, svc, eventsv1.SubjectMatchingDeadletter, 2*time.Second)
	frametest.WaitSubscriberReady(t, svc, "dlq-sink", 2*time.Second)

	err := (&queuePublisherAdapter{svc: svc}).Publish(ctx, eventsv1.SubjectMatchingDeadletter, []byte(`{"poison":true}`))
	if err != nil {
		t.Fatalf("dead-letter publish: %v", err)
	}
	select {
	case msg := <-sink.got:
		if string(msg) != `{"poison":true}` {
			t.Fatalf("dead-lettered payload = %q", msg)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("dead-lettered message never reached the DLQ")
	}
}
