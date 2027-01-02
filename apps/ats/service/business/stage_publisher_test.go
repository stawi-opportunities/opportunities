package business_test

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pitabwire/frame/v3"
	"github.com/pitabwire/frame/v3/frametests"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/apps/ats/service/business"
	eventsv1 "github.com/stawi-opportunities/opportunities/pkg/events/v1"
	"github.com/stawi-opportunities/opportunities/pkg/frametest"
)

type stageCollector struct {
	mu  sync.Mutex
	got [][]byte
}

func (c *stageCollector) Handle(_ context.Context, _ map[string]string, payload []byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.got = append(c.got, append([]byte(nil), payload...))
	return nil
}

func (c *stageCollector) Len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.got)
}

func TestFrameApplicationStagePublisher_PublishesEnvelopeUnderSubject(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	const subject = eventsv1.SubjectApplicationStageChanged
	const queueURL = "mem://ats-stage-publisher-test"
	require.Equal(t, "svc.opportunities.ats.application.stage_changed.v1", subject)

	col := &stageCollector{}
	ctx, svc := frame.NewServiceWithContext(ctx,
		frame.WithName("ats-stage-publisher-test"),
		frametests.WithNoopDriver(),
		frame.WithRegisterPublisher(subject, queueURL),
		frame.WithRegisterSubscriber(subject, queueURL, col),
	)
	defer svc.Stop(ctx)
	go func() { _ = svc.Run(ctx, "") }()
	frametest.WaitPublisherReady(t, svc, subject, 5*time.Second)
	frametest.WaitSubscriberReady(t, svc, subject, 5*time.Second)

	oc := time.Date(2027, 1, 2, 10, 0, 0, 0, time.UTC)
	body, err := json.Marshal(eventsv1.ApplicationStageChangedV1{
		EventID: "evt-1", TenantID: "t1", PartitionID: "p1",
		ApplicationID: "ats-app-1", ProfileID: "seeker-1", JobID: "job-1",
		FromStage: "screen", ToStage: "interview", Revision: 2, OccurredAt: oc,
	})
	require.NoError(t, err)

	p := business.FrameApplicationStagePublisher{Svc: svc}
	require.NoError(t, p.PublishApplicationStage(ctx, body))

	frametest.WaitUntil(ctx, func() bool { return col.Len() == 1 })
	require.Equal(t, 1, col.Len())

	col.mu.Lock()
	payload := col.got[0]
	col.mu.Unlock()
	var env eventsv1.Envelope[eventsv1.ApplicationStageChangedV1]
	require.NoError(t, json.Unmarshal(payload, &env))
	require.Equal(t, subject, env.EventType)
	require.NotEmpty(t, env.EventID)
	require.Equal(t, "evt-1", env.Payload.EventID)
	require.Equal(t, "ats-app-1", env.Payload.ApplicationID)
	require.Equal(t, "seeker-1", env.Payload.ProfileID)
	require.Equal(t, "interview", env.Payload.ToStage)
	require.Equal(t, int64(2), env.Payload.Revision)
	require.Equal(t, oc, env.Payload.OccurredAt)
	require.NotContains(t, string(payload), "note")
	require.NotContains(t, string(payload), "score")
}

func TestFrameApplicationStagePublisher_RejectsInvalidBodyAndUnconfiguredService(t *testing.T) {
	var zero business.FrameApplicationStagePublisher
	err := zero.PublishApplicationStage(context.Background(), []byte(`{}`))
	require.Error(t, err)
	require.Contains(t, err.Error(), "queue not configured")

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ctx, svc := frame.NewServiceWithContext(ctx,
		frame.WithName("ats-stage-publisher-invalid"),
		frametests.WithNoopDriver(),
	)
	defer svc.Stop(ctx)
	p := business.FrameApplicationStagePublisher{Svc: svc}
	err = p.PublishApplicationStage(context.Background(), []byte(`not-json`))
	require.Error(t, err)
	require.True(t, strings.Contains(err.Error(), "stage payload"))
}
