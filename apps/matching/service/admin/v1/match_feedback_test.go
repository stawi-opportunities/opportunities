package v1

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	eventsv1 "github.com/stawi-opportunities/opportunities/pkg/events/v1"
	"github.com/stawi-opportunities/opportunities/pkg/matching"
)

type fakeFeedbackAdmin struct {
	since   time.Time
	floor   float64
	metrics matching.FeedbackMetrics
	err     error
	labels  map[string][]matching.FeedbackLabel
	order   []string
}

func (f *fakeFeedbackAdmin) Metrics(_ context.Context, since time.Time, floor float64) (matching.FeedbackMetrics, error) {
	f.since, f.floor = since, floor
	return f.metrics, f.err
}

func (f *fakeFeedbackAdmin) ExportLabels(_ context.Context, since time.Time, fn func(string, []matching.FeedbackLabel) error) error {
	f.since = since
	if f.err != nil {
		return f.err
	}
	for _, c := range f.order {
		if err := fn(c, f.labels[c]); err != nil {
			return err
		}
	}
	return nil
}

var fixedNow = time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)

func TestMatchFeedbackMetricsHandler(t *testing.T) {
	t.Parallel()
	f := &fakeFeedbackAdmin{metrics: matching.FeedbackMetrics{Votes: 3, FeedbackRate: 0.25}}
	h := MatchFeedbackMetricsHandler(MatchFeedbackAdminDeps{Store: f, ShortlistFloor: 0.6, Now: func() time.Time { return fixedNow }})

	rec := httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodGet, "/_admin/matches/feedback/metrics?days=7", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, fixedNow.Add(-7*24*time.Hour), f.since)
	require.InDelta(t, 0.6, f.floor, 1e-9)
	var m matching.FeedbackMetrics
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &m))
	require.Equal(t, 3, m.Votes)

	for _, bad := range []string{"0", "400", "x"} {
		rec = httptest.NewRecorder()
		h(rec, httptest.NewRequest(http.MethodGet, "/_admin/matches/feedback/metrics?days="+bad, nil))
		require.Equal(t, http.StatusBadRequest, rec.Code, bad)
	}
	f.err = errors.New("db down")
	rec = httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodGet, "/_admin/matches/feedback/metrics", nil))
	require.Equal(t, http.StatusBadGateway, rec.Code)
}

// The export carries features and labels only: no candidate id, no reason
// text, case ids keyed by the header salt, seekers without a profile
// skipped, and groups under matching.MinGroupSize suppressed.
func TestMatchFeedbackExportHandler_IsAnonymised(t *testing.T) {
	t.Parallel()
	score := 0.81
	f := &fakeFeedbackAdmin{labels: map[string][]matching.FeedbackLabel{}}
	for i := 1; i <= 5; i++ {
		id := fmt.Sprintf("cand_secret_%d", i)
		f.order = append(f.order, id)
		f.labels[id] = []matching.FeedbackLabel{{ListingID: fmt.Sprintf("o%d", i), Label: matching.LabelNotRelevant, Vote: "not_for_me", Reason: "pay", MatchScore: &score}}
	}
	f.order = append(f.order, "cand_no_profile", "cand_lonely_nurse")
	f.labels["cand_no_profile"] = []matching.FeedbackLabel{{ListingID: "o9", Label: matching.LabelRelevant, Vote: "good"}}
	f.labels["cand_lonely_nurse"] = []matching.FeedbackLabel{{ListingID: "o8", Label: matching.LabelRelevant, Vote: "good"}}
	seekers := func(_ context.Context, id string) (*matching.SeekerProfile, error) {
		switch id {
		case "cand_no_profile":
			return nil, nil
		case "cand_lonely_nurse":
			return &matching.SeekerProfile{Titles: []string{"Neonatal Nurse"}, HomeCountry: "MW"}, nil
		}
		return &matching.SeekerProfile{Titles: []string{"Accountant at Secret Employer Ltd"}, HomeCountry: "KE", Band: matching.BandMid}, nil
	}
	h := MatchFeedbackExportHandler(MatchFeedbackAdminDeps{Store: f, Seekers: seekers, Now: func() time.Time { return fixedNow }})
	export := func(salt string) ([]matching.FeedbackEvalCase, http.Header) {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/_admin/matches/feedback/export", nil)
		if salt != "" {
			req.Header.Set("X-Export-Salt", salt)
		}
		h(rec, req)
		require.Equal(t, http.StatusOK, rec.Code)
		require.Equal(t, "application/x-ndjson", rec.Header().Get("Content-Type"))
		body := rec.Body.String()
		require.NotContains(t, body, "cand_")
		require.NotContains(t, body, "Secret Employer")
		require.NotContains(t, body, "Neonatal")
		var out []matching.FeedbackEvalCase
		sc := bufio.NewScanner(strings.NewReader(body))
		for sc.Scan() {
			var c matching.FeedbackEvalCase
			require.NoError(t, json.Unmarshal(sc.Bytes(), &c))
			out = append(out, c)
		}
		return out, rec.Header()
	}
	a, hdr := export("s1")
	require.Len(t, a, 5, "the seeker without a profile is skipped, the lone nurse suppressed")
	require.Equal(t, "5", hdr.Get("X-Export-Cases"))
	require.Equal(t, "1", hdr.Get("X-Export-Suppressed"))
	require.Equal(t, []string{"Accountant"}, a[0].Features.Titles)
	require.Equal(t, "KE", a[0].Features.HomeCountry)
	require.Equal(t, "o1", a[0].Labels[0].ListingID)
	require.Equal(t, fixedNow.Add(-180*24*time.Hour), f.since)
	b, _ := export("s1")
	require.Equal(t, a[0].CaseID, b[0].CaseID, "same salt, same case id")
	c, _ := export("s2")
	require.NotEqual(t, a[0].CaseID, c[0].CaseID)
	d, _ := export("")
	require.NotEqual(t, a[0].CaseID, d[0].CaseID, "no salt: a random one")

	// The salt never travels in the URL (access logs keep it).
	rec := httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodGet, "/_admin/matches/feedback/export?salt=s1", nil))
	require.Equal(t, http.StatusBadRequest, rec.Code)

	f.err = errors.New("db down")
	rec = httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodGet, "/_admin/matches/feedback/export", nil))
	require.Equal(t, http.StatusBadGateway, rec.Code)
}

