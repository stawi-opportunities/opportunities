//go:build integration

package service

import (
	"bytes"
	"context"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/pitabwire/frame/v3"
	"github.com/pitabwire/frame/v3/frametests"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/apps/matching/service/business/cvupload"
	"github.com/stawi-opportunities/opportunities/pkg/archive"
	"github.com/stawi-opportunities/opportunities/pkg/candidatestore"
	eventsv1 "github.com/stawi-opportunities/opportunities/pkg/events/v1"
	"github.com/stawi-opportunities/opportunities/pkg/extraction"
	"github.com/stawi-opportunities/opportunities/pkg/frametest"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"

	eventv1 "github.com/stawi-opportunities/opportunities/apps/matching/service/events/v1"
	httpv1 "github.com/stawi-opportunities/opportunities/apps/matching/service/http/v1"
)

// --- fakes (local to the e2e test) ---

type fakeText struct{ text string }

func (f *fakeText) FromPDF(context.Context, []byte) (string, error)  { return f.text, nil }
func (f *fakeText) FromDOCX(context.Context, []byte) (string, error) { return f.text, nil }
func (f *fakeText) FromDOC(context.Context, []byte) (string, error)  { return f.text, nil }

type fakeExtractor struct{ fields *extraction.CVFields }

func (f *fakeExtractor) ExtractCV(_ context.Context, _ string) (*extraction.CVFields, error) {
	return f.fields, nil
}

type fakeScorer struct{}

func (f *fakeScorer) Score(_ context.Context, _ string, _ *extraction.CVFields, _ string) *eventv1.ScoreComponents {
	return &eventv1.ScoreComponents{ATS: 85, Keywords: 80, Impact: 78, RoleFit: 82, Clarity: 88, Overall: 82}
}

type fakeFixes struct{}

func (f *fakeFixes) Generate(_ context.Context, _ *eventsv1.CVExtractedV1) ([]eventv1.PriorityFix, error) {
	return []eventv1.PriorityFix{{FixID: "fix-1", Title: "Add metrics", AutoApplicable: true}}, nil
}

type fakeEmbedder struct{}

func (f *fakeEmbedder) Embed(_ context.Context, _ string) ([]float32, error) {
	return []float32{0.11, 0.22, 0.33}, nil
}

// --- generic event collector (still useful for the terminal events
// that cv-improve / cv-embed emit on the events bus). ---

type envCol[P any] struct {
	topic string
	mu    sync.Mutex
	got   []eventsv1.Envelope[P]
}

func (c *envCol[P]) Name() string                        { return c.topic }
func (c *envCol[P]) PayloadType() any                    { var raw json.RawMessage; return &raw }
func (c *envCol[P]) Validate(context.Context, any) error { return nil }
func (c *envCol[P]) Execute(_ context.Context, payload any) error {
	raw := payload.(*json.RawMessage)
	var env eventsv1.Envelope[P]
	if err := json.Unmarshal(*raw, &env); err != nil {
		return err
	}
	c.mu.Lock()
	c.got = append(c.got, env)
	c.mu.Unlock()
	return nil
}
func (c *envCol[P]) Len() int { c.mu.Lock(); defer c.mu.Unlock(); return len(c.got) }

// queueCol drains a dedicated durable queue (queue.SubscribeWorker) by
// capturing raw payloads. cv-embed publishes CandidateEmbeddingV1 here
// (not the events bus) per the async decision tree.
type queueCol struct {
	mu  sync.Mutex
	got [][]byte
}

func (c *queueCol) Handle(_ context.Context, _ map[string]string, payload []byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.got = append(c.got, append([]byte(nil), payload...))
	return nil
}
func (c *queueCol) Len() int { c.mu.Lock(); defer c.mu.Unlock(); return len(c.got) }

// --- test ---

