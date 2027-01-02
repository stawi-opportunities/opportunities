package crawlaccept_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/crawlaccept"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
)

func TestClassifyScam_ScoresAndReasons(t *testing.T) {
	fixed := time.Date(2027, 1, 2, 10, 0, 0, 0, time.UTC)
	informal := &domain.Source{Informal: true, Status: domain.SourceActive}
	informal.ID = "src-informal"
	neutral := &domain.Source{Status: domain.SourceActive}
	neutral.ID = "src-neutral"
	blocked := &domain.Source{Status: domain.SourceBlocked}
	blocked.ID = "src-blocked"
	badQuality := &domain.Source{Status: domain.SourceActive, QualityValidated: 2, QualityFlagged: 8}
	badQuality.ID = "src-bad-quality"
	_ = fixed

	cases := []struct {
		name        string
		in          crawlaccept.ScamInput
		wantScore   int
		wantVerdict string
		wantHold    string
		wantCodes   []string
		wantFlagged int
	}{
		{
			name: "clean job on neutral source",
			in: crawlaccept.ScamInput{
				Kind: "job", Title: "Accountant", Description: "Reconcile accounts and prepare monthly reports.", Source: neutral,
			},
			wantScore: 0, wantVerdict: crawlaccept.ScamVerdictClean, wantCodes: []string{},
		},
		{
			name: "fee asking ad on neutral source",
			in: crawlaccept.ScamInput{
				Kind: "job", Title: "Cleaner", Description: "Pay Ksh 500 to apply for this cleaning job.", Source: neutral,
			},
			wantScore: 60, wantVerdict: crawlaccept.ScamVerdictHold,
			wantHold: crawlaccept.HoldFee, wantCodes: []string{crawlaccept.ScamReasonFee},
		},
		{
			name: "fee asking ad on informal source",
			in: crawlaccept.ScamInput{
				Kind: "job", Title: "Cleaner", Description: "Pay Ksh 500 to apply for this cleaning job.", Source: informal,
			},
			wantScore: 75, wantVerdict: crawlaccept.ScamVerdictHold,
			wantHold:  crawlaccept.HoldFee,
			wantCodes: []string{crawlaccept.ScamReasonFee, crawlaccept.ScamReasonSourceInformal},
		},
		{
			name: "fee asking ad on informal source with one report removes",
			in: crawlaccept.ScamInput{
				Kind: "job", Title: "Cleaner", Description: "Pay Ksh 500 to apply for this cleaning job.",
				Source: informal, UnresolvedScamFlags: 1,
			},
			wantScore: 95, wantVerdict: crawlaccept.ScamVerdictRemove,
			wantHold:    crawlaccept.HoldFee,
			wantCodes:   []string{crawlaccept.ScamReasonFee, crawlaccept.ScamReasonUserFlags + ":1", crawlaccept.ScamReasonSourceInformal},
			wantFlagged: 1,
		},
		{
			name: "fee asking ad on neutral source needs two reports to remove",
			in: crawlaccept.ScamInput{
				Kind: "job", Title: "Cleaner", Description: "Pay Ksh 500 to apply for this cleaning job.",
				Source: neutral, UnresolvedScamFlags: 2,
			},
			wantScore: 100, wantVerdict: crawlaccept.ScamVerdictRemove,
			wantHold:    crawlaccept.HoldFee,
			wantCodes:   []string{crawlaccept.ScamReasonFee, crawlaccept.ScamReasonUserFlags + ":2"},
			wantFlagged: 2,
		},
		{
			name: "pyramid ad plus one report removes",
			in: crawlaccept.ScamInput{
				Kind: "job", Title: "Sales agents", Description: "Join our network marketing team and be your own boss.",
				Source: neutral, UnresolvedScamFlags: 1,
			},
			wantScore: 90, wantVerdict: crawlaccept.ScamVerdictRemove,
			wantHold:    crawlaccept.HoldMLM,
			wantCodes:   []string{crawlaccept.ScamReasonMLM, crawlaccept.ScamReasonUserFlags + ":1"},
			wantFlagged: 1,
		},
		{
			name: "phone only ad with three reports removes",
			in: crawlaccept.ScamInput{
				Kind: "job", Title: "Job", Description: "Call 0712345678 now for details",
				Source: neutral, UnresolvedScamFlags: 3,
			},
			wantScore: 95, wantVerdict: crawlaccept.ScamVerdictRemove,
			wantHold:    crawlaccept.HoldPhoneOnly,
			wantCodes:   []string{crawlaccept.ScamReasonPhoneOnly, crawlaccept.ScamReasonUserFlags + ":3"},
			wantFlagged: 3,
		},
		{
			name: "flag score caps at three reports",
			in: crawlaccept.ScamInput{
				Kind: "job", Title: "Accountant", Description: "Reconcile accounts and prepare monthly reports.",
				Source: neutral, UnresolvedScamFlags: 7,
			},
			wantScore: 60, wantVerdict: crawlaccept.ScamVerdictHold,
			wantCodes: []string{crawlaccept.ScamReasonUserFlags + ":7"}, wantFlagged: 7,
		},
		{
			name: "blocked source reputation is recorded",
			in: crawlaccept.ScamInput{
				Kind: "job", Title: "Cleaner", Description: "Pay Ksh 500 to apply for this cleaning job.",
				Source: blocked, UnresolvedScamFlags: 1,
			},
			wantScore: 60 + 25 + 20, wantVerdict: crawlaccept.ScamVerdictRemove,
			wantHold:    crawlaccept.HoldFee,
			wantCodes:   []string{crawlaccept.ScamReasonFee, crawlaccept.ScamReasonUserFlags + ":1", crawlaccept.ScamReasonSourceStatus},
			wantFlagged: 1,
		},
		{
			name: "quality flagged source reputation is recorded",
			in: crawlaccept.ScamInput{
				Kind: "job", Title: "Driver", Description: "Drive safely and keep the vehicle clean.",
				Source: badQuality, UnresolvedScamFlags: 2,
			},
			wantScore: 25 + 40, wantVerdict: crawlaccept.ScamVerdictHold,
			wantCodes:   []string{crawlaccept.ScamReasonUserFlags + ":2", crawlaccept.ScamReasonSourceQuality},
			wantFlagged: 2,
		},
		{
			name: "legitimate fee handling job is clean",
			in: crawlaccept.ScamInput{
				Kind: "job", Title: "Credit Officer", Description: "Compute and collect loan processing fees from borrowers.",
				Source: neutral,
			},
			wantScore: 0, wantVerdict: crawlaccept.ScamVerdictClean, wantCodes: []string{},
		},
		{
			name: "non-job is not text-screened",
			in: crawlaccept.ScamInput{
				Kind: "tender", Title: "Supply tender", Description: "Pay Ksh 500 for the tender document at our offices.",
				Source: neutral,
			},
			wantScore: 0, wantVerdict: crawlaccept.ScamVerdictClean, wantCodes: []string{},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := crawlaccept.ClassifyScam(tc.in)
			require.Equal(t, tc.wantScore, got.Score)
			require.Equal(t, tc.wantVerdict, got.Verdict)
			require.Equal(t, tc.wantHold, got.HoldReason)
			require.Equal(t, tc.wantFlagged, got.FlagCount)
			require.Equal(t, tc.wantCodes, crawlaccept.ScamReasonCodes(got), "reasons: %+v", got.Reasons)
			sum := 0
			for _, r := range got.Reasons {
				sum += r.Points
			}
			require.Equal(t, got.Score, sum, "reason points add up to the score")
		})
	}
}

