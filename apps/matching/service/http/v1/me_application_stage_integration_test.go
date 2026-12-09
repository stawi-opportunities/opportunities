//go:build integration

package v1_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"

	v1 "github.com/stawi-opportunities/opportunities/apps/matching/service/http/v1"
	"github.com/stawi-opportunities/opportunities/pkg/applications"
	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
	"github.com/stawi-opportunities/opportunities/pkg/matching"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

// The stage a seeker gives an application made outside Stawi CV (online,
// by phone or in person) lives on the server, so it follows them to any
// device. Real Postgres, real handler, header auth as in the other tests.
type ApplicationStageSuite struct {
	suite.Suite
	ctx   context.Context
	db    *sql.DB
	store *applications.Store
	stage http.Handler
	feed  http.Handler
}

func TestApplicationStageSuite(t *testing.T) {
	suite.Run(t, new(ApplicationStageSuite))
}

func (s *ApplicationStageSuite) SetupTest() {
	s.ctx = context.Background()
	s.db = testhelpers.PostgresContainer(s.T(), s.ctx)
	s.store = applications.NewStore(s.db)
	auth := httpmw.NewCandidateAuth(nil)
	s.stage = auth(v1.ApplicationStageHandler(v1.ApplicationStageDeps{Stages: s.store}))
	s.feed = auth(v1.OpportunitiesHandler(v1.OpportunitiesDeps{Store: matching.NewStore(s.db)}))

	_, err := s.db.ExecContext(s.ctx, `INSERT INTO opportunities (canonical_id, slug, kind, title, apply_url, status, hidden)
		VALUES ('o1', 'cook-1', 'job', 'Cook', 'https://x.test/a', 'active', false),
		       ('o2', 'guard-1', 'job', 'Night guard', 'https://x.test/b', 'active', false)`)
	s.Require().NoError(err)
	for _, a := range []struct{ cand, opp string }{{"seeker-a", "o1"}, {"seeker-a", "o2"}, {"seeker-b", "o2"}} {
		_, err := s.store.Create(s.ctx, applications.Application{
			ApplicationID: a.cand + "-" + a.opp, CandidateID: a.cand, OpportunityID: a.opp,
			MatchID: "manual_" + a.cand + a.opp, Status: applications.StatusSubmitted,
		})
		s.Require().NoError(err)
	}
}

func (s *ApplicationStageSuite) put(candidate, opp, body string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/me/applications/"+opp+"/stage", bytes.NewBufferString(body))
	req.SetPathValue("opportunity_id", opp)
	if candidate != "" {
		req.Header.Set("X-Candidate-ID", candidate)
	}
	req.Header.Set("Content-Type", "application/json")
	s.stage.ServeHTTP(rec, req)
	return rec
}

type stageResp struct {
	OpportunityID string `json:"opportunity_id"`
	ApplicationID string `json:"application_id"`
	Stage         string `json:"stage"`
	Channel       string `json:"channel"`
	Updated       bool   `json:"updated"`
}

func (s *ApplicationStageSuite) decode(rec *httptest.ResponseRecorder) stageResp {
	var out stageResp
	s.Require().NoError(json.Unmarshal(rec.Body.Bytes(), &out), rec.Body.String())
	return out
}

// appliedFeed returns stage and channel per opportunity from the feed the
// Applications tab reads.
func (s *ApplicationStageSuite) appliedFeed(candidate string) map[string][2]string {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/me/opportunities?filter=applied", nil)
	req.Header.Set("X-Candidate-ID", candidate)
	s.feed.ServeHTTP(rec, req)
	s.Require().Equal(http.StatusOK, rec.Code, rec.Body.String())
	var page struct {
		Items []struct {
			OpportunityID string `json:"opportunity_id"`
			Application   *struct {
				Stage   string `json:"stage"`
				Channel string `json:"channel"`
			} `json:"application"`
		} `json:"items"`
	}
	s.Require().NoError(json.Unmarshal(rec.Body.Bytes(), &page))
	out := map[string][2]string{}
	for _, it := range page.Items {
		s.Require().NotNil(it.Application, it.OpportunityID)
		out[it.OpportunityID] = [2]string{it.Application.Stage, it.Application.Channel}
	}
	return out
}

