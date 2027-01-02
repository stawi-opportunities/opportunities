package crawlaccept

import (
	"fmt"
	"strings"
	"time"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
)

// ModerationAttr is the internal opportunities.attributes key the scam
// classifier stores its assessment and removal record in. It is stripped from
// public responses (apps/api publicAttributes) and from public feeds; admin
// review reads it through the opportunity detail.
const ModerationAttr = "moderation"

// Scam verdicts: the deterministic outcome of the classifier for a listing.
const (
	// ScamVerdictClean: no signal reached the hold or removal threshold.
	ScamVerdictClean = "clean"
	// ScamVerdictHold: a signal reached the review threshold; moderators should
	// see it before or after publishing.
	ScamVerdictHold = "hold"
	// ScamVerdictRemove: the combined evidence is strong enough to remove a
	// live listing without waiting for a moderator, while keeping the reasons
	// on the record for review.
	ScamVerdictRemove = "remove"
)

// Scoring weights. They are deliberately fixed and public (explainable): no
// model, randomness or inferred policy. Tests assert scores and reason codes.
const (
	ScamFeePoints       = 60
	ScamMLMPoints       = 70
	ScamPhoneOnlyPoints = 35
	// ScamFlagPoints is added per distinct unresolved scam flag, capped at
	// FlagAutoActionThreshold flags (three flags already hide a listing).
	ScamFlagPoints    = 20
	ScamMaxFlagCount  = 3
	ScamMaxFlagPoints = ScamMaxFlagCount * ScamFlagPoints
	// ScamRemoveScore is the score at which a flagged live listing is removed
	// by the classifier. It needs corroboration: a fee ad from an informal
	// source plus one report (60+15+20=95), a fee ad on a neutral source plus
	// two reports (60+40=100), or a pyramid ad plus one report (70+20=90).
	ScamRemoveScore = 90
	// ScamHoldScore is the score at which the assessment is a review signal
	// rather than clean.
	ScamHoldScore = 35
)

// Scam reason codes. Text codes reuse the existing hold reasons.
const (
	ScamReasonFee             = HoldFee
	ScamReasonMLM             = HoldMLM
	ScamReasonPhoneOnly       = HoldPhoneOnly
	ScamReasonUserFlags       = "user_flags"
	ScamReasonSourceStatus    = "source_status"
	ScamReasonSourceInformal  = "source_informal"
	ScamReasonSourceQuality   = "source_quality_flagged"
	ScamReasonSourceTuning    = "source_needs_tuning"
	ScamReasonSourceFlagged   = "source_flagged_listings"
	ScamReasonSourceRemoved   = "source_removed_listings"
	ScamRemovalReasonPrefix   = "moderation: scam classifier"
	ScamThresholdReasonPrefix = "moderation: scam flag threshold"
)

// ScamReason is one explainable contribution to a ScamAssessment score.
type ScamReason struct {
	Code   string `json:"code"`
	Detail string `json:"detail"`
	Points int    `json:"points"`
}

// SourceReputation is the source-side input to the classifier, captured at
// crawl accept time and/or refreshed from catalogue flag history. Zero values
// mean unknown/neutral: they contribute no points.
type SourceReputation struct {
	SourceID         string  `json:"source_id,omitempty"`
	Informal         bool    `json:"informal,omitempty"`
	Status           string  `json:"status,omitempty"`
	HealthScore      float64 `json:"health_score,omitempty"`
	QualityValidated int     `json:"quality_validated,omitempty"`
	QualityFlagged   int     `json:"quality_flagged,omitempty"`
	NeedsTuning      bool    `json:"needs_tuning,omitempty"`
	// FlaggedListings and RemovedListings are catalogue history counts for
	// other listings of the same source (computed by moderation from the
	// product database; zero at crawl accept time).
	FlaggedListings int `json:"flagged_listings,omitempty"`
	RemovedListings int `json:"removed_listings,omitempty"`
}

// SourceReputationOf reads the reputation fields available on a crawled
// source row. A nil source is neutral.
func SourceReputationOf(src *domain.Source) SourceReputation {
	if src == nil {
		return SourceReputation{}
	}
	return SourceReputation{
		SourceID:         src.ID,
		Informal:         src.Informal,
		Status:           string(src.Status),
		HealthScore:      src.HealthScore,
		QualityValidated: src.QualityValidated,
		QualityFlagged:   src.QualityFlagged,
		NeedsTuning:      src.NeedsTuning,
	}
}

