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
	if !names(c.TargetJobTitle) && !anyNames(SplitList(c.PreferredRoles)) {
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

// employmentTypes are the words the preference chat stores under job_types
// (and so preferred_roles) next to onboarding's occupations. They say how
// someone wants to work, not what job: never a job title, never the
// onboarding "job wanted".
var employmentTypes = map[string]bool{
	"full-time": true, "full time": true, "fulltime": true,
	"part-time": true, "part time": true, "parttime": true,
	"contract": true, "freelance": true, "temporary": true, "casual": true,
	"internship": true, "remote": true, "hybrid": true, "onsite": true, "on-site": true,
}

// IsEmploymentType reports whether s is an employment type ("Full-time",
// "Internship") rather than a job.
func IsEmploymentType(s string) bool {
	return employmentTypes[strings.ToLower(strings.TrimSpace(s))]
}

// names reports whether s names a job: not blank, not an employment type.
func names(s string) bool {
	return strings.TrimSpace(s) != "" && !IsEmploymentType(s)
}

func anyNames(list []string) bool {
	for _, s := range list {
		if names(s) {
			return true
		}
	}
	return false
}

// MergeList returns first followed by the entries of rest not already in
// it (case-insensitive), blanks dropped: a new answer goes in front without
// losing what the CV or the profile hub stored.
func MergeList(first, rest []string) []string {
	out := make([]string, 0, len(first)+len(rest))
	seen := map[string]bool{}
	for _, list := range [][]string{first, rest} {
		for _, s := range list {
			s = strings.TrimSpace(s)
			k := strings.ToLower(s)
			if s == "" || seen[k] {
				continue
			}
			seen[k] = true
			out = append(out, s)
		}
	}
	return out
}

func containsFold(list []string, want string) bool {
	for _, v := range list {
		if strings.EqualFold(strings.TrimSpace(v), want) {
			return true
		}
	}
	return false
}
