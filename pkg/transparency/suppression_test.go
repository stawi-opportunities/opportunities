package transparency

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestBuildSnapshotSmallGroupSuppression(t *testing.T) {
	t.Parallel()
	generatedAt := time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)

	tests := []struct {
		name      string
		raw       RawAggregate
		threshold int64
		wantSnap  func(t *testing.T, s Snapshot)
	}{
		{
			name: "withholds every small cell and does not leak through totals",
			raw: RawAggregate{
				Interviews:                OutcomeRaw{ATSReported: 2, Corroborated: 3, EmailOnly: 1},
				Hires:                     OutcomeRaw{ATSReported: 5, Corroborated: 0, EmailOnly: 0},
				InterviewTimingSamples:    7,
				MedianTimeToInterviewDays: 4.5,
				PaidCheckouts:             20,
				RefundedCheckouts:         2,
				ScamListingsRemoved:       4,
			},
			threshold: 5,
			wantSnap: func(t *testing.T, s Snapshot) {
				require.True(t, s.Interviews.ATSConfirmed.Suppressed)
				require.True(t, s.Interviews.TwoSourceVerified.Suppressed)
				require.True(t, s.Interviews.EmailOnly.Suppressed)
				require.Nil(t, s.Interviews.ATSConfirmed.Value)
				require.Nil(t, s.Interviews.TwoSourceVerified.Value)
				require.Nil(t, s.Interviews.EmailOnly.Value)
				require.True(t, s.MedianTimeToInterviewDays.Suppressed, "timing is withheld with the suppressed headline")

				require.True(t, s.Hires.ATSConfirmed.Published())
				require.EqualValues(t, 5, *s.Hires.ATSConfirmed.Value)
				require.True(t, s.Hires.TwoSourceVerified.Published())
				require.EqualValues(t, 0, *s.Hires.TwoSourceVerified.Value)
				require.True(t, s.Hires.EmailOnly.Published())
				require.EqualValues(t, 0, *s.Hires.EmailOnly.Value)

				require.True(t, s.Refunds.PaidCheckouts.Published())
				require.EqualValues(t, 20, *s.Refunds.PaidCheckouts.Value)
				require.True(t, s.Refunds.Refunded.Suppressed)
				require.True(t, s.Refunds.Rate.Suppressed)

				require.True(t, s.ScamListingsRemoved.Suppressed)
			},
		},
		{
			name: "complementary suppression hides ATS-confirmed when ATS-only is small",
			raw: RawAggregate{
				Interviews:                OutcomeRaw{ATSReported: 2, Corroborated: 6, EmailOnly: 0},
				InterviewTimingSamples:    8,
				MedianTimeToInterviewDays: 3.25,
			},
			threshold: 5,
			wantSnap: func(t *testing.T, s Snapshot) {
				require.True(t, s.Interviews.ATSConfirmed.Suppressed,
					"total 8 minus two-source 6 would reveal the 2 ATS-only cell")
				require.True(t, s.Interviews.TwoSourceVerified.Published())
				require.EqualValues(t, 6, *s.Interviews.TwoSourceVerified.Value)
				require.True(t, s.Interviews.EmailOnly.Published())
				require.EqualValues(t, 0, *s.Interviews.EmailOnly.Value)
				require.True(t, s.MedianTimeToInterviewDays.Suppressed)
				// No paid checkouts at all is withheld (no basis for a rate).
				require.True(t, s.Refunds.PaidCheckouts.Suppressed)
				require.True(t, s.Refunds.Refunded.Suppressed)
				require.True(t, s.Refunds.Rate.Suppressed)
				require.True(t, s.ScamListingsRemoved.Published())
				require.EqualValues(t, 0, *s.ScamListingsRemoved.Value)
			},
		},
		{
			name: "publishes publishable counts, median, refund rate and zero refunds",
			raw: RawAggregate{
				Interviews:                OutcomeRaw{ATSReported: 10, Corroborated: 10, EmailOnly: 6},
				Hires:                     OutcomeRaw{ATSReported: 10, Corroborated: 0, EmailOnly: 0},
				InterviewTimingSamples:    20,
				MedianTimeToInterviewDays: 7.125,
				PaidCheckouts:             10,
				RefundedCheckouts:         0,
				ScamListingsRemoved:       7,
			},
			threshold: 5,
			wantSnap: func(t *testing.T, s Snapshot) {
				require.EqualValues(t, 20, *s.Interviews.ATSConfirmed.Value)
				require.EqualValues(t, 10, *s.Interviews.TwoSourceVerified.Value)
				require.EqualValues(t, 6, *s.Interviews.EmailOnly.Value)
				require.InDelta(t, 7.13, *s.MedianTimeToInterviewDays.Value, 1e-9)
				require.EqualValues(t, 10, *s.Hires.ATSConfirmed.Value)
				require.EqualValues(t, 0, *s.Hires.TwoSourceVerified.Value)
				require.EqualValues(t, 10, *s.Refunds.PaidCheckouts.Value)
				require.EqualValues(t, 0, *s.Refunds.Refunded.Value)
				require.True(t, s.Refunds.Rate.Published())
				require.InDelta(t, 0.0, *s.Refunds.Rate.Value, 1e-9)
				require.EqualValues(t, 7, *s.ScamListingsRemoved.Value)
			},
		},
		{
			name: "withholds refund rate when the paid basis is below k",
			raw: RawAggregate{
				PaidCheckouts:     4,
				RefundedCheckouts: 0,
			},
			threshold: 5,
			wantSnap: func(t *testing.T, s Snapshot) {
				require.True(t, s.Refunds.PaidCheckouts.Suppressed)
				require.True(t, s.Refunds.Refunded.Suppressed)
				require.True(t, s.Refunds.Rate.Suppressed)
			},
		},
		{
			name: "publishes refund rate at the threshold",
			raw: RawAggregate{
				PaidCheckouts:     10,
				RefundedCheckouts: 3,
			},
			threshold: 3,
			wantSnap: func(t *testing.T, s Snapshot) {
				require.EqualValues(t, 10, *s.Refunds.PaidCheckouts.Value)
				require.EqualValues(t, 3, *s.Refunds.Refunded.Value)
				require.True(t, s.Refunds.Rate.Published())
				require.InDelta(t, 0.3, *s.Refunds.Rate.Value, 1e-9)
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			snap := BuildSnapshot(tc.raw, generatedAt.Format("2006-01-02"), generatedAt, 30, tc.threshold)
			require.Equal(t, "2027-01-02", snap.SnapshotDate)
			require.Equal(t, generatedAt, snap.GeneratedAt)
			require.Equal(t, 30, snap.WindowDays)
			require.Equal(t, generatedAt.Add(-30*24*time.Hour), snap.WindowStart)
			require.Equal(t, tc.threshold, snap.SuppressionThreshold)
			tc.wantSnap(t, snap)
		})
	}
}

