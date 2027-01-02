package emailinsight

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"
)

// LabelledSample is one email in an evaluation sample. Real labelled samples
// must set HumanLabelled=true and LabelSource="human"; synthetic fixture
// samples must set LabelSource="synthetic_fixture" and never be reported as a
// real production measurement. Email bodies and raw sender addresses are not
// part of the sample format: only derived metadata and labels are stored.
type LabelledSample struct {
	ID                       string                `json:"id"`
	LabelSource              string                `json:"label_source"`
	HumanLabelled            bool                  `json:"human_labelled"`
	PredictedKind            string                `json:"predicted_kind"`
	PredictedConfidence      float64               `json:"predicted_confidence"`
	PredictedApplicationID   string                `json:"predicted_application_id,omitempty"`
	TrueKind                 string                `json:"true_kind"`
	TrueRelevant             bool                  `json:"true_relevant"`
	TrueApplicationID        string                `json:"true_application_id,omitempty"`
	Email                    LabelledEmail         `json:"email"`
	Applications             []LabelledApplication `json:"applications"`
	ThreadLinkedApplications []string              `json:"thread_linked_applications,omitempty"`
}

// LabelledEmail is the bounded metadata used by the classifier-threshold and
// deterministic-linking evaluation. FromDomain is derived metadata; raw
// addresses and bodies are deliberately absent.
type LabelledEmail struct {
	FromDomain string    `json:"from_domain"`
	ThreadID   string    `json:"thread_id,omitempty"`
	Subject    string    `json:"subject"`
	Role       string    `json:"role,omitempty"`
	Employer   string    `json:"employer,omitempty"`
	ReceivedAt time.Time `json:"received_at"`
}

// LabelledApplication mirrors the candidate application card used for linking.
type LabelledApplication struct {
	ApplicationID string    `json:"application_id"`
	OpportunityID string    `json:"opportunity_id"`
	Title         string    `json:"title"`
	Employer      string    `json:"employer"`
	JobURL        string    `json:"job_url,omitempty"`
	ApplyURL      string    `json:"apply_url,omitempty"`
	Source        string    `json:"source,omitempty"`
	JobSource     string    `json:"job_source,omitempty"`
	AppliedAt     time.Time `json:"applied_at"`
}

// CandidateApplication converts a labelled application into the linker card.
func (a LabelledApplication) CandidateApplication() CandidateApplication {
	return CandidateApplication{
		ApplicationID: a.ApplicationID,
		OpportunityID: a.OpportunityID,
		Title:         a.Title,
		Employer:      a.Employer,
		JobURL:        a.JobURL,
		ApplyURL:      a.ApplyURL,
		Source:        a.Source,
		JobSource:     a.JobSource,
		AppliedAt:     a.AppliedAt,
	}
}

// KindMetrics reports precision and recall for one signal kind after applying
// the per-kind confidence thresholds.
type KindMetrics struct {
	Kind           string  `json:"kind"`
	TrueTotal      int     `json:"true_total"`
	PredictedTotal int     `json:"predicted_total"`
	TruePositives  int     `json:"true_positives"`
	FalsePositives int     `json:"false_positives"`
	FalseNegatives int     `json:"false_negatives"`
	Precision      float64 `json:"precision"`
	Recall         float64 `json:"recall"`
}

// EvaluationReport is the reproducible output of EvaluateSamples.
type EvaluationReport struct {
	Samples       int                    `json:"samples"`
	HumanLabelled int                    `json:"human_labelled"`
	LabelSources  map[string]int         `json:"label_sources"`
	Thresholds    map[string]float64     `json:"thresholds"`
	PerKind       map[string]KindMetrics `json:"per_kind"`

	InterviewTruePositives  int     `json:"interview_true_positives"`
	InterviewFalsePositives int     `json:"interview_false_positives"`
	InterviewFalseNegatives int     `json:"interview_false_negatives"`
	InterviewPrecision      float64 `json:"interview_precision"`
	InterviewRecall         float64 `json:"interview_recall"`

	LinkTotal         int     `json:"link_total"`
	LinkCorrect       int     `json:"link_correct"`
	LinkTruePositives int     `json:"link_true_positives"`
	LinkFalsePositive int     `json:"link_false_positives"`
	LinkFalseNegative int     `json:"link_false_negatives"`
	LinkPrecision     float64 `json:"link_precision"`
	LinkRecall        float64 `json:"link_recall"`
	LinkAccuracy      float64 `json:"link_accuracy"`
}

