package domain

import (
	"encoding/json"
	"strings"
)

// Onboarding minimum: the keys GET /me/subscription reports in
// onboarding.missing. They name what the seeker must still tell us before
// matching can start, not database columns, so the UI can map each one to
// a question without knowing the schema.
const (
	// OnboardingNeedJob: no job wanted yet (no target job title and no
	// occupation picked from the list).
	OnboardingNeedJob = "target_job_title"
	// OnboardingNeedCountry: no country to look in (and not remote-only).
	OnboardingNeedCountry = "country"
)

// OnboardingMissing returns the minimum matching information the seeker
// has not given yet, in the order the onboarding flow asks for it. Empty
// means onboarding is complete. A CV is never required: a job title (or an
// occupation pick) plus a country is enough to build the match vector and
// filter by place, so seekers without a CV (cooks, watchmen, farm workers)
// complete onboarding the same way.
//
// A nil candidate (signed in, no job-seeker row yet) misses everything.
func (c *CandidateProfile) OnboardingMissing() []string {
	if c == nil {
		return []string{OnboardingNeedJob, OnboardingNeedCountry}
	}
	missing := []string{}
	if strings.TrimSpace(c.TargetJobTitle) == "" && len(SplitList(c.PreferredRoles)) == 0 {
		missing = append(missing, OnboardingNeedJob)
	}
	if len(SplitList(c.PreferredCountries)) == 0 && !containsFold(SplitList(c.PreferredRegions), "remote") {
		missing = append(missing, OnboardingNeedCountry)
	}
	return missing
}

// OnboardingComplete reports whether the seeker has given the minimum
// matching information (see OnboardingMissing).
func (c *CandidateProfile) OnboardingComplete() bool {
	return len(c.OnboardingMissing()) == 0
}

// SplitList decodes a list stored in one TEXT column. The onboarding
// submit used to write JSON arrays (`["KE"]`) while the profile hub writes
// comma-separated text (`KE, UG`); both are read here. Blank entries are
// dropped and the order is kept.
func SplitList(s string) []string {
	s = strings.TrimSpace(s)
	if s == "" || s == "[]" {
		return nil
	}
	var parts []string
	if strings.HasPrefix(s, "[") {
		if err := json.Unmarshal([]byte(s), &parts); err != nil {
			parts = strings.Split(strings.Trim(s, "[]"), ",")
		}
	} else {
		parts = strings.Split(s, ",")
	}
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.Trim(strings.TrimSpace(p), `"`); p != "" {
			out = append(out, p)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// JoinList is the comma-separated form SplitList and the profile hub read.
func JoinList(parts []string) string {
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return strings.Join(out, ", ")
}

func containsFold(list []string, want string) bool {
	for _, v := range list {
		if strings.EqualFold(strings.TrimSpace(v), want) {
			return true
		}
	}
	return false
}