func TestSupplyGapsHandler(t *testing.T) {
	t.Parallel()
	var got matching.SupplyGapOptions
	h := SupplyGapsHandler(SupplyGapsDeps{ShortlistFloor: 0.6, Gaps: func(_ context.Context, opt matching.SupplyGapOptions) ([]matching.SupplyGap, error) {
		got = opt
		return []matching.SupplyGap{{Occupation: "nurse", Country: "KE", Seekers: 4, Empty: 3, Thin: 1, GapShare: 1}}, nil
	}})
	rec := httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodGet, "/_admin/matches/supply-gaps?thin=5&min_seekers=7&limit=10", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, matching.SupplyGapOptions{Floor: 0.6, Thin: 5, MinSeekers: 7, Limit: 10}, got)
	require.JSONEq(t, `{"thin_below":5,"floor":0.6,"groups":[{"occupation":"nurse","country":"KE","seekers":4,"empty":3,"thin":1,"gap_share":1}]}`, rec.Body.String())

	rec = httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodGet, "/_admin/matches/supply-gaps", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, matching.MinGroupSize, got.MinSeekers, "the default is the minimum group size")
	for _, bad := range []string{"thin=0", "min_seekers=x", "min_seekers=4", "limit=99999"} {
		rec = httptest.NewRecorder()
		h(rec, httptest.NewRequest(http.MethodGet, "/_admin/matches/supply-gaps?"+bad, nil))
		require.Equal(t, http.StatusBadRequest, rec.Code, bad)
	}
}

func TestWithoutHidden(t *testing.T) {
	t.Parallel()
	jobs := []eventsv1.DigestJob{{CanonicalID: "a"}, {CanonicalID: "b"}, {CanonicalID: "c"}, {CanonicalID: "d"}}
	got := withoutHidden(jobs, map[string]struct{}{"b": {}}, 2)
	require.Equal(t, []eventsv1.DigestJob{{CanonicalID: "a"}, {CanonicalID: "c"}}, got)
	require.Len(t, jobs, 4, "the input is not modified")
	require.Equal(t, "b", jobs[1].CanonicalID)
	require.Len(t, withoutHidden(jobs, nil, 10), 4)
}

type fakeHidden struct {
	byKey map[string]map[string]struct{}
	keys  []string
	err   error
}

