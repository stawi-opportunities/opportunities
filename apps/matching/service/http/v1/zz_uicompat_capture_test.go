//go:build integration

package v1

// UI-compat capture (not for commit): records raw /me/cv and
// /me/subscription bodies from the v8.3.0 handlers into $UICOMPAT_OUT.

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"time"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/extraction"
	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
)

type capCands struct{ c *domain.CandidateProfile }

func (f capCands) ResolveByProfileID(context.Context, string) (*domain.CandidateProfile, error) {
	return f.c, nil
}

func (s *CVUploadAsyncSuite) TestZZUICompatCapture() {
	out := os.Getenv("UICOMPAT_OUT")
	if out == "" {
		s.T().Skip("UICOMPAT_OUT not set")
	}
	s.Require().NoError(os.MkdirAll(out, 0o755))
	write := func(name string, rec *httptest.ResponseRecorder) {
		s.T().Logf("%s -> %d %s", name, rec.Code, rec.Header().Get("Content-Type"))
		s.Require().NoError(os.WriteFile(filepath.Join(out, name+".json"), rec.Body.Bytes(), 0o644))
		s.Require().NoError(os.WriteFile(filepath.Join(out, name+".meta"),
			[]byte(http.StatusText(rec.Code)+"|"+rec.Header().Get("Content-Type")+"|"+rec.Header().Get("Retry-After")), 0o644))
	}
	getRaw := func(cvs interface{}, id string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/me/cv", nil)
		req.Header.Set("X-Candidate-ID", id)
		rec := httptest.NewRecorder()
		httpmw.NewCandidateAuth(nil)(MeCVGetHandler(UploadDeps{CV: s.service(nil)})).ServeHTTP(rec, req)
		return rec
	}

	// Done path.
	model := &scriptedStructure{fields: &extraction.CVFields{
		Name: "Jane Doe", CurrentTitle: "Senior Go Engineer", Email: "jane@example.com",
		StrongSkills: []string{"Go", "Postgres"},
	}}
	cvs := s.service(model)
	id := s.newCandidate()
	put := s.putCV(cvs, id, "resume.pdf", []byte("%PDF-1.4 fake"))
	write("me_cv_put_202", put)
	s.Require().Eventually(func() bool { return len(s.collector.forCandidate(id)) > 0 }, 5*time.Second, 20*time.Millisecond)
	write("me_cv_get_processing", getRaw(cvs, id))
	env := s.collector.forCandidate(id)[0]
	_, err := cvs.StructureCV(s.ctx, structureIn(env))
	s.Require().NoError(err)
	write("me_cv_get_done", getRaw(cvs, id))

	// Failed path.
	bad := s.service(&scriptedStructure{err: errors.New("cv: model output is not a JSON object")})
	id2 := s.newCandidate()
	s.Require().Equal(http.StatusAccepted, s.putCV(bad, id2, "resume.pdf", []byte("%PDF-1.4 fake")).Code)
	s.Require().Eventually(func() bool { return len(s.collector.forCandidate(id2)) > 0 }, 5*time.Second, 20*time.Millisecond)
	_, _ = bad.StructureCV(s.ctx, structureIn(s.collector.forCandidate(id2)[0]))
	write("me_cv_get_failed", getRaw(bad, id2))

	// 429 rate limited.
	rl := s.service(&scriptedStructure{fields: &extraction.CVFields{Name: "R"}})
	rl.RateLimit, rl.RateWindow = 1, 10*time.Minute
	id3 := s.newCandidate()
	s.Require().Equal(http.StatusAccepted, s.putCV(rl, id3, "resume.pdf", []byte("%PDF-1.4 fake")).Code)
	write("me_cv_put_429", s.putCV(rl, id3, "resume.pdf", []byte("%PDF-1.4 fake")))

	// 503 enqueue_failed.
	down := s.service(&scriptedStructure{})
	down.Enqueue = func(context.Context, []byte) error { return errors.New("queue down") }
	write("me_cv_put_503", s.putCV(down, s.newCandidate(), "resume.pdf", []byte("%PDF-1.4 fake")))

	// GET before any upload.
	write("me_cv_get_none", getRaw(cvs, s.newCandidate()))

	// /me/subscription with an active pass.
	end := time.Date(2026, 12, 30, 0, 0, 0, 0, time.UTC)
	sub := httpmw.NewCandidateAuth(nil)(SubscriptionHandler(SubscriptionDeps{Candidates: capCands{c: &domain.CandidateProfile{
		Subscription: domain.SubscriptionPaid, PlanID: "starter", CurrentPeriodEnd: &end, CancelAtPeriodEnd: true,
	}}}))
	req := httptest.NewRequest(http.MethodGet, "/me/subscription", nil)
	req.Header.Set("X-Candidate-ID", "cand_1")
	rec := httptest.NewRecorder()
	sub.ServeHTTP(rec, req)
	write("me_subscription_active", rec)
}