var interviewKinds = map[string]struct{}{
	KindInterviewInvite: {},
	KindInterviewChange: {},
	KindInterviewCancel: {},
}

// EvaluateSamples applies per-kind confidence thresholds to the predicted
// labels, compares them with the true labels, and evaluates deterministic
// application linking against each sample's expected link. It never invents
// missing labels: every sample is counted.
func EvaluateSamples(samples []LabelledSample, thresholds map[string]float64) EvaluationReport {
	report := EvaluationReport{
		Samples:      len(samples),
		LabelSources: map[string]int{},
		Thresholds:   map[string]float64{},
		PerKind:      map[string]KindMetrics{},
	}
	for _, kind := range append([]string{KindUnrelated}, allSignalKinds()...) {
		report.Thresholds[kind] = ThresholdForKind(kind, thresholds, 0)
	}
	kindCounts := map[string]*KindMetrics{}
	getKind := func(kind string) *KindMetrics {
		if m, ok := kindCounts[kind]; ok {
			return m
		}
		m := &KindMetrics{Kind: kind}
		kindCounts[kind] = m
		return m
	}
	for _, sample := range samples {
		source := strings.TrimSpace(sample.LabelSource)
		if source == "" {
			source = "unknown"
		}
		report.LabelSources[source]++
		if sample.HumanLabelled {
			report.HumanLabelled++
		}

		trueKind := normalizeKind(sample.TrueKind)
		if strings.TrimSpace(sample.TrueKind) == "" {
			trueKind = KindUnrelated
		}
		predictedKind := normalizeKind(sample.PredictedKind)
		acceptedKind := ""
		if predictedKind != KindUnrelated && predictedKind != "" {
			threshold := ThresholdForKind(predictedKind, thresholds, 0)
			if sample.PredictedConfidence >= threshold {
				acceptedKind = predictedKind
			}
		}

		if trueKind != KindUnrelated {
			m := getKind(trueKind)
			m.TrueTotal++
			if acceptedKind == trueKind {
				m.TruePositives++
			} else {
				m.FalseNegatives++
			}
			if _, isInterview := interviewKinds[trueKind]; isInterview {
				if acceptedKind == trueKind {
					report.InterviewTruePositives++
				} else {
					report.InterviewFalseNegatives++
				}
			}
		}
		if acceptedKind != "" {
			m := getKind(acceptedKind)
			m.PredictedTotal++
			if acceptedKind != trueKind || trueKind == KindUnrelated {
				m.FalsePositives++
			}
			if _, isInterview := interviewKinds[acceptedKind]; isInterview {
				if trueKind != acceptedKind {
					report.InterviewFalsePositives++
				}
			}
		}

		apps := make([]CandidateApplication, 0, len(sample.Applications))
		for _, app := range sample.Applications {
			apps = append(apps, app.CandidateApplication())
		}
		link := ResolveApplicationLink(LinkInput{
			Applications:             apps,
			SenderDomain:             sample.Email.FromDomain,
			ThreadID:                 sample.Email.ThreadID,
			ThreadLinkedApplications: sample.ThreadLinkedApplications,
			LLMApplicationID:         sample.PredictedApplicationID,
			EmailRole:                sample.Email.Role,
			EmailEmployer:            sample.Email.Employer,
			Subject:                  sample.Email.Subject,
			ReceivedAt:               sample.Email.ReceivedAt,
		})
		report.LinkTotal++
		switch {
		case sample.TrueApplicationID == "" && link.ApplicationID == "":
			report.LinkCorrect++
		case sample.TrueApplicationID == "" && link.ApplicationID != "":
			report.LinkFalsePositive++
		case sample.TrueApplicationID != "" && link.ApplicationID == sample.TrueApplicationID:
			report.LinkCorrect++
			report.LinkTruePositives++
		case sample.TrueApplicationID != "" && link.ApplicationID == "":
			report.LinkFalseNegative++
		default:
			report.LinkFalsePositive++
			report.LinkFalseNegative++
		}
	}
	for kind, m := range kindCounts {
		m.Precision = ratio(m.TruePositives, m.TruePositives+m.FalsePositives)
		m.Recall = ratio(m.TruePositives, m.TruePositives+m.FalseNegatives)
		report.PerKind[kind] = *m
	}
	report.InterviewPrecision = ratio(report.InterviewTruePositives, report.InterviewTruePositives+report.InterviewFalsePositives)
	report.InterviewRecall = ratio(report.InterviewTruePositives, report.InterviewTruePositives+report.InterviewFalseNegatives)
	report.LinkPrecision = ratio(report.LinkTruePositives, report.LinkTruePositives+report.LinkFalsePositive)
	report.LinkRecall = ratio(report.LinkTruePositives, report.LinkTruePositives+report.LinkFalseNegative)
	report.LinkAccuracy = ratio(report.LinkCorrect, report.LinkTotal)
	return report
}