func (s *ApplicationStageSuite) TestNewApplicationReadsAsApplied() {
	got := s.appliedFeed("seeker-a")
	s.Equal(map[string][2]string{"o1": {"applied", ""}, "o2": {"applied", ""}}, got)
}

func (s *ApplicationStageSuite) TestChangeStage_PersistsAndShowsInTheFeed() {
	rec := s.put("seeker-a", "o1", `{"stage":"interview"}`)
	s.Require().Equal(http.StatusOK, rec.Code, rec.Body.String())
	got := s.decode(rec)
	s.Equal(stageResp{OpportunityID: "o1", ApplicationID: "seeker-a-o1", Stage: "interview", Updated: true}, got)

	rec = s.put("seeker-a", "o2", `{"stage":"responded","channel":"in_person"}`)
	s.Require().Equal(http.StatusOK, rec.Code, rec.Body.String())

	s.Equal(map[string][2]string{"o1": {"interview", ""}, "o2": {"responded", "in_person"}}, s.appliedFeed("seeker-a"))
	// The state machine status is not touched by a seeker's own stage.
	app, err := s.store.GetByPair(s.ctx, "seeker-a", "o1")
	s.Require().NoError(err)
	s.Equal(applications.StatusSubmitted, app.Status)
}

func (s *ApplicationStageSuite) TestSameWriteTwiceIsIdempotent() {
	s.Require().Equal(http.StatusOK, s.put("seeker-a", "o1", `{"stage":"offer","channel":"phone"}`).Code)
	before, err := s.store.GetByPair(s.ctx, "seeker-a", "o1")
	s.Require().NoError(err)

	rec := s.put("seeker-a", "o1", `{"stage":"offer","channel":"phone"}`)
	s.Require().Equal(http.StatusOK, rec.Code)
	got := s.decode(rec)
	s.Equal("offer", got.Stage)
	s.Equal("phone", got.Channel)
	s.False(got.Updated, "a repeat write changes nothing")
	after, err := s.store.GetByPair(s.ctx, "seeker-a", "o1")
	s.Require().NoError(err)
	s.True(before.UpdatedAt.Equal(after.UpdatedAt), "updated_at stays put on a repeat")
}

func (s *ApplicationStageSuite) TestIfUnset_NeverOverwritesAServerStage() {
	// Another device already moved it on.
	s.Require().Equal(http.StatusOK, s.put("seeker-a", "o1", `{"stage":"hired"}`).Code)

	rec := s.put("seeker-a", "o1", `{"stage":"interview","if_unset":true}`)
	s.Require().Equal(http.StatusOK, rec.Code)
	got := s.decode(rec)
	s.Equal("hired", got.Stage, "the server's stage wins over an old local copy")
	s.False(got.Updated)

	// An unset row takes the local stage once.
	rec = s.put("seeker-a", "o2", `{"stage":"rejected","if_unset":true}`)
	s.Require().Equal(http.StatusOK, rec.Code)
	got = s.decode(rec)
	s.Equal("rejected", got.Stage)
	s.True(got.Updated)
}

// The platform's own stage (current_stage, status) and the seeker's are
// separate: neither overwrites the other.
func (s *ApplicationStageSuite) TestPlatformStageAndSeekerStageAreSeparate() {
	screening := "screening"
	_, err := s.store.ApplyTransition(s.ctx, "seeker-a-o1", applications.Patch{CurrentStage: &screening})
	s.Require().NoError(err)

	rec := s.put("seeker-a", "o1", `{"stage":"interview","if_unset":true}`)
	s.Require().Equal(http.StatusOK, rec.Code)
	s.True(s.decode(rec).Updated, "a platform stage is not a seeker stage")

	next := applications.StatusScreening
	_, err = s.store.ApplyTransition(s.ctx, "seeker-a-o1", applications.Patch{Status: &next})
	s.Require().NoError(err)
	app, err := s.store.GetByPair(s.ctx, "seeker-a", "o1")
	s.Require().NoError(err)
	s.Equal("interview", app.SeekerStage, "a platform transition keeps the seeker's stage")
	s.Equal("screening", app.CurrentStage)
}

