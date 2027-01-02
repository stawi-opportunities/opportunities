package emailinsight_eval

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	emailinsight "github.com/stawi-opportunities/opportunities/pkg/emailinsight"
)

func TestEmailInsightSyntheticFixtureEval(t *testing.T) {
	t.Parallel()
	samples := SyntheticSamples()
	require.GreaterOrEqual(t, len(samples), 300, "fixture corpus must cover at least 300 emails")
	for _, sample := range samples {
		require.Equal(t, "synthetic_fixture", sample.LabelSource)
		require.False(t, sample.HumanLabelled, "synthetic fixtures are never human-labelled samples")
	}
	report := emailinsight.EvaluateSamples(samples, emailinsight.DefaultKindThresholds())
	raw, err := json.MarshalIndent(report, "", "  ")
	require.NoError(t, err)
	t.Logf("SYNTHETIC FIXTURE ONLY (not a production measurement):\n%s", raw)

	require.Equal(t, len(samples), report.Samples)
	require.Zero(t, report.HumanLabelled)
	require.Equal(t, len(samples), report.LabelSources["synthetic_fixture"])
	require.GreaterOrEqual(t, report.InterviewPrecision, 0.90,
		"synthetic fixture must exercise the proposed interview precision gate")
	for _, kind := range []string{
		emailinsight.KindInterviewInvite, emailinsight.KindInterviewChange,
		emailinsight.KindInterviewCancel, emailinsight.KindOffer,
		emailinsight.KindRejection, emailinsight.KindAssessment,
		emailinsight.KindScreening, emailinsight.KindInfoRequest,
		emailinsight.KindAcknowledgement, emailinsight.KindRecruiterReply,
	} {
		metrics, ok := report.PerKind[kind]
		require.True(t, ok, "missing per-kind metrics for %s", kind)
		require.Greater(t, metrics.TrueTotal, 0, kind)
		require.Greater(t, metrics.Precision, 0.0, kind)
		require.Greater(t, metrics.Recall, 0.0, kind)
	}
	require.GreaterOrEqual(t, report.LinkAccuracy, 0.95, "fixture linking accuracy")
	require.Greater(t, report.LinkPrecision, 0.0)
	require.Greater(t, report.LinkRecall, 0.0)
}

func TestTuneKindThresholdsOnSyntheticFixture(t *testing.T) {
	t.Parallel()
	samples := SyntheticSamples()
	tuned := emailinsight.TuneKindThresholds(samples, 0.90)
	require.NotEmpty(t, tuned)
	report := emailinsight.EvaluateSamples(samples, tuned)
	for kind := range tuned {
		metrics, ok := report.PerKind[kind]
		require.True(t, ok, kind)
		require.GreaterOrEqual(t, metrics.Precision, 0.90, "tuned threshold should meet target precision for %s", kind)
		require.Greater(t, metrics.Recall, 0.0, kind)
	}
}

func TestLoadLabelledSamplesAndRealGate(t *testing.T) {
	path := strings.TrimSpace(os.Getenv("EMAIL_INSIGHT_LABELLED_SAMPLE"))
	if path == "" {
		t.Skip("real >=300 human-labelled email sample not available yet; set EMAIL_INSIGHT_LABELLED_SAMPLE to the JSONL described in tests/eval/emailinsight/README.md")
	}
	samples, err := emailinsight.LoadLabelledSamples(path)
	require.NoError(t, err)
	human := make([]emailinsight.LabelledSample, 0, len(samples))
	for _, sample := range samples {
		if sample.HumanLabelled && sample.LabelSource == "human" {
			human = append(human, sample)
		}
	}
	require.GreaterOrEqual(t, len(human), 300,
		"real P1-01 measurement needs at least 300 human-labelled emails")
	report := emailinsight.EvaluateSamples(human, emailinsight.DefaultKindThresholds())
	t.Logf("HUMAN-LABELLED SAMPLE (%d emails): %+v", report.Samples, report)
	require.GreaterOrEqual(t, report.InterviewPrecision, 0.90,
		"proposed Phase 1 exit: interview detection precision >= 90%% on the human-labelled sample")
}

func TestLabelledSampleJSONLRoundTrip(t *testing.T) {
	t.Parallel()
	samples := SyntheticSamples()[:3]
	dir := t.TempDir()
	path := filepath.Join(dir, "samples.jsonl")
	var b strings.Builder
	for _, sample := range samples {
		raw, err := json.Marshal(sample)
		require.NoError(t, err)
		b.Write(raw)
		b.WriteByte('\n')
	}
	require.NoError(t, os.WriteFile(path, []byte(b.String()), 0o600))
	loaded, err := emailinsight.LoadLabelledSamples(path)
	require.NoError(t, err)
	require.Len(t, loaded, len(samples))
	require.Equal(t, samples[0].ID, loaded[0].ID)
	require.Equal(t, samples[0].TrueKind, loaded[0].TrueKind)
}