func ratio(numerator, denominator int) float64 {
	if denominator <= 0 {
		return 0
	}
	return round4(float64(numerator) / float64(denominator))
}

func allSignalKinds() []string {
	return []string{
		KindAcknowledgement, KindScreening, KindInfoRequest, KindAssessment,
		KindInterviewInvite, KindInterviewChange, KindInterviewCancel,
		KindOffer, KindRejection, KindRecruiterReply,
	}
}

// TuneKindThresholds sweeps the labelled predictions and picks, per kind, the
// lowest-confidence threshold that reaches targetPrecision while keeping the
// most true positives (highest recall). Ties prefer the lower threshold.
// It is a calibration aid only; do not treat fixture-tuned values as
// production measurements.
func TuneKindThresholds(samples []LabelledSample, targetPrecision float64) map[string]float64 {
	type prediction struct {
		confidence float64
		correct    bool
	}
	preds := map[string][]prediction{}
	trueTotals := map[string]int{}
	for _, sample := range samples {
		trueKind := normalizeKind(sample.TrueKind)
		if trueKind == "" {
			trueKind = KindUnrelated
		}
		predicted := normalizeKind(sample.PredictedKind)
		if trueKind != KindUnrelated {
			trueTotals[trueKind]++
		}
		if predicted != "" && predicted != KindUnrelated {
			preds[predicted] = append(preds[predicted], prediction{
				confidence: sample.PredictedConfidence,
				correct:    trueKind == predicted,
			})
		}
	}
	out := map[string]float64{}
	for kind, list := range preds {
		if len(list) == 0 {
			continue
		}
		sort.Slice(list, func(i, j int) bool { return list[i].confidence > list[j].confidence })
		candidates := make([]float64, 0, len(list))
		for _, p := range list {
			candidates = append(candidates, p.confidence)
		}
		sort.Float64s(candidates)
		bestThreshold := 0.0
		bestTP := -1
		bestRecall := -1.0
		for _, threshold := range candidates {
			tp, fp := 0, 0
			for _, p := range list {
				if p.confidence < threshold {
					continue
				}
				if p.correct {
					tp++
				} else {
					fp++
				}
			}
			if tp == 0 {
				continue
			}
			precision := float64(tp) / float64(tp+fp)
			if precision+1e-9 < targetPrecision {
				continue
			}
			recall := float64(tp) / float64(trueTotals[kind])
			if tp > bestTP || (tp == bestTP && recall > bestRecall+1e-9) {
				bestTP = tp
				bestRecall = recall
				bestThreshold = threshold
			}
		}
		if bestTP > 0 {
			out[kind] = round4(bestThreshold)
		}
	}
	return out
}

// LoadLabelledSamples reads one JSON sample per line. Blank lines are ignored.
func LoadLabelledSamples(path string) ([]LabelledSample, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("emailinsight eval: open samples: %w", err)
	}
	defer func() { _ = f.Close() }()
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64*1024), 2*1024*1024)
	out := make([]LabelledSample, 0)
	line := 0
	for scanner.Scan() {
		line++
		raw := strings.TrimSpace(scanner.Text())
		if raw == "" || strings.HasPrefix(raw, "#") {
			continue
		}
		var sample LabelledSample
		if err := json.Unmarshal([]byte(raw), &sample); err != nil {
			return nil, fmt.Errorf("emailinsight eval: samples line %d: %w", line, err)
		}
		if strings.TrimSpace(sample.ID) == "" {
			return nil, errors.New("emailinsight eval: sample line " + fmt.Sprint(line) + " has no id")
		}
		out = append(out, sample)
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("emailinsight eval: scan samples: %w", err)
	}
	return out, nil
}