// A stage the platform moved (e.g. an employer's interview) shows until the
// seeker sets their own.
func (s *ApplicationStageSuite) TestPlatformStatusShowsUntilTheSeekerSetsAStage() {
	for _, st := range []applications.Status{applications.StatusScreening, applications.StatusInterview} {
		next := st
		_, err := s.store.ApplyTransition(s.ctx, "seeker-a-o1", applications.Patch{Status: &next})
		s.Require().NoError(err)
	}
	s.Equal("interview", s.appliedFeed("seeker-a")["o1"][0])

	s.Require().Equal(http.StatusOK, s.put("seeker-a", "o1", `{"stage":"rejected"}`).Code)
	s.Equal("rejected", s.appliedFeed("seeker-a")["o1"][0])
}

func (s *ApplicationStageSuite) TestAnotherSeekerCannotTouchIt() {
	s.Require().Equal(http.StatusOK, s.put("seeker-a", "o1", `{"stage":"interview"}`).Code)

	// seeker-b has no application for o1: not found, nothing changes.
	rec := s.put("seeker-b", "o1", `{"stage":"rejected"}`)
	s.Equal(http.StatusNotFound, rec.Code, rec.Body.String())
	s.Contains(rec.Body.String(), "application_not_found", "the UI tells this apart from a missing route")
	app, err := s.store.GetByPair(s.ctx, "seeker-a", "o1")
	s.Require().NoError(err)
	s.Equal("interview", app.SeekerStage)

	// Both applied to o2: each changes only their own row.
	s.Require().Equal(http.StatusOK, s.put("seeker-b", "o2", `{"stage":"offer"}`).Code)
	s.Equal("applied", s.appliedFeed("seeker-a")["o2"][0])
	s.Equal("offer", s.appliedFeed("seeker-b")["o2"][0])
}

func (s *ApplicationStageSuite) TestRejectsBadInput() {
	cases := []struct {
		name, body string
	}{
		{"unknown stage", `{"stage":"promoted"}`},
		{"state machine status is not a seeker stage", `{"stage":"submitted"}`},
		{"unknown channel", `{"channel":"carrier pigeon"}`},
		{"nothing to change", `{}`},
		{"not json", `stage=interview`},
	}
	for _, tc := range cases {
		s.Run(tc.name, func() {
			rec := s.put("seeker-a", "o1", tc.body)
			s.Equal(http.StatusBadRequest, rec.Code, rec.Body.String())
		})
	}
	app, err := s.store.GetByPair(s.ctx, "seeker-a", "o1")
	s.Require().NoError(err)
	s.Empty(app.SeekerStage, "a refused write leaves the row alone")
}

func (s *ApplicationStageSuite) TestUnknownApplicationIsNotFound() {
	rec := s.put("seeker-a", "nope", `{"stage":"interview"}`)
	s.Equal(http.StatusNotFound, rec.Code)
}

func (s *ApplicationStageSuite) TestUnauthenticatedIs401() {
	rec := s.put("", "o1", `{"stage":"interview"}`)
	s.Equal(http.StatusUnauthorized, rec.Code)
}

func (s *ApplicationStageSuite) TestWrongMethodIs405() {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/me/applications/o1/stage", nil)
	req.SetPathValue("opportunity_id", "o1")
	req.Header.Set("X-Candidate-ID", "seeker-a")
	s.stage.ServeHTTP(rec, req)
	require.Equal(s.T(), http.StatusMethodNotAllowed, rec.Code)
}