// TestCandidatesE2EUploadToEmbedding drives the full upload → cv-extract
// → cv-improve / cv-embed pipeline through Frame's in-memory queue
// (mem://) so we exercise the production transport without NATS. The
// upload returns before AI sectioning; cv-extract sections the CV,
// merges it into the profile and finishes the job, then fans out to two
// queue subjects; cv-improve emits CVImprovedV1 onto the events bus and
// cv-embed emits CandidateEmbeddingV1.
func TestCandidatesE2EUploadToEmbedding(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	db := testhelpers.PostgresContainer(t, ctx)
	_, err := db.ExecContext(ctx, `INSERT INTO candidate_profiles (id) VALUES ('cnd_e2e')`)
	if err != nil {
		t.Fatalf("seed candidate: %v", err)
	}
	model := &fakeExtractor{fields: &extraction.CVFields{Name: "Jane", Bio: "backend engineer", CurrentTitle: "Backend Engineer"}}
	g, err := gorm.Open(postgres.New(postgres.Config{Conn: db}), &gorm.Config{})
	if err != nil {
		t.Fatalf("gorm: %v", err)
	}
	dbFn := func(ctx context.Context, _ bool) *gorm.DB { return g.WithContext(ctx) }
	cvs := &cvupload.Service{
		Archive:   archive.NewFakeArchive(),
		Text:      &fakeText{text: "resume plain text long enough to be usable"},
		Structure: model,
		DB:        db,
		Jobs:      candidatestore.NewCVJobRepository(dbFn),
	}

	const extractURL = "mem://e2e.cv.extract"
	const improveURL = "mem://e2e.cv.improve"
	const embedURL = "mem://e2e.cv.embed"
	// Dedicated candidate-embedding queue (cv-embed publishes here).
	const candEmbedName = eventsv1.TopicCandidateEmbedding
	const candEmbedURL = "mem://e2e.candidate.embedding"

	// Production handlers — constructed with svc (set after init).
	var extractH *eventv1.CVExtractHandler
	var improveH *eventv1.CVImproveHandler
	var embedH *eventv1.CVEmbedHandler
	// Production handler factories take *frame.Service so we wire up
	// in two stages: build the service with publishers + placeholder
	// subscribers (the handlers reference svc), then call Init for the
	// subscribers. Frame's option pipeline allows constructing handlers
	// that hold a back-pointer to svc as long as we register them
	// inside the same NewServiceWithContext call as svc itself.
	ctx, svc := frame.NewServiceWithContext(ctx,
		frame.WithName("candidates-e2e"),
		frametests.WithNoopDriver(),
		frame.WithRegisterPublisher(eventsv1.SubjectCVExtract, extractURL),
		frame.WithRegisterPublisher(eventsv1.SubjectCVImprove, improveURL),
		frame.WithRegisterPublisher(eventsv1.SubjectCVEmbed, embedURL),
		frame.WithRegisterPublisher(candEmbedName, candEmbedURL),
	)
	defer svc.Stop(ctx)

	cvs.Enqueue = func(ctx context.Context, env []byte) error {
		return svc.QueueManager().Publish(ctx, eventsv1.SubjectCVExtract, env)
	}
	extractH = eventv1.NewCVExtractHandler(eventv1.CVExtractDeps{
		Svc:        svc,
		Structurer: cvs,
		Extractor:  model,
		Scorer:     &fakeScorer{},
	})
	improveH = eventv1.NewCVImproveHandler(eventv1.CVImproveDeps{
		Svc: svc, Fixes: &fakeFixes{},
	})
	embedH = eventv1.NewCVEmbedHandler(eventv1.CVEmbedDeps{
		Svc: svc, Embedder: &fakeEmbedder{},
		CandidateEmbeddingQueueName: candEmbedName,
	})

	// cv-embed now publishes onto the dedicated candidate-embedding queue;
	// drain it with a queue.SubscribeWorker collector.
	embeddingCol := &queueCol{}

	// Register subscribers post-construction.
	svc.Init(ctx,
		frame.WithRegisterSubscriber(eventsv1.SubjectCVExtract, extractURL, extractH),
		frame.WithRegisterSubscriber(eventsv1.SubjectCVImprove, improveURL, improveH),
		frame.WithRegisterSubscriber(eventsv1.SubjectCVEmbed, embedURL, embedH),
		frame.WithRegisterSubscriber(candEmbedName, candEmbedURL, embeddingCol),
	)

	// Terminal-event collectors — cv-improve emits CVImprovedV1 and the
	// preferences flow emits PreferencesUpdatedV1; both stay on the events
	// bus (fast/internal). cv-embed instead publishes CandidateEmbeddingV1
	// onto a dedicated durable queue (drained by embeddingCol above) since
	// it feeds the slow gap-fill + rerank consumer.
	improvedCol := &envCol[eventsv1.CVImprovedV1]{topic: eventsv1.TopicCVImproved}
	prefsCol := &envCol[eventsv1.PreferencesUpdatedV1]{topic: eventsv1.TopicCandidatePreferencesUpdated}
	svc.EventsManager().Add(improvedCol)
	svc.EventsManager().Add(prefsCol)

	go func() { _ = svc.Run(ctx, "") }()
	frametest.WaitPublisherReady(t, svc, eventsv1.SubjectCVExtract, 2*time.Second)
	frametest.WaitPublisherReady(t, svc, eventsv1.SubjectCVImprove, 2*time.Second)
	frametest.WaitPublisherReady(t, svc, eventsv1.SubjectCVEmbed, 2*time.Second)
	frametest.WaitPublisherReady(t, svc, candEmbedName, 2*time.Second)
	for _, ref := range []string{eventsv1.SubjectCVExtract, eventsv1.SubjectCVImprove, eventsv1.SubjectCVEmbed, candEmbedName} {
		frametest.WaitSubscriberReady(t, svc, ref, 2*time.Second)
	}

	// --- POST /candidates/cv/upload ---
	uploadHandler := httpv1.UploadHandler(httpv1.UploadDeps{CV: cvs})
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("candidate_id", "cnd_e2e")
	fw, _ := mw.CreateFormFile("cv", "resume.pdf")
	_, _ = fw.Write([]byte("%PDF-1.4 fake"))
	_ = mw.Close()
	req := httptest.NewRequest(http.MethodPost, "/candidates/cv/upload", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec := httptest.NewRecorder()
	uploadHandler(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("upload status=%d body=%s", rec.Code, rec.Body.String())
	}

	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if improvedCol.Len() >= 1 && embeddingCol.Len() >= 1 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if improvedCol.Len() != 1 {
		t.Fatalf("improved=%d, want 1", improvedCol.Len())
	}
	if embeddingCol.Len() != 1 {
		t.Fatalf("embedding=%d, want 1", embeddingCol.Len())
	}
	job, err := cvs.Jobs.LatestReported(ctx, "cnd_e2e")
	if err != nil || job.Status != candidatestore.CVStructureDone {
		t.Fatalf("structure job=%+v err=%v, want done", job, err)
	}
	pf, _, err := candidatestore.GetProfileFields(ctx, db, "cnd_e2e")
	if err != nil || pf.CurrentTitle != "Backend Engineer" {
		t.Fatalf("profile fields=%+v err=%v, want the sectioned title merged", pf, err)
	}

	// --- POST /candidates/preferences ---
	prefsHandler := httpv1.PreferencesHandler(svc)
	jobBlob, _ := json.Marshal(map[string]any{
		"target_roles": []string{"backend-engineer"},
		"salary_min":   70000,
		"locations":    map[string]any{"remote_ok": true},
	})
	body := map[string]any{
		"candidate_id": "cnd_e2e",
		"opt_ins":      map[string]json.RawMessage{"job": jobBlob},
	}
	raw, _ := json.Marshal(body)
	req = httptest.NewRequest(http.MethodPost, "/candidates/preferences", bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	prefsHandler(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("prefs status=%d body=%s", rec.Code, rec.Body.String())
	}
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if prefsCol.Len() == 1 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if prefsCol.Len() != 1 {
		t.Fatalf("prefs=%d, want 1", prefsCol.Len())
	}

}
