//go:build integration

package v1_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/pitabwire/util"
	"github.com/stretchr/testify/suite"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/apps/matching/service/business/cvfixes"
	eventv1 "github.com/stawi-opportunities/opportunities/apps/matching/service/events/v1"
	httpv1 "github.com/stawi-opportunities/opportunities/apps/matching/service/http/v1"
	"github.com/stawi-opportunities/opportunities/pkg/candidatestore"
	eventsv1 "github.com/stawi-opportunities/opportunities/pkg/events/v1"
	"github.com/stawi-opportunities/opportunities/pkg/freetier"
	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

// CVFixesSuite runs the whole path on a real Postgres: the cv-improved
// event is consumed into candidate_cv_fixes, and GET /me/cv/fixes serves
// it with the free-plan limit decided by the stored subscription.
type CVFixesSuite struct {
	suite.Suite
	ctx      context.Context
	db       *sql.DB
	repo     candidatestore.CVFixesRepository
	jobs     candidatestore.CVJobRepository
	consumer *eventv1.CVFixesStoreHandler
	gate     *freetier.Gate
}

func TestCVFixesSuite(t *testing.T) { suite.Run(t, new(CVFixesSuite)) }

func (s *CVFixesSuite) SetupSuite() {
	s.ctx = context.Background()
	s.db = testhelpers.PostgresContainer(s.T(), s.ctx)
	g, err := gorm.Open(postgres.New(postgres.Config{Conn: s.db}), &gorm.Config{})
	s.Require().NoError(err)
	s.repo = candidatestore.NewCVFixesRepository(func(ctx context.Context, _ bool) *gorm.DB { return g.WithContext(ctx) })
	s.jobs = candidatestore.NewCVJobRepository(func(ctx context.Context, _ bool) *gorm.DB { return g.WithContext(ctx) })
	s.consumer = eventv1.NewCVFixesStoreHandler(s.repo)
	s.gate = &freetier.Gate{Limits: freetier.Default(), Tier: freetier.SQLTier{DB: s.db}, Shortlist: noShortlist{}}
}

// seeker inserts a candidate (profile_id is the JWT subject) with the given
// stored subscription ("" = never paid).
func (s *CVFixesSuite) seeker(subscription string) string {
	profileID := "p-" + util.IDString()
	_, err := s.db.ExecContext(s.ctx,
		`INSERT INTO candidate_profiles (id, profile_id, subscription) VALUES ($1, $2, $3)`,
		util.IDString(), profileID, subscription)
	s.Require().NoError(err)
	return profileID
}

func (s *CVFixesSuite) improve(profileID string, version int, fixes ...eventsv1.CVFix) {
	b, err := json.Marshal(eventsv1.NewEnvelope(eventsv1.TopicCVImproved, eventsv1.CVImprovedV1{
		CandidateID: profileID, CVVersion: version, Fixes: fixes, ModelVersion: "m",
	}))
	s.Require().NoError(err)
	raw := json.RawMessage(b)
	s.Require().NoError(s.consumer.Execute(s.ctx, &raw))
}

func (s *CVFixesSuite) get(profileID string, tier cvfixes.TierResolver) (*httptest.ResponseRecorder, map[string]any) {
	req := httptest.NewRequest(http.MethodGet, "/me/cv/fixes", nil)
	req.Header.Set("X-Candidate-ID", profileID)
	rec := httptest.NewRecorder()
	h := httpv1.MeCVFixesHandler(&cvfixes.Service{Store: s.repo, Tier: tier, Uploads: s.jobs})
	httpmw.NewCandidateAuth(nil)(h).ServeHTTP(rec, req)
	var body map[string]any
	if rec.Code == http.StatusOK {
		s.Require().NoError(json.Unmarshal(rec.Body.Bytes(), &body))
	}
	return rec, body
}

func threeFixes() []eventsv1.CVFix {
	return []eventsv1.CVFix{
		{FixID: "add-summary", Title: "Add a 2-line summary", ImpactLevel: "high", Category: "ats", Why: "It is read first.", Rewrite: "Cook with six years in hotel kitchens."},
		{FixID: "add-keywords", Title: "Add missing keywords: food safety", ImpactLevel: "medium", Category: "keywords", Why: "Employers search for these words.", Suggestions: []string{"food safety"}},
		{FixID: "remove-buzzwords", Title: "Remove buzzwords", ImpactLevel: "low", Category: "clarity", Why: "They add nothing."},
	}
}

func fixesOf(body map[string]any) []map[string]any {
	raw, _ := body["fixes"].([]any)
	out := make([]map[string]any, 0, len(raw))
	for _, r := range raw {
		out = append(out, r.(map[string]any))
	}
	return out
}

func (s *CVFixesSuite) TestPaidSeekerSeesEveryFixWithWhyAndRewrite() {
	id := s.seeker("active")
	s.improve(id, 2, threeFixes()...)

	rec, body := s.get(id, s.gate)

	s.Equal(http.StatusOK, rec.Code, rec.Body.String())
	s.Equal(true, body["present"])
	s.Equal(true, body["paid"])
	s.EqualValues(3, body["total"])
	s.EqualValues(0, body["locked_count"])
	fixes := fixesOf(body)
	s.Len(fixes, 3)
	s.Equal("add-summary", fixes[0]["id"])
	s.Equal("It is read first.", fixes[0]["why"])
	s.Equal("Cook with six years in hotel kitchens.", fixes[0]["rewrite"])
	s.Equal([]any{"food safety"}, fixes[1]["suggestions"])
}