// Score returns the deterministic reputation contribution and its reasons.
func (r SourceReputation) Score() (int, []ScamReason) {
	score := 0
	reasons := make([]ScamReason, 0, 4)
	add := func(code, detail string, points int) {
		score += points
		reasons = append(reasons, ScamReason{Code: code, Detail: detail, Points: points})
	}

	switch domain.SourceStatus(r.Status) {
	case domain.SourceBlocked, domain.SourceDisabled, domain.SourceRejected:
		add(ScamReasonSourceStatus, "source status is "+r.Status, 25)
	case domain.SourcePaused, domain.SourceDegraded, domain.SourcePending, domain.SourceVerifying:
		add(ScamReasonSourceStatus, "source status is "+r.Status, 10)
	}
	if r.Informal {
		add(ScamReasonSourceInformal, "informal classifieds source", 15)
	}
	if total := r.QualityValidated + r.QualityFlagged; total >= 5 && r.QualityFlagged > 0 {
		ratio := float64(r.QualityFlagged) / float64(total)
		switch {
		case ratio >= 0.5:
			add(ScamReasonSourceQuality, fmt.Sprintf("source quality flagged %d of %d listings", r.QualityFlagged, total), 25)
		case ratio >= 0.25:
			add(ScamReasonSourceQuality, fmt.Sprintf("source quality flagged %d of %d listings", r.QualityFlagged, total), 15)
		}
	}
	if r.NeedsTuning {
		add(ScamReasonSourceTuning, "source flagged for tuning", 10)
	}
	switch {
	case r.RemovedListings >= 3:
		add(ScamReasonSourceRemoved, fmt.Sprintf("source has %d removed scam listings", r.RemovedListings), 25)
	case r.RemovedListings >= 1:
		add(ScamReasonSourceRemoved, fmt.Sprintf("source has %d removed scam listings", r.RemovedListings), 15)
	}
	switch {
	case r.FlaggedListings >= 5:
		add(ScamReasonSourceFlagged, fmt.Sprintf("source has %d flagged listings", r.FlaggedListings), 20)
	case r.FlaggedListings >= 2:
		add(ScamReasonSourceFlagged, fmt.Sprintf("source has %d flagged listings", r.FlaggedListings), 10)
	case r.FlaggedListings >= 1:
		add(ScamReasonSourceFlagged, fmt.Sprintf("source has %d flagged listings", r.FlaggedListings), 5)
	}
	return score, reasons
}

// ScamInput is one listing plus its source and report context.
type ScamInput struct {
	Kind                string
	Title               string
	Description         string
	Company             string
	Source              *domain.Source
	Reputation          SourceReputation
	UnresolvedScamFlags int
}

// ScamAssessment is the deterministic classifier output recorded on every
// held or removed listing and returned by moderation actions.
type ScamAssessment struct {
	Score            int               `json:"score"`
	Verdict          string            `json:"verdict"`
	HoldReason       string            `json:"hold_reason,omitempty"`
	Reasons          []ScamReason      `json:"reasons,omitempty"`
	FlagCount        int               `json:"flag_count,omitempty"`
	SourceReputation *SourceReputation `json:"source_reputation,omitempty"`
	// AssessedAt is set by the caller that persists the assessment; the pure
	// classifier leaves it empty so inputs deterministically produce outputs.
	AssessedAt string `json:"assessed_at,omitempty"`
}

// ClassifyScam combines text-hold regex signals (pkg/crawlaccept/hold.go),
// unresolved user scam flags, and source reputation into an explainable
// score. It is pure and deterministic.
func ClassifyScam(in ScamInput) ScamAssessment {
	rep := in.Reputation
	if in.Source != nil {
		srcRep := SourceReputationOf(in.Source)
		srcRep.FlaggedListings = rep.FlaggedListings
		srcRep.RemovedListings = rep.RemovedListings
		rep = srcRep
	}

	score := 0
	reasons := make([]ScamReason, 0, 8)
	add := func(code, detail string, points int) {
		score += points
		reasons = append(reasons, ScamReason{Code: code, Detail: detail, Points: points})
	}

	holdReason := ""
	if in.Kind == "" || in.Kind == "job" {
		for _, signal := range textHoldSignals(in.Title, in.Description) {
			switch signal {
			case HoldFee:
				add(ScamReasonFee, "asks the applicant to pay", ScamFeePoints)
			case HoldMLM:
				add(ScamReasonMLM, "pyramid or network-marketing recruitment", ScamMLMPoints)
			case HoldPhoneOnly:
				add(ScamReasonPhoneOnly, "no job details beyond a phone number", ScamPhoneOnlyPoints)
			}
			if holdReason == "" {
				holdReason = signal
			}
		}
	}

	flags := max(in.UnresolvedScamFlags, 0)
	if flags > 0 {
		points := min(flags, ScamMaxFlagCount) * ScamFlagPoints
		detail := fmt.Sprintf("%d unresolved scam flag(s)", flags)
		add(ScamReasonUserFlags, detail, points)
	}

	repScore, repReasons := rep.Score()
	score += repScore
	reasons = append(reasons, repReasons...)

	verdict := ScamVerdictClean
	if score >= ScamRemoveScore {
		verdict = ScamVerdictRemove
	} else if score >= ScamHoldScore || holdReason != "" {
		verdict = ScamVerdictHold
	}

	var repPtr *SourceReputation
	if rep != (SourceReputation{}) {
		copied := rep
		repPtr = &copied
	}
	return ScamAssessment{
		Score:            score,
		Verdict:          verdict,
		HoldReason:       holdReason,
		Reasons:          reasons,
		FlagCount:        flags,
		SourceReputation: repPtr,
	}
}

