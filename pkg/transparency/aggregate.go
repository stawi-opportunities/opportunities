package transparency

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"time"

	"github.com/stawi-opportunities/opportunities/pkg/applications"
)

// Aggregate reads the raw public-outcome, refund and scam-removal aggregates
// for [since, until] directly from the real ledger, checkout and moderation
// tables. It does not apply suppression; callers must pass the result through
// BuildSnapshot before persisting or serving anything.
func Aggregate(ctx context.Context, db *sql.DB, since, until time.Time) (RawAggregate, error) {
	var out RawAggregate
	if db == nil {
		return out, fmt.Errorf("transparency: aggregate: database unavailable")
	}
	since, until = since.UTC(), until.UTC()

	if err := aggregateOutcomes(ctx, db, since, until, &out); err != nil {
		return out, err
	}
	samples, median, err := aggregateTimeToInterview(ctx, db, since, until)
	if err != nil {
		return out, err
	}
	out.InterviewTimingSamples = samples
	out.MedianTimeToInterviewDays = median
	if err := aggregateRefunds(ctx, db, since, until, &out); err != nil {
		return out, err
	}
	if err := aggregateScamRemovals(ctx, db, since, until, &out); err != nil {
		return out, err
	}
	return out, nil
}

func aggregateOutcomes(ctx context.Context, db *sql.DB, since, until time.Time, out *RawAggregate) error {
	// Verified outcomes count only active, counted, undisputed milestones;
	// disputed milestones pause public counts. Legacy platform_confirmed
	// normalizes to ats_reported. Email-detected/confirmed milestones are
	// counted separately and never enter ATSConfirmed or TwoSourceVerified.
	const q = `
SELECT m.outcome,
       CASE WHEN m.fused_verification = 'platform_confirmed' THEN 'ats_reported'
            ELSE m.fused_verification END AS verification,
       COUNT(*)
FROM application_outcome_milestones m
LEFT JOIN application_outcome_states s ON s.application_id = m.application_id
WHERE m.outcome IN ($3, $4)
  AND m.status = $5
  AND m.counted = true
  AND m.disputed = false
  AND COALESCE(s.disputed, false) = false
  AND m.first_occurred_at >= $1
  AND m.first_occurred_at <= $2
GROUP BY 1, 2`
	rows, err := db.QueryContext(ctx, q, since, until,
		string(applications.OutcomeInterview), string(applications.OutcomeHired),
		applications.MilestoneStatusActive)
	if err != nil {
		return fmt.Errorf("transparency: aggregate outcomes: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var outcome, verification string
		var count int64
		if err := rows.Scan(&outcome, &verification, &count); err != nil {
			return fmt.Errorf("transparency: scan outcome aggregate: %w", err)
		}
		var target *OutcomeRaw
		switch applications.Outcome(outcome) {
		case applications.OutcomeInterview:
			target = &out.Interviews
		case applications.OutcomeHired:
			target = &out.Hires
		default:
			continue
		}
		switch applications.NormalizeOutcomeVerification(applications.OutcomeVerification(verification)) {
		case applications.VerificationATSReported:
			target.ATSReported += count
		case applications.VerificationCorroborated:
			target.Corroborated += count
		case applications.VerificationEmailDetected, applications.VerificationEmailConfirmed:
			target.EmailOnly += count
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("transparency: outcome aggregate rows: %w", err)
	}
	return nil
}

func aggregateTimeToInterview(ctx context.Context, db *sql.DB, since, until time.Time) (int64, float64, error) {
	// Only ATS-confirmed (ats_reported or corroborated) interview milestones
	// with a real applied timestamp contribute. Durations are calculated from
	// the milestone's first occurrence time, not an estimated date.
	const q = `
SELECT m.first_occurred_at, s.applied_at
FROM application_outcome_milestones m
JOIN application_outcome_states s ON s.application_id = m.application_id
WHERE m.outcome = $3
  AND m.status = $4
  AND m.counted = true
  AND m.disputed = false
  AND COALESCE(s.disputed, false) = false
  AND s.applied_at IS NOT NULL
  AND m.first_occurred_at > s.applied_at
  AND m.first_occurred_at >= $1
  AND m.first_occurred_at <= $2
  AND (CASE WHEN m.fused_verification = 'platform_confirmed' THEN 'ats_reported'
            ELSE m.fused_verification END) IN ($5, $6)`
	rows, err := db.QueryContext(ctx, q, since, until,
		string(applications.OutcomeInterview), applications.MilestoneStatusActive,
		string(applications.VerificationATSReported), string(applications.VerificationCorroborated))
	if err != nil {
		return 0, 0, fmt.Errorf("transparency: aggregate time to interview: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var durations []float64
	for rows.Next() {
		var occurred, applied time.Time
		if err := rows.Scan(&occurred, &applied); err != nil {
			return 0, 0, fmt.Errorf("transparency: scan interview timing: %w", err)
		}
		days := occurred.Sub(applied).Hours() / 24
		if days > 0 {
			durations = append(durations, days)
		}
	}
	if err := rows.Err(); err != nil {
		return 0, 0, fmt.Errorf("transparency: interview timing rows: %w", err)
	}
	return int64(len(durations)), median(durations), nil
}

func aggregateRefunds(ctx context.Context, db *sql.DB, since, until time.Time, out *RawAggregate) error {
	// Scope: checkout payments recorded in the product checkout ledger
	// (candidate_checkouts) whose paid_at falls in the window. A checkout is
	// refunded when it was marked refunded (full) or its gateway/lifecycle
	// refund state is partial or full. Pending/failed checkouts are excluded.
	const q = `
SELECT
  COALESCE(SUM(CASE WHEN paid_at IS NOT NULL AND paid_at >= $1 AND paid_at <= $2
                     AND status IN ('paid', 'refunded') THEN 1 ELSE 0 END), 0),
  COALESCE(SUM(CASE WHEN paid_at IS NOT NULL AND paid_at >= $1 AND paid_at <= $2
                     AND status IN ('paid', 'refunded')
                     AND (status = 'refunded' OR refund_state IN ('partial', 'full'))
                    THEN 1 ELSE 0 END), 0)
FROM candidate_checkouts`
	if err := db.QueryRowContext(ctx, q, since, until).
		Scan(&out.PaidCheckouts, &out.RefundedCheckouts); err != nil {
		return fmt.Errorf("transparency: aggregate refunds: %w", err)
	}
	return nil
}

func aggregateScamRemovals(ctx context.Context, db *sql.DB, since, until time.Time, out *RawAggregate) error {
	// Same recorded removal predicate as moderation.ScamService.Metrics:
	// listings hidden as scams (classifier, three-flag threshold, moderator
	// confirmed hide) updated inside the window.
	const q = `
SELECT COUNT(*)
FROM opportunities
WHERE hidden = true
  AND updated_at >= $1
  AND updated_at <= $2
  AND (COALESCE(hidden_reason, '') LIKE 'moderation: scam%'
       OR COALESCE(hidden_reason, '') LIKE 'flag_resolved_hide%'
       OR COALESCE(hidden_reason, '') = 'scam flag threshold')`
	if err := db.QueryRowContext(ctx, q, since, until).Scan(&out.ScamListingsRemoved); err != nil {
		return fmt.Errorf("transparency: aggregate scam removals: %w", err)
	}
	return nil
}

func median(v []float64) float64 {
	if len(v) == 0 {
		return 0
	}
	cp := append([]float64(nil), v...)
	sort.Float64s(cp)
	m := len(cp) / 2
	if len(cp)%2 == 1 {
		return cp[m]
	}
	return (cp[m-1] + cp[m]) / 2
}
