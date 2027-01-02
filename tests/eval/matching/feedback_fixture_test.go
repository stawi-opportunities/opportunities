package matchingeval

import (
	"context"
	"path/filepath"
	"sort"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/matching"
)

// This is a deterministic synthetic fixture in the exact FeedbackEvalCase
// shape exported by GET /_admin/matches/feedback/export. It is not a
// production measurement: it gates the matcher's widen-recovery behaviour
// and the proposed <=30% empty-shortlist target on a fixed set of cases.
const (
	fixtureEmptyRateTarget = 0.30
	fixtureMinPrecision    = 0.90
	fixtureMaxGlaring      = 0.05
)

type fixtureTitles struct{}

var fixtureTitleSims = map[string]float64{
	"Junior Nurse":            0.85,
	"Senior Nurse":            0.85,
	"Nurse":                   0.85,
	"Accountant":              0.92,
	"Junior Accountant":       0.85,
	"Senior Accountant":       0.85,
	"Frontend Developer":      0.92,
	"Driver":                  0.92,
	"Human Resources Officer": 0.90,
	"Data Analyst":            0.92,
}

func (fixtureTitles) TitleSimilarity(_ context.Context, _, jobTitles []string) ([]float64, error) {
	out := make([]float64, len(jobTitles))
	for i, t := range jobTitles {
		out[i] = fixtureTitleSims[t]
	}
	return out, nil
}

func (fixtureTitles) BestTitles(_ context.Context, _, jobTitles []string) ([]matching.TitleMatch, error) {
	out := make([]matching.TitleMatch, len(jobTitles))
	for i, t := range jobTitles {
		out[i] = matching.TitleMatch{Sim: fixtureTitleSims[t], SeekerTitle: 0}
	}
	return out, nil
}

type fixtureKNN struct {
	byAxis map[int][]matching.OppHit
}

func (k fixtureKNN) ReverseKNN(_ context.Context, p matching.ReverseKNNParams) ([]matching.OppHit, error) {
	axis := 0
	for i, v := range p.CandidateEmbedding {
		if v != 0 {
			axis = i
			break
		}
	}
	return k.byAxis[axis], nil
}

type fixtureStore struct {
	byCandidate map[string]map[string]matching.Match
}

func newFixtureStore() *fixtureStore {
	return &fixtureStore{byCandidate: map[string]map[string]matching.Match{}}
}

func (s *fixtureStore) UpsertMatches(_ context.Context, ms []matching.Match) error {
	for _, m := range ms {
		if s.byCandidate[m.CandidateID] == nil {
			s.byCandidate[m.CandidateID] = map[string]matching.Match{}
		}
		if _, ok := s.byCandidate[m.CandidateID][m.OpportunityID]; !ok {
			s.byCandidate[m.CandidateID][m.OpportunityID] = m
		}
	}
	return nil
}

func (s *fixtureStore) shown(candidateID string, limit int) []matching.Match {
	ms := make([]matching.Match, 0, len(s.byCandidate[candidateID]))
	for _, m := range s.byCandidate[candidateID] {
		if m.Status != matching.StatusOverflow && m.Status != matching.StatusRetired {
			ms = append(ms, m)
		}
	}
	sort.Slice(ms, func(i, j int) bool {
		if ms[i].Score != ms[j].Score {
			return ms[i].Score > ms[j].Score
		}
		return ms[i].OpportunityID < ms[j].OpportunityID
	})
	if len(ms) > limit {
		ms = ms[:limit]
	}
	return ms
}

type fixtureEventLog struct{}

func (fixtureEventLog) WriteMatchEvent(context.Context, matching.MatchEvent) error       { return nil }
func (fixtureEventLog) WriteMatchRunEvent(context.Context, matching.MatchRunEvent) error { return nil }

