//go:build integration

package v1

import (
	"archive/zip"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/panjf2000/ants/v2"
	"github.com/pitabwire/frame/v3"
	"github.com/pitabwire/frame/v3/frametests"
	"github.com/pitabwire/frame/v3/workerpool"
	"github.com/pitabwire/util"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/apps/matching/service/business/cvupload"
	"github.com/stawi-opportunities/opportunities/pkg/archive"
	"github.com/stawi-opportunities/opportunities/pkg/candidatestore"
	eventsv1 "github.com/stawi-opportunities/opportunities/pkg/events/v1"
	"github.com/stawi-opportunities/opportunities/pkg/extraction"
	"github.com/stawi-opportunities/opportunities/pkg/frametest"
	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
	"github.com/stawi-opportunities/opportunities/pkg/placement"
	"github.com/stawi-opportunities/opportunities/pkg/profilecontacts"
	"github.com/stawi-opportunities/opportunities/pkg/repository"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

// envelopeCollector captures cv-extract envelopes.
type envelopeCollector struct {
	mu  sync.Mutex
	got []eventsv1.CVUploadedV1
}

func (c *envelopeCollector) Handle(_ context.Context, _ map[string]string, payload []byte) error {
	var env eventsv1.Envelope[eventsv1.CVUploadedV1]
	if err := json.Unmarshal(payload, &env); err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.got = append(c.got, env.Payload)
	return nil
}

func (c *envelopeCollector) forCandidate(id string) []eventsv1.CVUploadedV1 {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []eventsv1.CVUploadedV1
	for _, p := range c.got {
		if p.CandidateID == id {
			out = append(out, p)
		}
	}
	return out
}

// scriptedStructure is the model: it answers with fields or an error,
// counts calls and can hold each call until release is closed.
type scriptedStructure struct {
	calls   atomic.Int32
	fields  *extraction.CVFields
	err     error
	entered chan struct{}
	release chan struct{}
}

func (s *scriptedStructure) ExtractCV(ctx context.Context, _ string) (*extraction.CVFields, error) {
	s.calls.Add(1)
	if s.entered != nil {
		s.entered <- struct{}{}
	}
	if s.release != nil {
		select {
		case <-s.release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return s.fields, s.err
}

type recordingContacts struct{ calls atomic.Int32 }

func (r *recordingContacts) EnsureDetails(_ context.Context, details, known []string) ([]profilecontacts.Ref, error) {
	r.calls.Add(1)
	out := make([]profilecontacts.Ref, 0, len(details)+len(known))
	for _, id := range known {
		out = append(out, profilecontacts.Ref{ID: id})
	}
	for i, d := range details {
		out = append(out, profilecontacts.Ref{ID: fmt.Sprintf("ct_%d", i), Detail: d})
	}
	return out, nil
}

func (r *recordingContacts) Resolve(_ context.Context, ids []string) ([]profilecontacts.Ref, []string, error) {
	out := make([]profilecontacts.Ref, 0, len(ids))
	for _, id := range ids {
		out = append(out, profilecontacts.Ref{ID: id})
	}
	return out, nil, nil
}

type textOut struct{ text string }

func (t textOut) FromPDF(context.Context, []byte) (string, error)  { return t.text, nil }
func (t textOut) FromDOCX(context.Context, []byte) (string, error) { return t.text, nil }
func (t textOut) FromDOC(context.Context, []byte) (string, error)  { return t.text, nil }

const cvText = "Jane Doe\njane@example.com\n+256700111222\nSenior Go engineer building distributed systems for eight years."

type CVUploadAsyncSuite struct {
	suite.Suite
	ctx       context.Context
	cancel    context.CancelFunc
	db        *sql.DB
	dbFn      func(ctx context.Context, readOnly bool) *gorm.DB
	jobs      candidatestore.CVJobRepository
	drafts    *repository.CandidateRepository
	svc       *frame.Service
	collector *envelopeCollector
}

func TestCVUploadAsyncSuite(t *testing.T) {
	suite.Run(t, new(CVUploadAsyncSuite))
}

func (s *CVUploadAsyncSuite) SetupSuite() {
	s.ctx, s.cancel = context.WithCancel(context.Background())
	s.db = testhelpers.PostgresContainer(s.T(), s.ctx)
	g, err := gorm.Open(postgres.New(postgres.Config{Conn: s.db}), &gorm.Config{})
	s.Require().NoError(err)
	s.dbFn = func(ctx context.Context, _ bool) *gorm.DB { return g.WithContext(ctx) }
	s.jobs = candidatestore.NewCVJobRepository(s.dbFn)
	s.drafts = repository.NewCandidateRepository(s.dbFn)

	s.collector = &envelopeCollector{}
	const memURL = "mem://cv-upload-async"
	var ctx context.Context
	ctx, s.svc = frame.NewServiceWithContext(s.ctx,
		frame.WithName("cv-upload-async"),
		frametests.WithNoopDriver(),
		frame.WithRegisterPublisher(eventsv1.SubjectCVExtract, memURL),
		frame.WithRegisterSubscriber(eventsv1.SubjectCVExtract, memURL, s.collector),
	)
	s.ctx = ctx
	go func() { _ = s.svc.Run(s.ctx, "") }()
	frametest.WaitPublisherReady(s.T(), s.svc, eventsv1.SubjectCVExtract, 5*time.Second)
	frametest.WaitSubscriberReady(s.T(), s.svc, eventsv1.SubjectCVExtract, 5*time.Second)
}

func (s *CVUploadAsyncSuite) TearDownSuite() {
	s.svc.Stop(s.ctx)
	s.cancel()
}

// newCandidate inserts a candidate_profiles row and returns its id.
func (s *CVUploadAsyncSuite) newCandidate() string {
	id := util.IDString()
	_, err := s.db.ExecContext(s.ctx, `INSERT INTO candidate_profiles (id) VALUES ($1)`, id)
	s.Require().NoError(err)
	return id
}

func (s *CVUploadAsyncSuite) service(model cvupload.StructureExtractor) *cvupload.Service {
	return &cvupload.Service{
		Archive:   archive.NewFakeArchive(),
		Text:      textOut{text: cvText},
		Structure: model,
		DB:        s.db,
		Jobs:      s.jobs,
		Drafts:    CVDraftAdapter{Drafts: s.drafts},
		Contacts:  &recordingContacts{},
		Enqueue: func(ctx context.Context, env []byte) error {
			return s.svc.QueueManager().Publish(ctx, eventsv1.SubjectCVExtract, env)
		},
	}
}

func (s *CVUploadAsyncSuite) putCV(cvs *cvupload.Service, candidateID, filename string, body []byte) *httptest.ResponseRecorder {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, err := mw.CreateFormFile("file", filename)
	s.Require().NoError(err)
	_, err = fw.Write(body)
	s.Require().NoError(err)
	s.Require().NoError(mw.Close())
	req := httptest.NewRequest(http.MethodPut, "/me/cv", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("X-Candidate-ID", candidateID)
	rec := httptest.NewRecorder()
	httpmw.NewCandidateAuth(nil)(MeCVHandler(UploadDeps{CV: cvs})).ServeHTTP(rec, req)
	return rec
}

func (s *CVUploadAsyncSuite) getCV(cvs *cvupload.Service, candidateID string) map[string]any {
	req := httptest.NewRequest(http.MethodGet, "/me/cv", nil)
	req.Header.Set("X-Candidate-ID", candidateID)
	rec := httptest.NewRecorder()
	httpmw.NewCandidateAuth(nil)(MeCVGetHandler(UploadDeps{CV: cvs})).ServeHTTP(rec, req)
	s.Require().Equal(http.StatusOK, rec.Code, rec.Body.String())
	var out map[string]any
	s.Require().NoError(json.Unmarshal(rec.Body.Bytes(), &out))
	return out
}

func decodeBody(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var out map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out), rec.Body.String())
	return out
}

// upload PUTs a CV and returns the response and the envelope it queued.
func (s *CVUploadAsyncSuite) upload(cvs *cvupload.Service, candidateID string) (map[string]any, eventsv1.CVUploadedV1) {
	before := len(s.collector.forCandidate(candidateID))
	rec := s.putCV(cvs, candidateID, "resume.pdf", []byte("%PDF-1.4 fake"))
	s.Require().Equal(http.StatusAccepted, rec.Code, rec.Body.String())
	body := decodeBody(s.T(), rec)
	s.Require().Eventually(func() bool { return len(s.collector.forCandidate(candidateID)) > before },
		5*time.Second, 20*time.Millisecond, "upload must enqueue cv-extract")
	envs := s.collector.forCandidate(candidateID)
	return body, envs[len(envs)-1]
}

func structureIn(env eventsv1.CVUploadedV1) cvupload.StructureInput {
	return cvupload.StructureInput{JobID: env.StructureJobID, CandidateID: env.CandidateID, Text: env.ExtractedText}
}

func (s *CVUploadAsyncSuite) job(id string) *candidatestore.CVStructureJobRecord {
	j, err := s.jobs.Get(s.ctx, id)
	s.Require().NoError(err)
	return j
}

func (s *CVUploadAsyncSuite) TestUploadQueuesSectioningWithoutCallingTheModel() {
	model := &scriptedStructure{fields: &extraction.CVFields{Name: "Jane Doe"}}
	cvs := s.service(model)
	id := s.newCandidate()

	body, env := s.upload(cvs, id)

	s.Equal(candidatestore.CVStructureProcessing, body["structure_status"])
	s.Equal(false, body["fully_processed"])
	s.NotContains(body, "profile_fields", "the 202 must not carry pre-merge fields")
	s.Equal(cvText, body["extracted_text"], "chat flows need the text at once")
	s.Zero(model.calls.Load(), "the request must not wait on the model")
	s.Equal(env.StructureJobID, body["structure_job_id"])
	s.Equal(candidatestore.CVStructureProcessing, s.job(env.StructureJobID).Status)

	got := s.getCV(cvs, id)
	s.Equal(candidatestore.CVStructureProcessing, got["structure_status"])
	s.Equal(false, got["fully_processed"])
	s.NotContains(got, "profile_fields")
}

func (s *CVUploadAsyncSuite) TestStructureMergesProfileAndFinishesJob() {
	model := &scriptedStructure{fields: &extraction.CVFields{
		Name: "Jane Doe", CurrentTitle: "Senior Go Engineer", Email: "jane@example.com",
		StrongSkills: []string{"Go", "Postgres"},
	}}
	cvs := s.service(model)
	contacts := &recordingContacts{}
	cvs.Contacts = contacts
	id := s.newCandidate()
	_, env := s.upload(cvs, id)

	res, err := cvs.StructureCV(s.ctx, structureIn(env))

	s.Require().NoError(err)
	s.False(res.AlreadyDone)
	s.Equal("Jane Doe", res.Fields.Name)
	s.EqualValues(1, contacts.calls.Load())
	job := s.job(env.StructureJobID)
	s.Equal(candidatestore.CVStructureDone, job.Status)
	s.Equal(1, job.Attempts)
	s.NotNil(job.StartedAt)
	s.NotEmpty(job.FilledFields)

	got := s.getCV(cvs, id)
	s.Equal(candidatestore.CVStructureDone, got["structure_status"])
	s.Equal(true, got["fully_processed"])
	pf, ok := got["profile_fields"].(map[string]any)
	s.Require().True(ok, "done reports the merged profile fields: %v", got)
	s.Equal("Senior Go Engineer", pf["current_title"])
}

func (s *CVUploadAsyncSuite) TestOutageReleasesTheJobForAnImmediateRetry() {
	model := &scriptedStructure{err: fmt.Errorf("chat: request: %w", extraction.ErrUnavailable)}
	cvs := s.service(model)
	id := s.newCandidate()
	_, env := s.upload(cvs, id)

	_, err := cvs.StructureCV(s.ctx, structureIn(env))

	s.Require().Error(err)
	s.False(errors.Is(err, cvupload.ErrStructureRejected), "an outage must be retried, not failed")
	s.Equal(candidatestore.CVStructureProcessing, s.job(env.StructureJobID).Status)

	// The redelivery claims it straight away.
	model.err, model.fields = nil, &extraction.CVFields{Name: "Jane"}
	_, err = cvs.StructureCV(s.ctx, structureIn(env))
	s.Require().NoError(err)
	s.Equal(2, s.job(env.StructureJobID).Attempts)
}

func (s *CVUploadAsyncSuite) TestModelRejectionFailsJobAndRedeliveryIsAcked() {
	model := &scriptedStructure{err: errors.New("cv: model output is not a JSON object")}
	cvs := s.service(model)
	id := s.newCandidate()
	_, env := s.upload(cvs, id)

	_, err := cvs.StructureCV(s.ctx, structureIn(env))

	s.Require().ErrorIs(err, cvupload.ErrStructureRejected)
	got := s.getCV(cvs, id)
	s.Equal(candidatestore.CVStructureFailed, got["structure_status"])
	s.Equal("structure_failed", got["structure_error"])

	model.err, model.fields = nil, &extraction.CVFields{Name: "Jane"}
	_, err = cvs.StructureCV(s.ctx, structureIn(env))
	s.Require().ErrorIs(err, cvupload.ErrStructureRejected)
	s.EqualValues(1, model.calls.Load())
}

func (s *CVUploadAsyncSuite) TestMissingCandidateRowFailsJob() {
	cvs := s.service(&scriptedStructure{fields: &extraction.CVFields{Name: "Ghost"}})
	id := util.IDString()
	jobID, err := s.jobs.Reserve(s.ctx, id, 0, time.Time{})
	s.Require().NoError(err)

	_, err = cvs.StructureCV(s.ctx, cvupload.StructureInput{JobID: jobID, CandidateID: id, Text: cvText})

	s.Require().ErrorIs(err, cvupload.ErrStructureRejected)
	s.Equal("profile_missing", s.job(jobID).ErrorCode)
}

func (s *CVUploadAsyncSuite) TestRedeliveryAfterDoneSkipsTheModel() {
	model := &scriptedStructure{fields: &extraction.CVFields{Name: "Jane Doe", CurrentTitle: "SRE", StrongSkills: []string{"Go"}}}
	cvs := s.service(model)
	id := s.newCandidate()
	_, env := s.upload(cvs, id)
	_, err := cvs.StructureCV(s.ctx, structureIn(env))
	s.Require().NoError(err)

	res, err := cvs.StructureCV(s.ctx, structureIn(env))

	s.Require().NoError(err)
	s.True(res.AlreadyDone)
	s.EqualValues(1, model.calls.Load(), "a redelivered message must not repeat the GPU work")
	s.Equal("SRE", res.Fields.CurrentTitle, "downstream stages get the stored fields")
	s.Contains(res.Fields.StrongSkills, "Go")
}

// A GPU backlog longer than any old fixed deadline must not fail a job
// still waiting in the queue.
func (s *CVUploadAsyncSuite) TestQueuedBacklogIsNotReaped() {
	cvs := s.service(&scriptedStructure{fields: &extraction.CVFields{Name: "Late"}})
	id := s.newCandidate()
	_, env := s.upload(cvs, id)

	cvupload.ReapOnce(s.ctx, s.jobs, time.Now().Add(2*time.Hour))
	s.Equal(candidatestore.CVStructureProcessing, s.job(env.StructureJobID).Status, "queued jobs are the queue's")

	_, err := cvs.StructureCV(s.ctx, structureIn(env))
	s.Require().NoError(err)
	s.Equal(candidatestore.CVStructureDone, s.job(env.StructureJobID).Status)
}

func (s *CVUploadAsyncSuite) TestNeverClaimedJobFailsAfterTheBackstop() {
	cvs := s.service(&scriptedStructure{})
	id := s.newCandidate()
	_, env := s.upload(cvs, id)

	cvupload.ReapOnce(s.ctx, s.jobs, time.Now().Add(cvupload.QueuedBackstop+time.Minute))

	job := s.job(env.StructureJobID)
	s.Equal(candidatestore.CVStructureFailed, job.Status)
	s.Equal(candidatestore.CVJobTimeout, job.ErrorCode)
}

// The reaper and a live consumer: a fresh heartbeat protects the job; a
// stale one lets the reaper fail it, and the consumer's late success
// overwrites the timeout.
func (s *CVUploadAsyncSuite) TestReapRacingALiveConsumer() {
	model := &scriptedStructure{
		fields:  &extraction.CVFields{Name: "Jane", CurrentTitle: "Engineer"},
		entered: make(chan struct{}, 1),
		release: make(chan struct{}),
	}
	cvs := s.service(model)
	id := s.newCandidate()
	_, env := s.upload(cvs, id)

	done := make(chan error, 1)
	go func() {
		_, err := cvs.StructureCV(s.ctx, structureIn(env))
		done <- err
	}()
	<-model.entered // the consumer holds the claim and is on the GPU
	s.Equal(candidatestore.CVStructureRunning, s.job(env.StructureJobID).Status)

	cvupload.ReapOnce(s.ctx, s.jobs, time.Now())
	s.Equal(candidatestore.CVStructureRunning, s.job(env.StructureJobID).Status, "a fresh heartbeat is not reaped")

	// From the reaper's view the heartbeat is now stale.
	cvupload.ReapOnce(s.ctx, s.jobs, time.Now().Add(cvupload.HeartbeatStaleAfter+time.Minute))
	s.Equal(candidatestore.CVJobTimeout, s.job(env.StructureJobID).ErrorCode)

	close(model.release)
	s.Require().NoError(<-done)
	job := s.job(env.StructureJobID)
	s.Equal(candidatestore.CVStructureDone, job.Status, "a late success overwrites timeout")
	s.Empty(job.ErrorCode)
}

func (s *CVUploadAsyncSuite) TestRedeliveryWhileAnotherConsumerRunsIsRetried() {
	model := &scriptedStructure{
		fields:  &extraction.CVFields{Name: "Jane"},
		entered: make(chan struct{}, 2),
		release: make(chan struct{}),
	}
	cvs := s.service(model)
	id := s.newCandidate()
	_, env := s.upload(cvs, id)
	done := make(chan error, 1)
	go func() {
		_, err := cvs.StructureCV(s.ctx, structureIn(env))
		done <- err
	}()
	<-model.entered

	_, err := cvs.StructureCV(s.ctx, structureIn(env))

	s.Require().ErrorIs(err, cvupload.ErrStructureInProgress)
	close(model.release)
	s.Require().NoError(<-done)
	s.EqualValues(1, model.calls.Load())
}

// Only the latest upload writes the profile.
func (s *CVUploadAsyncSuite) TestSupersededJobDoesNotMerge() {
	model := &scriptedStructure{fields: &extraction.CVFields{Name: "Old", CurrentTitle: "Old Title"}}
	cvs := s.service(model)
	id := s.newCandidate()
	_, first := s.upload(cvs, id)
	s.upload(cvs, id)

	_, err := cvs.StructureCV(s.ctx, structureIn(first))

	s.Require().ErrorIs(err, cvupload.ErrStructureRejected)
	s.Equal("superseded", s.job(first.StructureJobID).ErrorCode)
	s.Zero(model.calls.Load(), "a superseded job does no GPU work")
	pf, _, err := candidatestore.GetProfileFields(s.ctx, s.db, id)
	s.Require().NoError(err)
	s.Empty(pf.CurrentTitle)
}

// A later upload that never reaches the queue does not hide the earlier
// good result.
func (s *CVUploadAsyncSuite) TestFailedLaterUploadDoesNotHideAnEarlierResult() {
	cvs := s.service(&scriptedStructure{fields: &extraction.CVFields{Name: "Jane", CurrentTitle: "SRE"}})
	id := s.newCandidate()
	_, env := s.upload(cvs, id)
	_, err := cvs.StructureCV(s.ctx, structureIn(env))
	s.Require().NoError(err)

	// Unreadable file: rejected before a job exists.
	bad := s.service(&scriptedStructure{})
	bad.Text = textOut{text: "  "}
	s.Equal(http.StatusUnprocessableEntity, s.putCV(bad, id, "resume.pdf", []byte("x")).Code)
	// Queue down: the job fails as enqueue_failed.
	down := s.service(&scriptedStructure{})
	down.Enqueue = func(context.Context, []byte) error { return errors.New("nats down") }
	s.Equal(http.StatusServiceUnavailable, s.putCV(down, id, "resume.pdf", []byte("x")).Code)

	got := s.getCV(cvs, id)
	s.Equal(candidatestore.CVStructureDone, got["structure_status"])
	s.Equal(env.StructureJobID, got["structure_job_id"])
}

func (s *CVUploadAsyncSuite) TestUploadRateLimitPerCandidate() {
	cvs := s.service(&scriptedStructure{})
	cvs.RateLimit, cvs.RateWindow = 2, 10*time.Minute
	id, other := s.newCandidate(), s.newCandidate()

	s.upload(cvs, id)
	s.upload(cvs, id)
	rec := s.putCV(cvs, id, "resume.pdf", []byte("%PDF-1.4 fake"))

	s.Equal(http.StatusTooManyRequests, rec.Code, rec.Body.String())
	s.Equal("600", rec.Header().Get("Retry-After"))
	body := decodeBody(s.T(), rec)
	s.Equal("rate_limited", body["title"])
	s.EqualValues(600, body["retry_after_seconds"])
	s.Len(s.collector.forCandidate(id), 2, "a limited upload queues nothing")
	s.upload(cvs, other)
	cvs.Now = func() time.Time { return time.Now().Add(11 * time.Minute) }
	s.upload(cvs, id)
}

func (s *CVUploadAsyncSuite) TestLegacyUploadErrorsAreJSON() {
	cvs := s.service(&scriptedStructure{})
	cvs.RateLimit = 1
	id := s.newCandidate()
	s.upload(cvs, id)

	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	s.Require().NoError(mw.WriteField("candidate_id", id))
	fw, err := mw.CreateFormFile("cv", "resume.pdf")
	s.Require().NoError(err)
	_, _ = fw.Write([]byte("%PDF-1.4"))
	s.Require().NoError(mw.Close())
	req := httptest.NewRequest(http.MethodPost, "/candidates/cv/upload", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec := httptest.NewRecorder()
	UploadHandler(UploadDeps{CV: cvs})(rec, req)

	s.Equal(http.StatusTooManyRequests, rec.Code)
	s.Equal("application/json", rec.Header().Get("Content-Type"))
	s.Equal("rate_limited", decodeBody(s.T(), rec)["code"])
}

// N parallel uploads at the limit must not all pass the count.
func (s *CVUploadAsyncSuite) TestConcurrentUploadsCannotExceedTheLimit() {
	cvs := s.service(&scriptedStructure{})
	cvs.RateLimit = 3
	id := s.newCandidate()
	const parallel = 12
	codes := make(chan int, parallel)
	var wg sync.WaitGroup
	for range parallel {
		wg.Add(1)
		go func() {
			defer wg.Done()
			codes <- s.putCV(cvs, id, "resume.pdf", []byte("%PDF-1.4 fake")).Code
		}()
	}
	wg.Wait()
	close(codes)

	counts := map[int]int{}
	for c := range codes {
		counts[c]++
	}
	s.Equal(3, counts[http.StatusAccepted], "exactly the limit is accepted: %v", counts)
	s.Equal(parallel-3, counts[http.StatusTooManyRequests], "%v", counts)
}

// Uploads that fail validation or never reach the queue do not use up an
// upload.
func (s *CVUploadAsyncSuite) TestFailuresBeforeTheQueueDoNotCount() {
	id := s.newCandidate()
	bad := s.service(&scriptedStructure{})
	bad.RateLimit = 1
	bad.Text = textOut{text: " "}
	for range 3 {
		s.Equal(http.StatusUnprocessableEntity, s.putCV(bad, id, "resume.pdf", []byte("x")).Code)
	}
	down := s.service(&scriptedStructure{})
	down.RateLimit = 1
	down.Enqueue = func(context.Context, []byte) error { return errors.New("nats down") }
	for range 3 {
		s.Equal(http.StatusServiceUnavailable, s.putCV(down, id, "resume.pdf", []byte("x")).Code)
	}

	ok := s.service(&scriptedStructure{})
	ok.RateLimit = 1
	s.upload(ok, id)
	s.Equal(http.StatusTooManyRequests, s.putCV(ok, id, "resume.pdf", []byte("x")).Code)
}

func (s *CVUploadAsyncSuite) TestDOCXBombIsRejectedWith413() {
	model := &scriptedStructure{fields: &extraction.CVFields{Name: "x"}}
	cvs := s.service(model)
	cvs.Text = realTextExtractor{}
	id := s.newCandidate()

	rec := s.putCV(cvs, id, "resume.docx", docxBomb(s.T(), 256<<20))

	s.Equal(http.StatusRequestEntityTooLarge, rec.Code, rec.Body.String())
	s.Equal("document_too_large", decodeBody(s.T(), rec)["title"])
	s.Zero(model.calls.Load())
	s.Empty(s.collector.forCandidate(id), "a rejected document queues nothing")
}

func (s *CVUploadAsyncSuite) TestWordDOCUploadIsRead() {
	model := &scriptedStructure{fields: &extraction.CVFields{Name: "Grace Achieng"}}
	cvs := s.service(model)
	cvs.Text = realTextExtractor{}
	id := s.newCandidate()
	doc, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "..", "pkg", "extraction", "testdata", "cv_ascii.doc"))
	s.Require().NoError(err)

	rec := s.putCV(cvs, id, "Grace CV.DOC", doc)

	s.Equal(http.StatusAccepted, rec.Code, rec.Body.String())
	text, _ := decodeBody(s.T(), rec)["extracted_text"].(string)
	s.Contains(text, "Grace Achieng")
	s.Contains(text, "Head cook, Lakeside Hotel")
	s.Require().Eventually(func() bool { return len(s.collector.forCandidate(id)) == 1 },
		10*time.Second, 20*time.Millisecond, "the readable .doc is queued for sectioning")
}

func (s *CVUploadAsyncSuite) TestUnsupportedWordFileGetsItsOwnCode() {
	model := &scriptedStructure{fields: &extraction.CVFields{Name: "x"}}
	cvs := s.service(model)
	cvs.Text = failingText{err: fmt.Errorf("wrapped: %w", extraction.ErrCVDocumentUnsupported)}
	id := s.newCandidate()

	rec := s.putCV(cvs, id, "old.doc", []byte("x"))

	s.Equal(http.StatusUnprocessableEntity, rec.Code, rec.Body.String())
	s.Equal("unsupported_document", decodeBody(s.T(), rec)["title"])
	s.Empty(s.collector.forCandidate(id))
}

type failingText struct{ err error }

func (f failingText) FromPDF(context.Context, []byte) (string, error)  { return "", f.err }
func (f failingText) FromDOCX(context.Context, []byte) (string, error) { return "", f.err }
func (f failingText) FromDOC(context.Context, []byte) (string, error)  { return "", f.err }

// A chat turn saved while the model runs survives the consumer's draft
// update (compare-and-set on the real draft row).
func (s *CVUploadAsyncSuite) TestChatTurnSavedDuringSectioningSurvives() {
	model := &scriptedStructure{
		fields:  &extraction.CVFields{Name: "Jane", CurrentTitle: "Platform Engineer"},
		entered: make(chan struct{}, 1),
		release: make(chan struct{}),
	}
	cvs := s.service(model)
	id := s.newCandidate()
	s.Require().NoError(s.drafts.SetOnboardingDraft(s.ctx, id,
		[]byte(`{"step":1,"fields":{},"messages":[{"role":"user","content":"hi"}]}`)))
	_, env := s.upload(cvs, id)

	done := make(chan error, 1)
	go func() {
		_, err := cvs.StructureCV(s.ctx, structureIn(env))
		done <- err
	}()
	<-model.entered
	// The candidate chats while the GPU works: the chat handler rewrites
	// the draft with a new turn.
	raw, err := s.drafts.GetOnboardingDraft(s.ctx, id)
	s.Require().NoError(err)
	var env1 onboardingEnvelope
	s.Require().NoError(json.Unmarshal(raw, &env1))
	env1.Messages = append(env1.Messages, onboardingChatMessage{Role: "user", Content: "I want remote roles"})
	next, err := json.Marshal(env1)
	s.Require().NoError(err)
	s.Require().NoError(s.drafts.SetOnboardingDraft(s.ctx, id, next))
	close(model.release)
	s.Require().NoError(<-done)

	raw, err = s.drafts.GetOnboardingDraft(s.ctx, id)
	s.Require().NoError(err)
	var got onboardingEnvelope
	s.Require().NoError(json.Unmarshal(raw, &got))
	s.Require().Len(got.Messages, 2, "the chat turn saved during sectioning must survive")
	s.Equal("I want remote roles", got.Messages[1].Content)
	s.Contains(string(got.Fields), "Platform Engineer", "the CV's title fills the empty target")
	s.Contains(string(got.Fields), "Senior Go engineer", "the upload's CV text stays")
}

// The draft merge itself retries when a write lands between its read and
// its compare-and-set.
func (s *CVUploadAsyncSuite) TestDraftMergeRetriesOnAConcurrentWrite() {
	id := s.newCandidate()
	s.Require().NoError(s.drafts.SetOnboardingDraft(s.ctx, id, []byte(`{"step":1,"fields":{},"messages":[{"role":"user","content":"a"}]}`)))
	racer := &racingDraftStore{CandidateRepository: s.drafts, onFirstRead: func() {
		_ = s.drafts.SetOnboardingDraft(s.ctx, id,
			[]byte(`{"step":1,"fields":{},"messages":[{"role":"user","content":"a"},{"role":"user","content":"b"}]}`))
	}}

	err := CVDraftAdapter{Drafts: racer}.MergeCV(s.ctx, id, cvupload.DraftMerge{TargetJobTitle: "SRE"})

	s.Require().NoError(err)
	raw, err := s.drafts.GetOnboardingDraft(s.ctx, id)
	s.Require().NoError(err)
	var got onboardingEnvelope
	s.Require().NoError(json.Unmarshal(raw, &got))
	s.Len(got.Messages, 2, "the concurrent write is kept")
	s.Contains(string(got.Fields), "SRE")
	s.GreaterOrEqual(racer.reads.Load(), int32(2), "the merge re-read after losing the race")
}

type racingDraftStore struct {
	*repository.CandidateRepository
	reads       atomic.Int32
	onFirstRead func()
}

func (r *racingDraftStore) GetOnboardingDraftPrimary(ctx context.Context, id string) ([]byte, error) {
	raw, err := r.CandidateRepository.GetOnboardingDraftPrimary(ctx, id)
	if r.reads.Add(1) == 1 && r.onFirstRead != nil {
		r.onFirstRead()
	}
	return raw, err
}

func (s *CVUploadAsyncSuite) TestDraftLeftAloneWhenTheCVHasNothingToAdd() {
	cvs := s.service(&scriptedStructure{fields: &extraction.CVFields{Name: "Jane", CurrentTitle: "Platform Engineer"}})
	id := s.newCandidate()
	s.Require().NoError(s.drafts.SetOnboardingDraft(s.ctx, id,
		[]byte(`{"step":1,"fields":{"target_job_title":"Chosen","experience_level":"senior"}}`)))
	_, env := s.upload(cvs, id)
	before, err := s.drafts.GetOnboardingDraft(s.ctx, id)
	s.Require().NoError(err)

	_, err = cvs.StructureCV(s.ctx, structureIn(env))

	s.Require().NoError(err)
	after, err := s.drafts.GetOnboardingDraft(s.ctx, id)
	s.Require().NoError(err)
	s.JSONEq(string(before), string(after), "no write when the hub fills nothing the draft lacks")
}

// The sectioning call runs at interactive priority even when the process
// default is background.
func (s *CVUploadAsyncSuite) TestStructureSendsInteractivePriority() {
	var mu sync.Mutex
	var bodies []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var b map[string]any
		_ = json.Unmarshal(raw, &b)
		mu.Lock()
		bodies = append(bodies, b)
		mu.Unlock()
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"{\"name\":\"Jane Doe\"}"}}]}`))
	}))
	defer srv.Close()
	ex := extraction.New(extraction.Config{
		BaseURL: srv.URL, Model: "m", HTTPClient: srv.Client(),
		ChatPriority: extraction.PriorityBackground, ChatPriorityEnabled: true,
	})
	cvs := s.service(ex)
	id := s.newCandidate()
	_, env := s.upload(cvs, id)

	_, err := cvs.StructureCV(s.ctx, structureIn(env))

	s.Require().NoError(err)
	mu.Lock()
	defer mu.Unlock()
	s.Require().Len(bodies, 1)
	s.NotContains(bodies[0], "priority", "interactive priority 0 is vLLM's default and is omitted")
}

func (s *CVUploadAsyncSuite) TestPurgeDeletesOldFinishedJobs() {
	cvs := s.service(&scriptedStructure{fields: &extraction.CVFields{Name: "Jane"}})
	id := s.newCandidate()
	_, env := s.upload(cvs, id)
	_, err := cvs.StructureCV(s.ctx, structureIn(env))
	s.Require().NoError(err)

	cvupload.ReapOnce(s.ctx, s.jobs, time.Now().Add(cvupload.JobRetention+time.Hour))

	_, err = s.jobs.Get(s.ctx, env.StructureJobID)
	s.Require().ErrorIs(err, candidatestore.ErrCVStructureJobNotFound)
	var attempts int
	s.Require().NoError(s.db.QueryRowContext(s.ctx,
		`SELECT count(*) FROM cv_upload_attempts WHERE candidate_id = $1`, id).Scan(&attempts))
	s.Zero(attempts, "old upload attempts are purged too")
}

// busyPool refuses jobs with Frame's pool-overload error, as the
// non-blocking pool does when queue consumers have filled it, until
// acceptAfter submits (0: never), then runs them.
type busyPool struct {
	submits     atomic.Int32
	acceptAfter int32
}

func (p *busyPool) Submit(_ context.Context, task func()) error {
	n := p.submits.Add(1)
	if p.acceptAfter == 0 || n <= p.acceptAfter {
		return fmt.Errorf("submit: %w", ants.ErrPoolOverload)
	}
	go task()
	return nil
}
func (p *busyPool) Shutdown() {}

type busyPoolManager struct{ pool *busyPool }

func (m busyPoolManager) GetPool() (workerpool.WorkerPool, error) { return m.pool, nil }
func (m busyPoolManager) StopError(context.Context, error)        {}
func (m busyPoolManager) Shutdown(context.Context) error          { return nil }

// Short pool pressure is waited out, not answered with a nack that would
// spend a delivery attempt.
func (s *CVUploadAsyncSuite) TestBusyWorkerPoolIsWaitedOut() {
	model := &scriptedStructure{fields: &extraction.CVFields{Name: "Jane"}}
	cvs := s.service(model)
	pool := &busyPool{acceptAfter: 5}
	cvs.Workers = busyPoolManager{pool: pool}
	id := s.newCandidate()
	_, env := s.upload(cvs, id)

	_, err := cvs.StructureCV(s.ctx, structureIn(env))

	s.Require().NoError(err)
	s.EqualValues(6, pool.submits.Load())
	s.Equal(candidatestore.CVStructureDone, s.job(env.StructureJobID).Status)
}

// Without a heartbeat the reaper would fail a live job: a pool that stays
// full past the wait makes the consumer hand the job back and retry
// instead of running unwatched.
func (s *CVUploadAsyncSuite) TestFullWorkerPoolReleasesTheJobForRetry() {
	model := &scriptedStructure{fields: &extraction.CVFields{Name: "Jane"}}
	cvs := s.service(model)
	pool := &busyPool{}
	cvs.Workers = busyPoolManager{pool: pool}
	cvs.HeartbeatSubmitWait = 200 * time.Millisecond
	id := s.newCandidate()
	_, env := s.upload(cvs, id)

	_, err := cvs.StructureCV(s.ctx, structureIn(env))

	s.Require().ErrorIs(err, cvupload.ErrHeartbeatUnavailable)
	s.False(errors.Is(err, cvupload.ErrStructureRejected))
	s.Zero(model.calls.Load(), "no GPU work without a heartbeat")
	s.Greater(pool.submits.Load(), int32(1), "the submit is retried")
	s.Equal(candidatestore.CVStructureProcessing, s.job(env.StructureJobID).Status, "released for redelivery")
}

// A job whose MarkQueued never landed is still reported once it is older
// than the grace period, so the client's poll does not stall on an older
// job.
func (s *CVUploadAsyncSuite) TestOldReservedJobIsReportedAsProcessing() {
	cvs := s.service(&scriptedStructure{})
	id := s.newCandidate()
	jobID, err := s.jobs.Reserve(s.ctx, id, 0, time.Time{})
	s.Require().NoError(err)
	s.NotContains(s.getCV(cvs, id), "structure_status", "a fresh reservation is not reported yet")

	_, err = s.db.ExecContext(s.ctx, `UPDATE cv_structure_jobs SET created_at = now() - interval '1 minute' WHERE id = $1`, jobID)
	s.Require().NoError(err)
	got := s.getCV(cvs, id)

	s.Equal(candidatestore.CVStructureProcessing, got["structure_status"])
	s.Equal(jobID, got["structure_job_id"])
}

// The first chat turn can land between the CV merge's read of an empty
// draft and its write; it must survive.
func (s *CVUploadAsyncSuite) TestDraftMergeKeepsAFirstChatTurnRacingIt() {
	id := s.newCandidate() // row exists, no draft yet
	racer := &racingDraftStore{CandidateRepository: s.drafts, onFirstRead: func() {
		_ = s.drafts.SetOnboardingDraft(s.ctx, id,
			[]byte(`{"step":1,"fields":{},"messages":[{"role":"user","content":"first message"}]}`))
	}}

	err := CVDraftAdapter{Drafts: racer}.MergeCV(s.ctx, id, cvupload.DraftMerge{Text: cvText, SetText: true})

	s.Require().NoError(err)
	raw, err := s.drafts.GetOnboardingDraft(s.ctx, id)
	s.Require().NoError(err)
	var got onboardingEnvelope
	s.Require().NoError(json.Unmarshal(raw, &got))
	s.Require().Len(got.Messages, 1, "the first chat turn must survive the CV merge")
	s.Contains(string(got.Fields), "Senior Go engineer")
}

// With no candidate row at all the merge creates one and still writes
// only through compare-and-set.
func (s *CVUploadAsyncSuite) TestDraftMergeCreatesAMissingRow() {
	profileID := util.IDString()

	err := CVDraftAdapter{Drafts: s.drafts}.MergeCV(s.ctx, profileID, cvupload.DraftMerge{TargetJobTitle: "SRE"})

	s.Require().NoError(err)
	raw, err := s.drafts.GetOnboardingDraft(s.ctx, profileID)
	s.Require().NoError(err)
	s.Contains(string(raw), "SRE")
}

// Unreadable or hostile files never get a job, but every attempt counts
// against the looser attempt limit before any parsing.
func (s *CVUploadAsyncSuite) TestAttemptLimitCountsFilesThatNeverParse() {
	parsed := &countingText{}
	bad := s.service(&scriptedStructure{})
	bad.Text = parsed
	bad.AttemptLimit = 3
	id := s.newCandidate()
	for range 3 {
		s.Equal(http.StatusUnprocessableEntity, s.putCV(bad, id, "resume.pdf", []byte("x")).Code)
	}

	rec := s.putCV(bad, id, "resume.pdf", []byte("x"))

	s.Equal(http.StatusTooManyRequests, rec.Code, rec.Body.String())
	s.EqualValues(3, parsed.calls.Load(), "a limited attempt is never parsed")
}

type countingText struct{ calls atomic.Int32 }

func (c *countingText) FromPDF(context.Context, []byte) (string, error) {
	c.calls.Add(1)
	return " ", nil
}
func (c *countingText) FromDOCX(context.Context, []byte) (string, error) { return c.FromPDF(nil, nil) }
func (c *countingText) FromDOC(context.Context, []byte) (string, error)  { return c.FromPDF(nil, nil) }

// A newer upload that has not reached the queue (reserved) does not
// supersede the queued one: it may still fail to enqueue.
func (s *CVUploadAsyncSuite) TestUnqueuedNewerUploadDoesNotSupersede() {
	model := &scriptedStructure{fields: &extraction.CVFields{Name: "Jane", CurrentTitle: "SRE"}}
	cvs := s.service(model)
	id := s.newCandidate()
	_, env := s.upload(cvs, id)
	_, err := s.jobs.Reserve(s.ctx, id, 0, time.Time{})
	s.Require().NoError(err)

	_, err = cvs.StructureCV(s.ctx, structureIn(env))

	s.Require().NoError(err)
	s.Equal(candidatestore.CVStructureDone, s.job(env.StructureJobID).Status)
}

// Even past the status grace period, a newer upload that never reached
// the queue does not supersede: its enqueue may yet fail, and the older
// CV would then be lost.
func (s *CVUploadAsyncSuite) TestOldReservedNewerUploadDoesNotSupersede() {
	model := &scriptedStructure{fields: &extraction.CVFields{Name: "Jane", CurrentTitle: "SRE"}}
	cvs := s.service(model)
	id := s.newCandidate()
	_, env := s.upload(cvs, id)
	newer, err := s.jobs.Reserve(s.ctx, id, 0, time.Time{})
	s.Require().NoError(err)
	_, err = s.db.ExecContext(s.ctx, `UPDATE cv_structure_jobs SET created_at = now() + interval '1 second' - interval '2 minutes' WHERE id = $1`, newer)
	s.Require().NoError(err)
	_, err = s.db.ExecContext(s.ctx, `UPDATE cv_structure_jobs SET created_at = now() - interval '3 minutes' WHERE id = $1`, env.StructureJobID)
	s.Require().NoError(err)
	s.Equal(newer, s.getCV(cvs, id)["structure_job_id"], "status reads count the old reservation")

	_, err = cvs.StructureCV(s.ctx, structureIn(env))

	s.Require().NoError(err)
	s.Equal(candidatestore.CVStructureDone, s.job(env.StructureJobID).Status, "not superseded by an unqueued job")
	s.EqualValues(1, model.calls.Load())

	// Once the newer upload is queued it does supersede.
	s.Require().NoError(s.jobs.MarkQueued(s.ctx, newer))
	older, err := s.jobs.Reserve(s.ctx, id, 0, time.Time{})
	s.Require().NoError(err)
	_, err = s.db.ExecContext(s.ctx, `UPDATE cv_structure_jobs SET status = 'processing', created_at = now() - interval '5 minutes' WHERE id = $1`, older)
	s.Require().NoError(err)
	_, err = cvs.StructureCV(s.ctx, cvupload.StructureInput{JobID: older, CandidateID: id, Text: cvText})
	s.Require().ErrorIs(err, cvupload.ErrStructureRejected)
	s.Equal("superseded", s.job(older).ErrorCode)
}

func (s *CVUploadAsyncSuite) TestRedeliveryReportsWhetherDownstreamWasPublished() {
	cvs := s.service(&scriptedStructure{fields: &extraction.CVFields{Name: "Jane"}})
	id := s.newCandidate()
	_, env := s.upload(cvs, id)
	_, err := cvs.StructureCV(s.ctx, structureIn(env))
	s.Require().NoError(err)

	res, err := cvs.StructureCV(s.ctx, structureIn(env))
	s.Require().NoError(err)
	s.True(res.AlreadyDone)
	s.False(res.Published, "not published yet: improve must still go out")

	s.Require().NoError(cvs.MarkPublished(s.ctx, env.StructureJobID))
	res, err = cvs.StructureCV(s.ctx, structureIn(env))
	s.Require().NoError(err)
	s.True(res.Published)
}

// recordingEmbedder captures what placement embeds.
type recordingEmbedder struct {
	mu    sync.Mutex
	texts []string
}

func (r *recordingEmbedder) Embed(_ context.Context, text string) ([]float32, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.texts = append(r.texts, text)
	return []float32{0.1, 0.2}, nil
}

func (r *recordingEmbedder) last() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.texts) == 0 {
		return ""
	}
	return r.texts[len(r.texts)-1]
}

// Both the upload and the sectioning rebuild embed the seeker match query
// built from the profile hub (#268), not the generic summary.
func (s *CVUploadAsyncSuite) TestPlacementEmbedsTheSeekerMatchQueryOnBothPaths() {
	emb := &recordingEmbedder{}
	cvs := s.service(&scriptedStructure{fields: &extraction.CVFields{
		Name: "Jane", CurrentTitle: "Senior Go Engineer", StrongSkills: []string{"Go", "Kubernetes"},
	}})
	cvs.Placement = &placement.Service{Store: placement.NewGormStore(s.dbFn), Embedder: emb}
	id := s.newCandidate()
	before := &candidatestore.ProfileFields{CurrentTitle: "Data Engineer", StrongSkills: []string{"SQL"}}
	s.Require().NoError(candidatestore.PutProfileFields(s.ctx, s.db, id, before))
	hub, _, err := candidatestore.GetProfileFields(s.ctx, s.db, id)
	s.Require().NoError(err)
	wantUpload := candidatestore.SeekerProfileFromFields(hub).QueryText()
	s.Require().NotEmpty(wantUpload)

	_, env := s.upload(cvs, id)
	s.Equal(wantUpload, emb.last(), "the upload's rebuild embeds the match query")

	_, err = cvs.StructureCV(s.ctx, structureIn(env))
	s.Require().NoError(err)
	merged, _, err := candidatestore.GetProfileFields(s.ctx, s.db, id)
	s.Require().NoError(err)
	wantMerged := candidatestore.SeekerProfileFromFields(merged).QueryText()
	s.NotEqual(wantUpload, wantMerged, "the merge adds the CV's title")
	s.Equal(wantMerged, emb.last(), "the sectioning rebuild embeds the merged match query")
}

// realTextExtractor is the production adapter shape (cmd/main.go).
type realTextExtractor struct{}

func (realTextExtractor) FromPDF(ctx context.Context, b []byte) (string, error) {
	return extraction.ExtractTextFromPDFContext(ctx, b)
}
func (realTextExtractor) FromDOCX(_ context.Context, b []byte) (string, error) {
	return extraction.ExtractTextFromDOCX(b)
}
func (realTextExtractor) FromDOC(_ context.Context, b []byte) (string, error) {
	return extraction.ExtractTextFromDOC(b)
}

// docxBomb is a small DOCX whose word/document.xml decompresses to size
// bytes, streamed so the test never holds the expansion.
func docxBomb(t *testing.T, size int) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.CreateHeader(&zip.FileHeader{Name: "word/document.xml", Method: zip.Deflate})
	require.NoError(t, err)
	_, err = w.Write([]byte(`<w:document><w:body><w:p><w:r><w:t>`))
	require.NoError(t, err)
	chunk := bytes.Repeat([]byte{'A'}, 1<<20)
	for n := 0; n < size; n += len(chunk) {
		_, err = w.Write(chunk)
		require.NoError(t, err)
	}
	require.NoError(t, zw.Close())
	return buf.Bytes()
}
