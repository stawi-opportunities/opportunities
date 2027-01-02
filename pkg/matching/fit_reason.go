package matching

import (
	"encoding/json"
	"strings"
)

// FallbackFitReason is the explicit, non-specific reason used when an older
// match has no persisted fit explanation. It claims only what matching itself
// did (compare the seeker's CV/profile and preferences with the listing); it
// never invents a qualification.
const FallbackFitReason = "Matches your CV and job preferences"

// MatchReason returns a non-empty, grounded one-line reason for a visible
// match. Preference order:
//  1. the matcher's one-line fit.why,
//  2. the structured explanation's summary,
//  3. FallbackFitReason.
func MatchReason(why string, exp *FitExplanation) string {
	if s := strings.TrimSpace(why); s != "" {
		return s
	}
	if exp != nil {
		if s := strings.TrimSpace(exp.Summary); s != "" {
			return s
		}
	}
	return FallbackFitReason
}

// DecodeFitExplanation decodes a persisted fit_explanation JSONB value,
// returning nil for absent/empty/invalid data.
func DecodeFitExplanation(raw []byte) *FitExplanation {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "{}" || trimmed == "null" {
		return nil
	}
	var exp FitExplanation
	if err := json.Unmarshal(raw, &exp); err != nil {
		return nil
	}
	if strings.TrimSpace(exp.Summary) == "" && len(exp.RequirementsMet) == 0 &&
		len(exp.Gaps) == 0 && exp.WhyNow.Reason == "" && exp.WhyNow.Explanation == "" && exp.ModelVersion == "" {
		return nil
	}
	return &exp
}

// FitFromMetadata extracts the persisted fit reason and structured
// explanation from candidate_matches.metadata (metadata.fit.why and
// metadata.fit.explanation). Missing pieces come back empty/nil.
func FitFromMetadata(metadata map[string]any) (string, *FitExplanation) {
	if metadata == nil {
		return "", nil
	}
	fit, _ := metadata["fit"].(map[string]any)
	if fit == nil {
		return "", nil
	}
	why, _ := fit["why"].(string)
	raw, ok := fit["explanation"]
	if !ok || raw == nil {
		return why, nil
	}
	encoded, err := json.Marshal(raw)
	if err != nil {
		return why, nil
	}
	return why, DecodeFitExplanation(encoded)
}