func fixtureFacts() map[string]matching.OppHit {
	now := time.Date(2027, 1, 2, 0, 0, 0, 0, time.UTC)
	return map[string]matching.OppHit{
		"job-below-nurse":   {OpportunityID: "job-below-nurse", Title: "Junior Nurse", IssuingEntity: "Aga Khan", Country: "KE", LocationText: "Nairobi, Kenya", FirstSeenAt: now},
		"job-above-nurse":   {OpportunityID: "job-above-nurse", Title: "Senior Nurse", IssuingEntity: "Mengo", Country: "KE", LocationText: "Nairobi, Kenya", FirstSeenAt: now},
		"job-remote-nurse":  {OpportunityID: "job-remote-nurse", Title: "Nurse", IssuingEntity: "TeleHealth", Country: "KE", Remote: true, LocationText: "Remote", FirstSeenAt: now},
		"job-onsite-nurse":  {OpportunityID: "job-onsite-nurse", Title: "Nurse", IssuingEntity: "Kenya Hospital", Country: "KE", LocationText: "Nairobi, Kenya", FirstSeenAt: now},
		"job-acct-strong":   {OpportunityID: "job-acct-strong", Title: "Accountant", IssuingEntity: "Lagos Finance", Country: "NG", LocationText: "Lagos, Nigeria", FirstSeenAt: now},
		"job-acct-below":    {OpportunityID: "job-acct-below", Title: "Junior Accountant", IssuingEntity: "Lagos Finance", Country: "NG", LocationText: "Lagos, Nigeria", FirstSeenAt: now},
		"job-acct-above":    {OpportunityID: "job-acct-above", Title: "Senior Accountant", IssuingEntity: "Abuja Audit", Country: "NG", LocationText: "Abuja, Nigeria", FirstSeenAt: now},
		"job-nurse-decoy":   {OpportunityID: "job-nurse-decoy", Title: "Nurse", IssuingEntity: "Clinic", Country: "NG", LocationText: "Lagos, Nigeria", FirstSeenAt: now},
		"job-nurse-decoy-2": {OpportunityID: "job-nurse-decoy-2", Title: "Nurse", IssuingEntity: "Clinic", Country: "NG", LocationText: "Lagos, Nigeria", FirstSeenAt: now},
		"job-frontend":      {OpportunityID: "job-frontend", Title: "Frontend Developer", IssuingEntity: "Accra Tech", Country: "GH", LocationText: "Accra, Ghana", FirstSeenAt: now},
		"job-driver":        {OpportunityID: "job-driver", Title: "Driver", IssuingEntity: "Kampala Logistics", Country: "UG", LocationText: "Kampala, Uganda", FirstSeenAt: now},
		"job-hr":            {OpportunityID: "job-hr", Title: "Human Resources Officer", IssuingEntity: "Lagos Manufacturing", Country: "NG", LocationText: "Lagos, Nigeria", FirstSeenAt: now},
		"job-data":          {OpportunityID: "job-data", Title: "Data Analyst", IssuingEntity: "Cape Town Retail", Country: "ZA", LocationText: "Cape Town, South Africa", FirstSeenAt: now},
	}
}

type fixtureHit struct {
	id       string
	distance float64
}

var fixtureHitsByCase = []struct {
	caseID string
	hits   []fixtureHit
}{
	{"fb-mid-nurse-level-below", []fixtureHit{{"job-below-nurse", 0.40}}},
	{"fb-mid-nurse-level-above", []fixtureHit{{"job-above-nurse", 0.40}}},
	{"fb-onsite-nurse-remote", []fixtureHit{{"job-remote-nurse", 0.40}}},
	{"fb-accountant-thin", []fixtureHit{{"job-acct-strong", 0.38}, {"job-acct-below", 0.40}, {"job-acct-above", 0.40}, {"job-nurse-decoy", 0.38}}},
	{"fb-frontend-strong", []fixtureHit{{"job-frontend", 0.38}}},
	{"fb-driver-strong", []fixtureHit{{"job-driver", 0.38}}},
	{"fb-hr-strong", []fixtureHit{{"job-hr", 0.38}}},
	{"fb-remote-only-empty", []fixtureHit{{"job-onsite-nurse", 0.38}}},
	{"fb-wrong-field-empty", []fixtureHit{{"job-nurse-decoy-2", 0.38}}},
	{"fb-data-strong", []fixtureHit{{"job-data", 0.38}}},
}

func fixtureVec(axis int) []float32 {
	v := make([]float32, 1024)
	v[axis] = 1
	return v
}

func runFixtureCase(t *testing.T, idx int, c matching.FeedbackEvalCase, reason string, store *fixtureStore) (matching.GapFillResult, []string) {
	t.Helper()
	ctx := context.Background()
	facts := fixtureFacts()
	byAxis := map[int][]matching.OppHit{}
	for _, h := range fixtureHitsByCase[idx].hits {
		hit := facts[h.id]
		hit.Distance = h.distance
		byAxis[idx] = append(byAxis[idx], hit)
	}
	now := func() time.Time { return time.Date(2027, 1, 2, 1, 0, 0, 0, time.UTC) }
	candidateID := "fix" + c.CaseID
	seeker := c.Features.Seeker()
	res, err := matching.MatchInvoke(ctx, matching.InvokeInput{
		CandidateID: candidateID,
		Embedding:   fixtureVec(idx),
		Seeker:      seeker,
		Kinds:       []string{"job"},
		Since:       now().Add(-90 * 24 * time.Hour),
		MinScore:    0.70,
		Reason:      reason,
	}, matching.InvokeDeps{
		GapFill: matching.GapFillDeps{
			KNN:      fixtureKNN{byAxis: byAxis},
			Store:    store,
			EventLog: fixtureEventLog{},
			Reranker: matching.NoopReranker{},
			Weights:  matching.DefaultWeights(),
			Titles:   fixtureTitles{},
			Now:      now,
		},
		Now: now,
	})
	require.NoError(t, err)
	shown := make([]string, 0, 10)
	for _, m := range store.shown(candidateID, 10) {
		shown = append(shown, m.OpportunityID)
	}
	return res, shown
}

