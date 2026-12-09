package v1

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pitabwire/frame/v3"
	"github.com/pitabwire/frame/v3/frametests"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/apps/matching/service/business/cvupload"
	eventsv1 "github.com/stawi-opportunities/opportunities/pkg/events/v1"
	"github.com/stawi-opportunities/opportunities/pkg/extraction"
	"github.com/stawi-opportunities/opportunities/pkg/frametest"
)

type fakeStructurer struct {
	calls       atomic.Int32
	fields      *extraction.CVFields
	alreadyDone bool
	published   bool
	err         error
	got         cvupload.StructureInput
	marked      atomic.Int32
}

func (f *fakeStructurer) MarkPublished(context.Context, string) error {
	f.marked.Add(1)
	return nil
}

func (f *fakeStructurer) StructureCV(_ context.Context, in cvupload.StructureInput) (*cvupload.StructureResult, error) {
	f.calls.Add(1)
	f.got = in
	if f.err != nil {
		return nil, f.err
	}
	return &cvupload.StructureResult{Fields: f.fields, AlreadyDone: f.alreadyDone, Published: f.published}, nil
}

type countingExtractor struct {
	calls atomic.Int32
}

func (c *countingExtractor) ExtractCV(context.Context, string) (*extraction.CVFields, error) {
	c.calls.Add(1)
	return &extraction.CVFields{Name: "Legacy"}, nil
}

// priorityScorer scores through a real Extractor so the test sees the
// priority the handler gives the scoring call.
type priorityScorer struct {
	ex *extraction.Extractor
}

func (p *priorityScorer) Score(ctx context.Context, _ string, _ *extraction.CVFields, _ string) *ScoreComponents {
	_, _ = p.ex.Complete(ctx, "score")
	return &ScoreComponents{Overall: 50}
}

func TestCVExtractHandler_SectionsQueuedUploadsThroughStructurer(t *testing.T) {
	cases := []struct {
		name          string
		jobID         string
		structurer    *fakeStructurer
		wantErr       bool
		wantPublished bool
		wantLegacy    bool
	}{
		{
			name: "queued upload is sectioned and merged", jobID: "job1",
			structurer:    &fakeStructurer{fields: &extraction.CVFields{Name: "Jane"}},
			wantPublished: true,
		},
		{
			name: "model rejection is acknowledged", jobID: "job2",
			structurer: &fakeStructurer{err: fmt.Errorf("%w: bad json", cvupload.ErrStructureRejected)},
		},
		{
			name: "inference outage is retried", jobID: "job3",
			structurer: &fakeStructurer{err: fmt.Errorf("chat: %w", extraction.ErrUnavailable)},
			wantErr:    true,
		},
		{
			name: "envelope without a job id uses the extractor", jobID: "",
			structurer:    &fakeStructurer{},
			wantPublished: true, wantLegacy: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			improveCol, embedCol := &queuePayloadCollector{}, &queuePayloadCollector{}
			improveURL, embedURL := "mem://improve-"+tc.jobID+"x", "mem://embed-"+tc.jobID+"x"
			ctx, svc := frame.NewServiceWithContext(ctx,
				frame.WithName("cv-extract-structure"),
				frametests.WithNoopDriver(),
				frame.WithRegisterPublisher(eventsv1.SubjectCVImprove, improveURL),
				frame.WithRegisterPublisher(eventsv1.SubjectCVEmbed, embedURL),
				frame.WithRegisterSubscriber(eventsv1.SubjectCVImprove, improveURL, improveCol),
				frame.WithRegisterSubscriber(eventsv1.SubjectCVEmbed, embedURL, embedCol),
			)
			defer svc.Stop(ctx)
			go func() { _ = svc.Run(ctx, "") }()
			// Publishers and subscribers both: a mem:// topic drops what is
			// published before its subscription opens.
			for _, subject := range []string{eventsv1.SubjectCVImprove, eventsv1.SubjectCVEmbed} {
				frametest.WaitPublisherReady(t, svc, subject, 2*time.Second)
				frametest.WaitSubscriberReady(t, svc, subject, 2*time.Second)
			}

			legacy := &countingExtractor{}
			h := NewCVExtractHandler(CVExtractDeps{
				Svc: svc, Structurer: tc.structurer, Extractor: legacy, Scorer: &fakeCVScorer{overall: 70},
			})
			raw, err := json.Marshal(eventsv1.NewEnvelope(eventsv1.TopicCVUploaded, eventsv1.CVUploadedV1{
				CandidateID: "cnd", CVVersion: 2, ExtractedText: "cv text", StructureJobID: tc.jobID,
			}))
			require.NoError(t, err)

			err = h.Handle(ctx, nil, raw)

			if tc.wantErr {
				require.Error(t, err)
				require.True(t, extraction.IsUnavailable(err))
			} else {
				require.NoError(t, err)
			}
			if tc.wantLegacy {
				require.EqualValues(t, 1, legacy.calls.Load())
				require.Zero(t, tc.structurer.calls.Load())
			} else {
				require.Zero(t, legacy.calls.Load(), "queued uploads are sectioned once, by the structurer")
				require.EqualValues(t, 1, tc.structurer.calls.Load())
				require.Equal(t, cvupload.StructureInput{JobID: tc.jobID, CandidateID: "cnd", Text: "cv text"}, tc.structurer.got)
			}
			if tc.wantPublished {
				require.Eventually(t, func() bool { return improveCol.Len() == 1 && embedCol.Len() == 1 },
					3*time.Second, 20*time.Millisecond)
				return
			}
			time.Sleep(100 * time.Millisecond)
			require.Zero(t, improveCol.Len()+embedCol.Len(), "nothing downstream without sectioned fields")
		})
	}
}