func TestSourceReputationOf_AndHistoryCounts(t *testing.T) {
	src := &domain.Source{
		Status: domain.SourceActive, Informal: true, NeedsTuning: true,
		QualityValidated: 2, QualityFlagged: 8, HealthScore: 0.9,
	}
	src.ID = "src-1"
	rep := crawlaccept.SourceReputationOf(src)
	require.Equal(t, "src-1", rep.SourceID)
	require.True(t, rep.Informal)
	require.Equal(t, 15+25+10, mustScore(t, rep))

	rep.FlaggedListings = 5
	rep.RemovedListings = 3
	score, reasons := rep.Score()
	require.Equal(t, 15+25+10+20+25, score)
	codes := make([]string, 0, len(reasons))
	for _, r := range reasons {
		codes = append(codes, r.Code)
	}
	require.Equal(t, []string{
		crawlaccept.ScamReasonSourceInformal,
		crawlaccept.ScamReasonSourceQuality,
		crawlaccept.ScamReasonSourceTuning,
		crawlaccept.ScamReasonSourceRemoved,
		crawlaccept.ScamReasonSourceFlagged,
	}, codes)
}

func mustScore(t *testing.T, rep crawlaccept.SourceReputation) int {
	t.Helper()
	score, _ := rep.Score()
	return score
}

type scamFixture struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	Description string `json:"description"`
	Company     string `json:"company"`
	Informal    bool   `json:"informal"`
}

type scamFixtureFile struct {
	Version    int           `json:"version"`
	FeeAsking  []scamFixture `json:"fee_asking"`
	Legitimate []scamFixture `json:"legitimate"`
}

func loadScamFixtures(t *testing.T) scamFixtureFile {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "scam_fixtures.json"))
	require.NoError(t, err)
	var f scamFixtureFile
	require.NoError(t, json.Unmarshal(b, &f))
	require.NotEmpty(t, f.FeeAsking)
	require.NotEmpty(t, f.Legitimate)
	return f
}

func acceptFixture(t *testing.T, f scamFixture) string {
	t.Helper()
	src := testSource()
	src.Informal = f.Informal
	res := crawlaccept.Accept(crawlaccept.Input{
		Opp: domain.ExternalOpportunity{
			Kind:           "job",
			Title:          f.Title,
			IssuingEntity:  f.Company,
			Description:    f.Description,
			ApplyURL:       "https://board.example.com/ads/" + f.ID,
			AnchorLocation: &domain.Location{Country: "KE"},
		},
		Source: src,
		Kinds:  jobRegistry(t),
		Now:    func() time.Time { return time.Date(2027, 1, 2, 9, 0, 0, 0, time.UTC) },
	})
	require.Nil(t, res.Rejected, "fixture %s rejected: %+v", f.ID, res.Rejected)
	require.NotNil(t, res.Accepted)
	return res.Accepted.HoldReason
}