// The deterministic feedback-derived fixture gates widen recovery and the
// proposed <=30% empty-shortlist target while keeping precision and
// glaring-match thresholds. It is fixture evidence; the real production
// eval uses the catalogue snapshot and EVAL_AI_BASE_URL (see README).
func TestFeedbackFixture_WidenRecoversCoverageWithoutFalsePositives(t *testing.T) {
	cases, err := LoadFeedbackCases(filepath.Join("testdata", "feedback_cases.jsonl"))
	require.NoError(t, err)
	require.Len(t, cases, len(fixtureHitsByCase))
	for i, c := range cases {
		require.Equal(t, fixtureHitsByCase[i].caseID, c.CaseID)
	}

	facts := fixtureFacts()
	inCatalogue := func(id string) bool { _, ok := facts[id]; return ok }

	baselineStore := newFixtureStore()
	actualStore := newFixtureStore()
	baseResults := make([]FeedbackCaseResult, 0, len(cases))
	actualResults := make([]FeedbackCaseResult, 0, len(cases))
	for i, c := range cases {
		_, baseShown := runFixtureCase(t, i, c, matching.InvokeWiden, baselineStore)
		baseResults = append(baseResults, FeedbackCaseResult{Case: c, Shown: baseShown})

		res, shown := runFixtureCase(t, i, c, matching.InvokeUserRefresh, actualStore)
		actualResults = append(actualResults, FeedbackCaseResult{
			Case: c, Shown: shown, Widened: res.Widened, WidenedMatches: res.WidenedMatches,
		})
	}

	base := ComputeFeedback(baseResults, inCatalogue)
	got := ComputeFeedback(actualResults, inCatalogue)

	require.Greater(t, base.EmptyRate, fixtureEmptyRateTarget, "fixture must exercise an empty-shortlist gap before widening")
	require.LessOrEqual(t, got.EmptyRate, fixtureEmptyRateTarget, "empty-shortlist rate must meet the proposed 30%% target")
	require.GreaterOrEqual(t, got.PrecisionAt10, fixtureMinPrecision)
	require.LessOrEqual(t, got.GlaringAt10, fixtureMaxGlaring)
	require.Greater(t, got.WidenCases, 0, "widen usage must be observed")
	require.Greater(t, got.WidenMatches, 0, "widen recovery must add matches")

	// Every visible match is labelled relevant: no false positives, and the
	// wrong-field decoy never surfaces through an occupation gate.
	labels := map[string]string{}
	for _, c := range cases {
		for _, l := range c.Labels {
			labels[l.ListingID] = l.Label
		}
	}
	for _, r := range actualResults {
		for _, id := range r.Shown {
			require.Equal(t, matching.LabelRelevant, labels[id], "case %s showed non-relevant %s", r.Case.CaseID, id)
		}
	}
	require.NotContains(t, actualResults[3].Shown, "job-nurse-decoy", "occupation gate still blocks the wrong field")
	require.NotContains(t, actualResults[8].Shown, "job-nurse-decoy-2", "occupation gate still blocks the wrong field")

	// Widen-recovered rows keep the explanation reason (P1-15 why-you-matched)
	// and record which widenings added them.
	widenedRows := 0
	for _, rows := range actualStore.byCandidate {
		for _, m := range rows {
			metaWiden, ok := m.Metadata["widened"]
			if !ok {
				continue
			}
			widenedRows++
			fit, _ := m.Metadata["fit"].(map[string]any)
			require.NotNil(t, fit, "widened match %s has fit metadata", m.OpportunityID)
			require.NotEmpty(t, fit["why"], "widened match %s keeps why-you-matched", m.OpportunityID)
			require.NotNil(t, fit["explanation"], "widened match %s keeps the structured explanation", m.OpportunityID)
			wm, _ := metaWiden.(map[string]any)
			require.NotEmpty(t, wm["kinds"], "widened match %s records the widen kinds", m.OpportunityID)
		}
	}
	require.Equal(t, got.WidenMatches, widenedRows, "each widen-recovered match is tagged once")

	// Remote-only seekers are not silently shown on-site roles: those stay
	// an opt-in offer, so that fixture case remains empty.
	require.Empty(t, actualResults[7].Shown)
	require.Equal(t, 3, base.EmptyCases-got.EmptyCases, "three empty shortlists are recovered by widenings")
	require.Len(t, actualResults[3].Shown, 3, "the thin two-match shortlist is filled to the target")
}
