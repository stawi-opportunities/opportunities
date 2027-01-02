package transparency

import (
	"math"
	"time"
)

const (
	// DefaultSuppressionThreshold is the minimum cell size k. A non-zero
	// count, median or rate supported by fewer than k records is withheld.
	DefaultSuppressionThreshold int64 = 5
	// DefaultWindowDays is the trailing reporting window of the snapshot.
	DefaultWindowDays = 30
)

// SuppressedCount is a whole-number public figure. When Suppressed is true,
// Value is absent so the withheld cell cannot be inferred from the payload.
type SuppressedCount struct {
	Value      *int64 `json:"value,omitempty"`
	Suppressed bool   `json:"suppressed"`
}

// Published reports whether Value may be shown.
func (s SuppressedCount) Published() bool { return !s.Suppressed && s.Value != nil }

// SuppressedNumber is a decimal public figure (median days or a 0..1 rate).
// When Suppressed is true, Value is absent.
type SuppressedNumber struct {
	Value      *float64 `json:"value,omitempty"`
	Suppressed bool     `json:"suppressed"`
}

// Published reports whether Value may be shown.
func (s SuppressedNumber) Published() bool { return !s.Suppressed && s.Value != nil }

// OutcomeCounts splits verified public outcome counts from the separately
// labelled email-only figure. ATSConfirmed includes both ATS-only
// (ats_reported) and two-source verified (corroborated) outcomes.
// TwoSourceVerified is therefore a subset of ATSConfirmed, so ATSConfirmed is
// withheld whenever either underlying component would reveal a small cell.
type OutcomeCounts struct {
	ATSConfirmed      SuppressedCount `json:"ats_confirmed"`
	TwoSourceVerified SuppressedCount `json:"two_source_verified"`
	EmailOnly         SuppressedCount `json:"email_only"`
}

// RefundSummary is the recorded refund rate and its basis. Rate and Refunded
// are withheld when the refunded cohort is small or the paid basis is below k.
type RefundSummary struct {
	Rate          SuppressedNumber `json:"rate"`
	Refunded      SuppressedCount  `json:"refunded"`
	PaidCheckouts SuppressedCount  `json:"paid_checkouts"`
}

// Snapshot is the complete public transparency payload persisted for a day.
// It contains counts and rates only: no candidate, employer, application or
// mailbox identifiers, and no suppressed raw values.
type Snapshot struct {
	SnapshotDate              string           `json:"snapshot_date"`
	GeneratedAt               time.Time        `json:"generated_at"`
	WindowDays                int              `json:"window_days"`
	WindowStart               time.Time        `json:"window_start"`
	WindowEnd                 time.Time        `json:"window_end"`
	SuppressionThreshold      int64            `json:"suppression_threshold"`
	Interviews                OutcomeCounts    `json:"interviews"`
	Hires                     OutcomeCounts    `json:"hires"`
	MedianTimeToInterviewDays SuppressedNumber `json:"median_time_to_interview_days"`
	Refunds                   RefundSummary    `json:"refunds"`
	ScamListingsRemoved       SuppressedCount  `json:"scam_listings_removed"`
}

// Response is the public/admin envelope. When no snapshot has been produced
// yet, Published is false and Snapshot is omitted.
type Response struct {
	Published bool      `json:"published"`
	Snapshot  *Snapshot `json:"snapshot,omitempty"`
}

// OutcomeRaw is one outcome's raw aggregate cells before suppression.
type OutcomeRaw struct {
	ATSReported  int64
	Corroborated int64
	EmailOnly    int64
}

// RawAggregate is the raw, internal result of the aggregate queries. It is
// never served publicly; BuildSnapshot applies suppression before anything
// is persisted or returned.
type RawAggregate struct {
	Interviews                OutcomeRaw
	Hires                     OutcomeRaw
	InterviewTimingSamples    int64
	MedianTimeToInterviewDays float64
	PaidCheckouts             int64
	RefundedCheckouts         int64
	ScamListingsRemoved       int64
}