// Labelled fixture set for the proposed 95% fee-ask hold target. This is a
// deterministic fixture measurement, not a live-catalogue measurement.
func TestFeeAskingFixtureSet_RecallAndFalsePositiveSafeguards(t *testing.T) {
	fixtures := loadScamFixtures(t)
	held := 0
	for _, f := range fixtures.FeeAsking {
		t.Run("fee/"+f.ID, func(t *testing.T) {
			got := acceptFixture(t, f)
			require.Equal(t, crawlaccept.HoldFee, got, "fee-asking ad must be held")
			held++
		})
	}
	falsePositives := 0
	for _, f := range fixtures.Legitimate {
		t.Run("legit/"+f.ID, func(t *testing.T) {
			got := acceptFixture(t, f)
			require.Empty(t, got, "legitimate ad must not be held")
			if got != "" {
				falsePositives++
			}
		})
	}
	recall := float64(held) / float64(len(fixtures.FeeAsking))
	t.Logf("P2-04 fixture measurement: fee-asking held %d/%d (%.1f%%), false positives %d/%d (%.1f%%)",
		held, len(fixtures.FeeAsking), recall*100,
		falsePositives, len(fixtures.Legitimate), 100*float64(falsePositives)/float64(len(fixtures.Legitimate)))
	require.GreaterOrEqual(t, recall, 0.95, "proposed 95%% fee-ask hold target on the labelled fixture set")
	require.Zero(t, falsePositives, "legitimate fee-mentioning jobs must not be held")
}

func TestAccept_RecordsScamAssessmentForModerators(t *testing.T) {
	res := crawlaccept.Accept(crawlaccept.Input{
		Opp: domain.ExternalOpportunity{
			Kind: "job", Title: "Mpishi anahitajika",
			Description:    "Tunatafuta mpishi Nairobi. Lipa ada kabla ya usaili.",
			ApplyURL:       "https://board.example.com/ads/mpishi",
			AnchorLocation: &domain.Location{Country: "KE"},
		},
		Source: testSource(),
		Kinds:  jobRegistry(t),
		Now:    func() time.Time { return time.Date(2027, 1, 2, 9, 0, 0, 0, time.UTC) },
	})
	require.Nil(t, res.Rejected)
	require.Equal(t, crawlaccept.HoldFee, res.Accepted.HoldReason)
	_, public := res.Accepted.Attributes["hold_reason"]
	require.False(t, public)
	raw, ok := res.Accepted.Attributes[crawlaccept.ModerationAttr]
	require.True(t, ok, "moderation assessment is recorded internally")
	b, err := json.Marshal(raw)
	require.NoError(t, err)
	require.Contains(t, string(b), `"score":60`)
	require.Contains(t, string(b), `"verdict":"hold"`)
	require.Contains(t, string(b), `"code":"fee"`)
	require.Contains(t, string(b), `"assessed_at":"2027-01-02T09:00:00Z"`)
}

func TestAccept_DoesNotLetConnectorForgeModerationAssessment(t *testing.T) {
	res := crawlaccept.Accept(crawlaccept.Input{
		Opp: domain.ExternalOpportunity{
			Kind: "job", Title: "Accountant", IssuingEntity: "Acme",
			Description: "Reconcile accounts and prepare monthly reports for the branch.",
			ApplyURL:    "https://jobs.example.com/postings/acc-1",
			Attributes: map[string]any{
				crawlaccept.ModerationAttr: map[string]any{"assessment": map[string]any{"score": 999, "verdict": "clean"}},
			},
		},
		Source: testSource(),
		Kinds:  jobRegistry(t),
	})
	require.Nil(t, res.Rejected)
	require.NotContains(t, res.Accepted.Attributes, crawlaccept.ModerationAttr,
		"clean listing on a neutral source records no assessment; connector value is dropped")
}

func TestScamReasonStrings_AreDeterministicAndLegible(t *testing.T) {
	a := crawlaccept.ClassifyScam(crawlaccept.ScamInput{
		Kind: "job", Title: "Cleaner", Description: "Pay Ksh 500 to apply for this cleaning job.",
		Source: &domain.Source{Informal: true, Status: domain.SourceActive}, UnresolvedScamFlags: 1,
	})
	require.Equal(t, "moderation: scam classifier (score=95; fee,user_flags:1,source_informal)", crawlaccept.ScamRemovalReason(a))
	require.Equal(t, "moderation: scam flag threshold (flags=3; score=60)", crawlaccept.ScamFlagThresholdReason(
		crawlaccept.ClassifyScam(crawlaccept.ScamInput{Kind: "job", UnresolvedScamFlags: 3}), 3))
	require.True(t, strings.HasPrefix(crawlaccept.ScamRemovalReason(a), crawlaccept.ScamRemovalReasonPrefix))
}
