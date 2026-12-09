// Package frametest contains helpers used only by tests that wire up
// a real *frame.Service. They keep test code out of the production
// binaries without forcing each test package to redeclare the same
// boilerplate.
package frametest

import (
	"context"
	"testing"
	"time"

	"github.com/pitabwire/frame/v3"
)

// frameInternalEventsQueue is the default queue name Frame registers
// internally when setting up the events bus (see frame/options_events.go
// setupEventsQueue). Tests that only use svc.EventsManager().Emit() and
// do not register explicit queue publishers still need to wait for this
// publisher to be ready before emitting.
const frameInternalEventsQueue = "frame.events.internal_._queue"

// WaitPublisherReady polls svc.QueueManager().GetPublisher(topic).Initiated()
// until it returns true. The check is needed because Frame's
// (*Service).Run() initializes registered publishers in a goroutine,
// and a plain time.Sleep() does not establish the Go-memory-model
// happens-before that publisher.Publish() needs when reading
// publisher.topic. The Initiated() call is backed by an atomic.Bool,
// so polling it provides the missing synchronization.
//
// If topic is not registered as a queue publisher, WaitPublisherReady
// falls back to waiting for the Frame-internal events queue (the
// transport used by EventsManager.Emit): both its publisher and its
// subscriber. Run opens publishers before subscribers, and a mem://
// topic drops a message published before any subscription exists, so
// the publisher alone does not make an Emit deliverable. This covers
// tests that emit via EventsManager without registering an explicit
// queue publisher.
//
// Call this in tests that:
//
//	go func() { _ = svc.Run(ctx, "") }()
//	frametest.WaitPublisherReady(t, svc, eventsv1.TopicXxx, 2*time.Second)
//	// … now safe to Emit / Publish without -race screaming.
func WaitPublisherReady(t *testing.T, svc *frame.Service, topic string, timeout time.Duration) {
	t.Helper()
	if timeout <= 0 {
		timeout = 2 * time.Second
	}
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		pub, err := svc.QueueManager().GetPublisher(topic)
		if err == nil && pub != nil && pub.Initiated() {
			return
		}
		// Fall back only when topic is not a registered queue publisher;
		// a registered one must itself be ready.
		if err != nil && topic != frameInternalEventsQueue && eventsQueueReady(svc) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("frametest: publisher %q not ready within %s", topic, timeout)
}

// eventsQueueReady reports whether the Frame-internal events queue can
// deliver an Emit: its publisher and its subscriber are both open.
func eventsQueueReady(svc *frame.Service) bool {
	pub, err := svc.QueueManager().GetPublisher(frameInternalEventsQueue)
	if err != nil || pub == nil || !pub.Initiated() {
		return false
	}
	sub, err := svc.QueueManager().GetSubscriber(frameInternalEventsQueue)
	return err == nil && sub != nil && sub.Initiated()
}

// WaitSubscriberReady polls svc.QueueManager().GetSubscriber(reference)
// until its subscription is open (Initiated). Frame's Run opens
// subscriptions in a goroutine, and an in-memory (mem://) topic drops a
// message published before any subscription exists ("message sent to
// topic with no subscribers"), so a test that publishes right after Run
// and expects its own subscriber to see the message must wait for it.
func WaitSubscriberReady(t *testing.T, svc *frame.Service, reference string, timeout time.Duration) {
	t.Helper()
	if timeout <= 0 {
		timeout = 2 * time.Second
	}
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if sub, err := svc.QueueManager().GetSubscriber(reference); err == nil && sub != nil && sub.Initiated() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("frametest: subscriber %q not ready within %s", reference, timeout)
}

// WaitPubSubReady waits, for each reference, for both its subscriber and
// its publisher. Use it after `go svc.Run(...)` in tests that publish to
// mem:// queues and read the messages back. Run registers subscribers
// during startup, after the publishers, so a subscriber missing from the
// QueueManager means "not registered yet", not "none": waiting only on
// subscribers already visible lets a publish beat the subscription, and
// mem:// drops that message.
func WaitPubSubReady(t *testing.T, svc *frame.Service, timeout time.Duration, refs ...string) {
	t.Helper()
	for _, ref := range refs {
		WaitSubscriberReady(t, svc, ref, timeout)
		WaitPublisherReady(t, svc, ref, timeout)
	}
}

// WaitUntil polls cond until it returns true or ctx ends. Events emitted
// through EventsManager reach their handler asynchronously, via the
// worker pool; under -race on a loaded CI runner that has been seen to
// take over 1.5s, so a test waiting for a handler bounds the wait by its
// own context, not a short fixed budget. The caller asserts afterwards.
func WaitUntil(ctx context.Context, cond func() bool) {
	for !cond() {
		select {
		case <-ctx.Done():
			return
		case <-time.After(10 * time.Millisecond):
		}
	}
}