// BuildSnapshot applies small-group suppression to raw aggregates. A zero
// cell is published as 0 (no individuals are represented); any non-zero
// count below k is withheld. ATSConfirmed = ATSReported + Corroborated is
// withheld unless both components are publishable, so the ATS-only count
// cannot be recovered by subtracting the two-source count from the total.
func BuildSnapshot(raw RawAggregate, snapshotDate string, generatedAt time.Time, windowDays int, threshold int64) Snapshot {
	if threshold < 1 {
		threshold = DefaultSuppressionThreshold
	}
	if windowDays < 1 {
		windowDays = DefaultWindowDays
	}
	generatedAt = generatedAt.UTC()
	windowEnd := generatedAt
	windowStart := windowEnd.Add(-time.Duration(windowDays) * 24 * time.Hour)

	snap := Snapshot{
		SnapshotDate:              snapshotDate,
		GeneratedAt:               generatedAt,
		WindowDays:                windowDays,
		WindowStart:               windowStart,
		WindowEnd:                 windowEnd,
		SuppressionThreshold:      threshold,
		Interviews:                buildOutcomeCounts(raw.Interviews, threshold),
		Hires:                     buildOutcomeCounts(raw.Hires, threshold),
		MedianTimeToInterviewDays: SuppressedNumber{Suppressed: true},
		Refunds:                   buildRefundSummary(raw.PaidCheckouts, raw.RefundedCheckouts, threshold),
		ScamListingsRemoved:       suppressCount(raw.ScamListingsRemoved, threshold),
	}
	// Median time to interview is a verified-outcome figure: publish it only
	// when the verified interview headline is publishable and it is supported
	// by at least k real timestamps.
	if snap.Interviews.ATSConfirmed.Published() &&
		raw.InterviewTimingSamples > 0 && raw.InterviewTimingSamples >= threshold {
		v := round2(raw.MedianTimeToInterviewDays)
		snap.MedianTimeToInterviewDays = SuppressedNumber{Value: &v}
	}
	return snap
}

func publishableCount(n, k int64) bool { return n == 0 || n >= k }

func suppressCount(n, k int64) SuppressedCount {
	if !publishableCount(n, k) {
		return SuppressedCount{Suppressed: true}
	}
	v := n
	return SuppressedCount{Value: &v}
}

func countValue(n int64) SuppressedCount {
	v := n
	return SuppressedCount{Value: &v}
}

func suppressNumber(v float64, k int64, samples int64) SuppressedNumber {
	if samples < k || samples <= 0 {
		return SuppressedNumber{Suppressed: true}
	}
	return SuppressedNumber{Value: &v}
}

func buildOutcomeCounts(raw OutcomeRaw, k int64) OutcomeCounts {
	out := OutcomeCounts{
		TwoSourceVerified: suppressCount(raw.Corroborated, k),
		EmailOnly:         suppressCount(raw.EmailOnly, k),
	}
	atsOK := publishableCount(raw.ATSReported, k)
	corrOK := publishableCount(raw.Corroborated, k)
	if atsOK && corrOK {
		out.ATSConfirmed = suppressCount(raw.ATSReported+raw.Corroborated, k)
	} else {
		// Complementary suppression: publishing the total while one component
		// is withheld would let subtraction reveal the small ATS-only cell.
		out.ATSConfirmed = SuppressedCount{Suppressed: true}
	}
	return out
}

func buildRefundSummary(paid, refunded, k int64) RefundSummary {
	out := RefundSummary{
		Rate:          SuppressedNumber{Suppressed: true},
		Refunded:      SuppressedCount{Suppressed: true},
		PaidCheckouts: SuppressedCount{Suppressed: true},
	}
	if paid < k || paid <= 0 {
		return out
	}
	out.PaidCheckouts = countValue(paid)
	// Zero refunds is publishable once the paid basis is large enough; a
	// small non-zero refund cohort would reveal fewer than k refunded payments
	// (especially alongside the published paid count), so withhold both the
	// count and the rate.
	if refunded == 0 || refunded >= k {
		out.Refunded = countValue(refunded)
		out.Rate = suppressNumber(round4(float64(refunded)/float64(paid)), k, paid)
	}
	return out
}

func round2(v float64) float64 { return math.Round(v*100) / 100 }
func round4(v float64) float64 { return math.Round(v*10000) / 10000 }