func TestBuildSnapshotDefaultsAndSuppressedJSONOmitsValue(t *testing.T) {
	t.Parallel()
	generatedAt := time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)
	snap := BuildSnapshot(RawAggregate{
		Interviews: OutcomeRaw{ATSReported: 1},
		Hires:      OutcomeRaw{ATSReported: 2, Corroborated: 3},
	}, "2027-01-02", generatedAt, 0, 0)
	// Invalid window/threshold fall back to the conservative defaults.
	require.Equal(t, DefaultWindowDays, snap.WindowDays)
	require.Equal(t, DefaultSuppressionThreshold, snap.SuppressionThreshold)
	require.True(t, snap.Interviews.ATSConfirmed.Suppressed)
	require.True(t, snap.Interviews.TwoSourceVerified.Published(), "zero is published as 0")
	require.True(t, snap.Hires.ATSConfirmed.Suppressed)

	body, err := json.Marshal(snap)
	require.NoError(t, err)
	var decoded struct {
		Interviews struct {
			ATSConfirmed      map[string]any `json:"ats_confirmed"`
			TwoSourceVerified map[string]any `json:"two_source_verified"`
		} `json:"interviews"`
		Hires struct {
			ATSConfirmed      map[string]any `json:"ats_confirmed"`
			TwoSourceVerified map[string]any `json:"two_source_verified"`
		} `json:"hires"`
	}
	require.NoError(t, json.Unmarshal(body, &decoded))
	require.Equal(t, map[string]any{"suppressed": true}, decoded.Interviews.ATSConfirmed)
	require.Equal(t, map[string]any{"value": float64(0), "suppressed": false}, decoded.Interviews.TwoSourceVerified)
	// ATS 2 is below k, corroborated 3 is below k: every non-zero cell is
	// withheld, and no raw "value" key appears.
	require.Equal(t, map[string]any{"suppressed": true}, decoded.Hires.ATSConfirmed)
	require.Equal(t, map[string]any{"suppressed": true}, decoded.Hires.TwoSourceVerified)

	// A published zero includes value: 0 explicitly.
	published := BuildSnapshot(RawAggregate{}, "2027-01-02", generatedAt, 30, 5)
	require.True(t, published.Interviews.ATSConfirmed.Published())
	require.EqualValues(t, 0, *published.Interviews.ATSConfirmed.Value)
}
