package emailinsight

// DefaultKindThresholds are the proposed per-kind minimum classifier
// confidence values. They are lower bounds layered above the global
// MinConfidence floor: a signal is stored only when its confidence clears both.
// The values are fixture-tuned defaults awaiting the real >=300-email
// human-labelled calibration described in docs/ops/email-insight-eval.md.
var defaultKindThresholds = map[string]float64{
	KindAcknowledgement: 0.55,
	KindScreening:       0.55,
	KindInfoRequest:     0.55,
	KindAssessment:      0.58,
	KindInterviewInvite: 0.60,
	KindInterviewChange: 0.60,
	KindInterviewCancel: 0.62,
	KindOffer:           0.62,
	KindRejection:       0.58,
	KindRecruiterReply:  0.58,
}

// DefaultKindThresholds returns a copy of the proposed per-kind thresholds.
func DefaultKindThresholds() map[string]float64 {
	out := make(map[string]float64, len(defaultKindThresholds))
	for kind, threshold := range defaultKindThresholds {
		out[kind] = threshold
	}
	return out
}

// ThresholdForKind resolves the effective confidence threshold for one signal
// kind. Overrides win over defaults; the global floor always applies. Unknown
// or unrelated kinds use the floor.
func ThresholdForKind(kind string, overrides map[string]float64, floor float64) float64 {
	if floor < 0 {
		floor = 0
	}
	if floor == 0 {
		floor = 0.45
	}
	threshold := floor
	if kind == KindUnrelated || kind == "" {
		return floor
	}
	if value, ok := overrides[normaliseText(kind)]; ok && value > threshold {
		threshold = value
	} else if value, ok := defaultKindThresholds[normaliseText(kind)]; ok && value > threshold {
		threshold = value
	}
	return threshold
}

// MinConfidenceForKind exposes the worker's effective threshold for a kind.
func (w *Worker) minConfidenceForKind(kind string) float64 {
	var overrides map[string]float64
	if w != nil {
		overrides = w.KindThresholds
	}
	return ThresholdForKind(kind, overrides, w.minConfidence())
}