func (s *CVFixesSuite) TestFreeSeekerSeesTheFirstFixAndACountOfTheRest() {
	for _, sub := range []string{"", "free", "cancelled", "paused"} {
		s.Run("subscription="+sub, func() {
			id := s.seeker(sub)
			s.improve(id, 1, threeFixes()...)

			rec, body := s.get(id, s.gate)

			s.Equal(http.StatusOK, rec.Code, rec.Body.String())
			s.Equal(false, body["paid"])
			s.EqualValues(3, body["total"])
			s.EqualValues(2, body["locked_count"])
			fixes := fixesOf(body)
			s.Require().Len(fixes, 1, "the server sends only the first fix to a free seeker")
			s.Equal("add-summary", fixes[0]["id"])
			s.Equal("It is read first.", fixes[0]["why"], "the first fix is shown in full")
			s.Equal("Cook with six years in hotel kitchens.", fixes[0]["rewrite"])
			s.NotContains(rec.Body.String(), "food safety", "locked fixes never reach the page")
			s.NotContains(rec.Body.String(), "buzzwords")
		})
	}
}

func (s *CVFixesSuite) TestNoFixesYetIsAbsent() {
	id := s.seeker("active")
	rec, body := s.get(id, s.gate)
	s.Equal(http.StatusOK, rec.Code)
	s.Equal(false, body["present"])
	s.EqualValues(0, body["total"])
	s.Empty(fixesOf(body))
}

func (s *CVFixesSuite) TestANewerCVReplacesTheFixesAndALateOldOneDoesNot() {
	id := s.seeker("active")
	s.improve(id, 2, threeFixes()[2])
	s.improve(id, 1, threeFixes()...)

	_, body := s.get(id, s.gate)
	s.EqualValues(2, body["cv_version"])
	s.EqualValues(1, body["total"])
	s.Equal("remove-buzzwords", fixesOf(body)[0]["id"])
}

func (s *CVFixesSuite) TestFixesAreScopedToTheSignedInSeeker() {
	a, b := s.seeker("active"), s.seeker("active")
	s.improve(a, 1, threeFixes()...)
	_, body := s.get(b, s.gate)
	s.Equal(false, body["present"])
}

func (s *CVFixesSuite) TestPlanLookupFailureIsAnErrorNotAFreeOrPaidGuess() {
	id := s.seeker("active")
	s.improve(id, 1, threeFixes()...)
	rec, _ := s.get(id, failingTier{})
	s.Equal(http.StatusBadGateway, rec.Code)
	s.NotContains(rec.Body.String(), "buzzwords")
}

func (s *CVFixesSuite) TestNilGateFailsClosedToFree() {
	id := s.seeker("active")
	s.improve(id, 1, threeFixes()...)
	var nilGate *freetier.Gate
	_, body := s.get(id, nilGate)
	s.Equal(false, body["paid"])
	s.Len(fixesOf(body), 1)
}

// upload records a CV upload of version as the upload path does, finished
// with status ("" leaves it being read).
func (s *CVFixesSuite) upload(profileID string, version int, status string) {
	id, err := s.jobs.Reserve(s.ctx, profileID, 0, time.Now().Add(-time.Hour))
	s.Require().NoError(err)
	s.Require().NoError(s.jobs.SetVersion(s.ctx, id, version))
	s.Require().NoError(s.jobs.MarkQueued(s.ctx, id))
	if status != "" {
		_, err = s.jobs.Finish(s.ctx, id, status, nil, "")
		s.Require().NoError(err)
	}
}

func (s *CVFixesSuite) TestFixesFollowTheLatestUpload() {
	cases := []struct {
		name        string
		fixesFor    int
		upload      int
		status      string
		wantPresent bool
		wantPending bool
	}{
		{name: "fixes for the latest upload are shown", fixesFor: 2, upload: 2, status: candidatestore.CVStructureDone, wantPresent: true},
		{name: "a newer CV still being read hides the old fixes and is pending", fixesFor: 1, upload: 2, wantPending: true},
		{name: "a newer CV read but not yet improved is pending", fixesFor: 1, upload: 2, status: candidatestore.CVStructureDone, wantPending: true},
		{name: "a newer CV that could not be read shows no old fixes", fixesFor: 1, upload: 2, status: candidatestore.CVStructureFailed},
		{name: "fixes claiming a newer CV than the latest upload are not shown", fixesFor: 3, upload: 1, status: candidatestore.CVStructureDone},
	}
	for _, tc := range cases {
		s.Run(tc.name, func() {
			id := s.seeker("active")
			s.improve(id, tc.fixesFor, threeFixes()...)
			s.upload(id, tc.upload, tc.status)

			rec, body := s.get(id, s.gate)

			s.Equal(http.StatusOK, rec.Code, rec.Body.String())
			s.Equal(tc.wantPresent, body["present"])
			s.Equal(tc.wantPending, body["pending"])
			if !tc.wantPresent {
				s.Empty(fixesOf(body))
				s.NotContains(rec.Body.String(), "summary", "old fixes are never sent as advice for another CV")
			}
		})
	}
}

func (s *CVFixesSuite) TestFirstUploadIsPendingUntilItsFixesArrive() {
	id := s.seeker("none")
	s.upload(id, 1, candidatestore.CVStructureDone)
	_, body := s.get(id, s.gate)
	s.Equal(false, body["present"])
	s.Equal(true, body["pending"])

	s.improve(id, 1, threeFixes()...)
	_, body = s.get(id, s.gate)
	s.Equal(true, body["present"])
	s.Equal(false, body["pending"])
	s.Len(fixesOf(body), 1)
}

type failingTier struct{}

func (failingTier) Paid(context.Context, string) (bool, error) { return false, errors.New("db down") }