func TestCVExtractHandler_ScoresAtBackgroundPriority(t *testing.T) {
	var priority atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		priority.Store(fmt.Sprint(body["priority"]))
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"{}"}}]}`))
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ctx, svc := frame.NewServiceWithContext(ctx,
		frame.WithName("cv-extract-priority"),
		frametests.WithNoopDriver(),
		frame.WithRegisterPublisher(eventsv1.SubjectCVImprove, "mem://improve-prio"),
		frame.WithRegisterPublisher(eventsv1.SubjectCVEmbed, "mem://embed-prio"),
	)
	defer svc.Stop(ctx)
	go func() { _ = svc.Run(ctx, "") }()
	for _, subject := range []string{eventsv1.SubjectCVImprove, eventsv1.SubjectCVEmbed} {
		frametest.WaitPublisherReady(t, svc, subject, 2*time.Second)
	}
	scorer := &priorityScorer{ex: extraction.New(extraction.Config{BaseURL: srv.URL, Model: "m", HTTPClient: srv.Client(), ChatPriorityEnabled: true})}
	h := NewCVExtractHandler(CVExtractDeps{
		Svc: svc, Structurer: &fakeStructurer{fields: &extraction.CVFields{Name: "Jane"}}, Scorer: scorer,
	})
	raw, err := json.Marshal(eventsv1.NewEnvelope(eventsv1.TopicCVUploaded, eventsv1.CVUploadedV1{
		CandidateID: "cnd", ExtractedText: "cv text", StructureJobID: "job",
	}))
	require.NoError(t, err)

	require.NoError(t, h.Handle(ctx, nil, raw))

	require.Equal(t, fmt.Sprint(extraction.PriorityBackground), priority.Load())
}

type countingScorer struct{ calls atomic.Int32 }

func (c *countingScorer) Score(context.Context, string, *extraction.CVFields, string) *ScoreComponents {
	c.calls.Add(1)
	return &ScoreComponents{Overall: 1}
}

// A redelivery after the job finished and published re-sends only the
// embed, from the stored fields, without scoring or re-running improve.
func TestCVExtractHandler_RedeliveryAfterDoneSkipsScoreAndImprove(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	improveCol, embedCol := &queuePayloadCollector{}, &queuePayloadCollector{}
	ctx, svc := frame.NewServiceWithContext(ctx,
		frame.WithName("cv-extract-redelivery"),
		frametests.WithNoopDriver(),
		frame.WithRegisterPublisher(eventsv1.SubjectCVImprove, "mem://improve-redeliver"),
		frame.WithRegisterPublisher(eventsv1.SubjectCVEmbed, "mem://embed-redeliver"),
		frame.WithRegisterSubscriber(eventsv1.SubjectCVImprove, "mem://improve-redeliver", improveCol),
		frame.WithRegisterSubscriber(eventsv1.SubjectCVEmbed, "mem://embed-redeliver", embedCol),
	)
	defer svc.Stop(ctx)
	go func() { _ = svc.Run(ctx, "") }()
	frametest.WaitPubSubReady(t, svc, 2*time.Second, eventsv1.SubjectCVImprove, eventsv1.SubjectCVEmbed)
	scorer := &countingScorer{}
	h := NewCVExtractHandler(CVExtractDeps{
		Svc:        svc,
		Structurer: &fakeStructurer{fields: &extraction.CVFields{Name: "Stored", StrongSkills: []string{"Go"}}, alreadyDone: true, published: true},
		Scorer:     scorer,
	})
	raw, err := json.Marshal(eventsv1.NewEnvelope(eventsv1.TopicCVUploaded, eventsv1.CVUploadedV1{
		CandidateID: "cnd", ExtractedText: "cv text", StructureJobID: "job",
	}))
	require.NoError(t, err)

	require.NoError(t, h.Handle(ctx, nil, raw))

	require.Eventually(t, func() bool { return embedCol.Len() == 1 }, 3*time.Second, 20*time.Millisecond)
	time.Sleep(100 * time.Millisecond)
	require.Zero(t, improveCol.Len(), "improve already ran on the first delivery")
	require.Zero(t, scorer.calls.Load(), "no scoring on a redelivery")
	embedCol.mu.Lock()
	var out eventsv1.Envelope[eventsv1.CVExtractedV1]
	require.NoError(t, json.Unmarshal(embedCol.got[0], &out))
	embedCol.mu.Unlock()
	require.Equal(t, "Stored", out.Payload.Name)
	require.Equal(t, []string{"Go"}, out.Payload.StrongSkills)
}

// Done but never published (the improve publish failed): the redelivery
// runs the whole fan-out and then records it.
func TestCVExtractHandler_RedeliveryAfterUnpublishedDoneRepublishesImprove(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	improveCol, embedCol := &queuePayloadCollector{}, &queuePayloadCollector{}
	ctx, svc := frame.NewServiceWithContext(ctx,
		frame.WithName("cv-extract-unpublished"),
		frametests.WithNoopDriver(),
		frame.WithRegisterPublisher(eventsv1.SubjectCVImprove, "mem://improve-unpub"),
		frame.WithRegisterPublisher(eventsv1.SubjectCVEmbed, "mem://embed-unpub"),
		frame.WithRegisterSubscriber(eventsv1.SubjectCVImprove, "mem://improve-unpub", improveCol),
		frame.WithRegisterSubscriber(eventsv1.SubjectCVEmbed, "mem://embed-unpub", embedCol),
	)
	defer svc.Stop(ctx)
	go func() { _ = svc.Run(ctx, "") }()
	frametest.WaitPubSubReady(t, svc, 2*time.Second, eventsv1.SubjectCVImprove, eventsv1.SubjectCVEmbed)
	st := &fakeStructurer{fields: &extraction.CVFields{Name: "Stored"}, alreadyDone: true, published: false}
	scorer := &countingScorer{}
	h := NewCVExtractHandler(CVExtractDeps{Svc: svc, Structurer: st, Scorer: scorer})
	raw, err := json.Marshal(eventsv1.NewEnvelope(eventsv1.TopicCVUploaded, eventsv1.CVUploadedV1{
		CandidateID: "cnd", ExtractedText: "cv text", StructureJobID: "job",
	}))
	require.NoError(t, err)

	require.NoError(t, h.Handle(ctx, nil, raw))

	require.Eventually(t, func() bool { return improveCol.Len() == 1 && embedCol.Len() == 1 }, 3*time.Second, 20*time.Millisecond)
	require.EqualValues(t, 1, scorer.calls.Load())
	require.EqualValues(t, 1, st.marked.Load(), "the fan-out is recorded once it went out")
}
