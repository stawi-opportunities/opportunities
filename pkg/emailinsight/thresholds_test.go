package emailinsight

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestThresholdForKindUsesDefaultsOverridesAndFloor(t *testing.T) {
	t.Parallel()
	defaults := DefaultKindThresholds()
	require.Equal(t, 0.60, defaults[KindInterviewInvite])
	require.Equal(t, defaults[KindInterviewInvite], ThresholdForKind(KindInterviewInvite, nil, 0.45))
	require.Equal(t, 0.45, ThresholdForKind(KindUnrelated, nil, 0.45))
	require.Equal(t, 0.62, ThresholdForKind(KindOffer, nil, 0.50), "per-kind default wins over a lower floor")
	require.Equal(t, 0.80, ThresholdForKind(KindOffer, map[string]float64{KindOffer: 0.80}, 0.45))
	require.Equal(t, 0.90, ThresholdForKind(KindOffer, map[string]float64{KindOffer: 0.80}, 0.90),
		"global floor wins when higher than an override")

	worker := &Worker{MinConfidence: 0.45, KindThresholds: map[string]float64{KindAssessment: 0.75}}
	require.Equal(t, 0.75, worker.minConfidenceForKind(KindAssessment))
	require.Equal(t, 0.60, worker.minConfidenceForKind(KindInterviewInvite))
}