func (f *fakeHidden) HiddenOpportunityIDs(_ context.Context, key string) (map[string]struct{}, error) {
	f.keys = append(f.keys, key)
	return f.byKey[key], f.err
}

// A listing the seeker marked "not for me" never reaches their weekly
// jobs digest; with nothing else to show, the digest is skipped.
func TestWeeklyJobsDigest_LeavesOutNotForMeListings(t *testing.T) {
	_, svc, _ := newDigestSvc(t)
	hidden := &fakeHidden{byKey: map[string]map[string]struct{}{"prof_1": {"j1": {}}}}
	handler := WeeklyJobsDigestHandler(WeeklyJobsDigestDeps{
		Enabled: true,
		Svc:     svc,
		Lister: &fakeUnpaidLister{rows: []UnpaidCandidate{
			{ID: "cnd_1", MatchKey: "prof_1", Country: "KE", Kinds: []string{"job"}, EmailDigest: "weekly", WeeklySummary: true, CommEmail: true},
		}},
		Jobs: &fakeNewJobsLister{byCountry: map[string][]eventsv1.DigestJob{
			"KE": {{CanonicalID: "j1", Title: "Hidden", Country: "KE", Kind: "job"}},
		}},
		Stats:          &fakeWeeklyStats{},
		DefaultCadence: "weekly",
		Hidden:         hidden,
	})
	rec := httptest.NewRecorder()
	handler(rec, httptest.NewRequest(http.MethodPost, "/_admin/candidates/weekly_jobs_digest", nil))
	var resp weeklyJobsDigestResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.Equal(t, 0, resp.Emitted)
	require.Equal(t, 1, resp.Skipped)
	require.Equal(t, []string{"prof_1"}, hidden.keys, "feedback is read under the match key")

	hidden.err = errors.New("db down")
	rec = httptest.NewRecorder()
	handler(rec, httptest.NewRequest(http.MethodPost, "/_admin/candidates/weekly_jobs_digest", nil))
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.Equal(t, 1, resp.Failed, "a failed lookup does not send a digest that may hold hidden listings")
}

func TestFeedbackSweepHandler(t *testing.T) {
	t.Parallel()
	var rematched []string
	h := FeedbackSweepHandler(FeedbackSweepDeps{
		ExpireAvoid: func(_ context.Context, limit int) ([]string, error) {
			require.Equal(t, 500, limit)
			return []string{"a", "b", "c"}, nil
		},
		Rematch: func(_ context.Context, k string) error {
			if k == "b" {
				return errors.New("knn down")
			}
			rematched = append(rematched, k)
			return nil
		},
		DirtyAvoid: func(_ context.Context, settle time.Duration, _ int) ([]string, error) {
			require.Equal(t, 10*time.Minute, settle)
			return []string{"c", "d"}, nil // c is also expiring: once
		},
		ClearOldReasonText: func(context.Context, int) (int, error) { return 4, nil },
	})
	rec := httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodPost, "/_admin/matches/feedback/sweep", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	require.JSONEq(t, `{"expired":3,"repaired":1,"rematched":3,"rematch_failed":1,"reason_text_cleared":4}`, rec.Body.String())
	require.Equal(t, []string{"a", "c", "d"}, rematched, "one failed rematch does not stop the others")

	// A failed expiry neither stops the retention nor the repair.
	order := []string{}
	failing := FeedbackSweepHandler(FeedbackSweepDeps{
		ClearOldReasonText: func(context.Context, int) (int, error) { order = append(order, "retention"); return 2, nil },
		ExpireAvoid: func(context.Context, int) ([]string, error) {
			order = append(order, "expire")
			return nil, errors.New("db down")
		},
		DirtyAvoid: func(context.Context, time.Duration, int) ([]string, error) { return []string{"x"}, nil },
		Rematch:    func(_ context.Context, k string) error { order = append(order, "rematch:"+k); return nil },
	})
	rec = httptest.NewRecorder()
	failing(rec, httptest.NewRequest(http.MethodPost, "/_admin/matches/feedback/sweep", nil))
	require.Equal(t, http.StatusBadGateway, rec.Code)
	require.JSONEq(t, `{"expired":0,"repaired":1,"rematched":1,"rematch_failed":0,"reason_text_cleared":2,"failed":["expire"]}`, rec.Body.String())
	require.Equal(t, []string{"retention", "expire", "rematch:x"}, order, "the retention runs first")
}