// ScamReasonCodes returns the reason codes of an assessment in deterministic
// order, with the flag count attached to the user_flags code.
func ScamReasonCodes(a ScamAssessment) []string {
	out := make([]string, 0, len(a.Reasons))
	for _, r := range a.Reasons {
		code := r.Code
		if r.Code == ScamReasonUserFlags {
			code = fmt.Sprintf("%s:%d", r.Code, a.FlagCount)
		}
		out = append(out, code)
	}
	return out
}

// ScamRemovalReason is the deterministic hidden_reason for a classifier
// removal, visible to moderators in the review surfaces.
func ScamRemovalReason(a ScamAssessment) string {
	codes := ScamReasonCodes(a)
	summary := strings.Join(codes, ",")
	if summary == "" {
		summary = "signals"
	}
	return fmt.Sprintf("%s (score=%d; %s)", ScamRemovalReasonPrefix, a.Score, summary)
}

// ScamFlagThresholdReason is the deterministic hidden_reason for the legacy
// three-flag threshold, with the classifier score attached.
func ScamFlagThresholdReason(a ScamAssessment, flags int) string {
	return fmt.Sprintf("%s (flags=%d; score=%d)", ScamThresholdReasonPrefix, flags, a.Score)
}

// textHoldSignals returns every scam text signal found in a job ad, in
// priority order (fee, mlm, phone_only). It shares the regex rules with
// HoldReason.
func textHoldSignals(title, description string) []string {
	paras := paragraphs(title + "\n\n" + description)
	var out []string
	for _, p := range paras {
		if asksFee(p) {
			out = append(out, HoldFee)
			break
		}
	}
	for _, p := range paras {
		if mlmRe.MatchString(p) {
			out = append(out, HoldMLM)
			break
		}
	}
	if onlyPhone(stripTags(description)) {
		out = append(out, HoldPhoneOnly)
	}
	return out
}

// sourceScreensScam reports whether a source/company is in the scam-screened
// population: informal boards, employerless ads, and sources whose reputation
// already raises a risk signal. A named company on a neutral board is not
// content-held for merely mentioning a fee (a credit officer's job).
func sourceScreensScam(src *domain.Source, company string) bool {
	if domain.PlaceholderEmployer(domain.EmployerKey(company)) {
		return true
	}
	if src == nil {
		return false
	}
	if src.Informal {
		return true
	}
	score, _ := SourceReputationOf(src).Score()
	return score >= 15
}

// assessForPublish applies the classifier and the existing publishing rules:
// scam text holds only in the screened population, discriminatory checks
// apply to every job ad. It returns the assessment for the moderation record
// and the hidden_reason ("" to publish).
func assessForPublish(kind string, src *domain.Source, company, title, description string) (ScamAssessment, string) {
	assessment := ClassifyScam(ScamInput{
		Kind:        kind,
		Title:       title,
		Description: description,
		Company:     company,
		Source:      src,
	})
	if kind != "job" {
		return assessment, ""
	}
	if assessment.HoldReason != "" && sourceScreensScam(src, company) {
		return assessment, assessment.HoldReason
	}
	return assessment, discriminatoryReason(title, description)
}

// ScamAssessmentAttribute is the internal attributes value stored for a
// listing with a non-clean assessment. It is stripped from public responses.
func ScamAssessmentAttribute(a ScamAssessment, now time.Time) map[string]any {
	a.AssessedAt = now.UTC().Format(time.RFC3339)
	return map[string]any{"assessment": a}
}
