package applications

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"sort"
	"time"
)

// OutcomeMetricsWindow bounds a metrics query.
type OutcomeMetricsWindow struct {
	Days  int       `json:"days"`
	Since time.Time `json:"since"`
	Until time.Time `json:"until"`
}

// OutcomeFunnel is how many applications reached each stage at least once.
// Milestones are projected from the state row and survive stage corrections.
type OutcomeFunnel struct {
	Applications int64 `json:"applications"`
	Applied      int64 `json:"applied"`
	Response     int64 `json:"response"`
	Interview    int64 `json:"interview"`
	Offer        int64 `json:"offer"`
	Hired        int64 `json:"hired"`
	JobClosed    int64 `json:"job_closed"`
}

// OutcomeConversionRates are funnel ratios (0..1) over applications.
type OutcomeConversionRates struct {
	ResponseRate     float64 `json:"response_rate"`
	InterviewRate    float64 `json:"interview_rate"`
	OfferRate        float64 `json:"offer_rate"`
	HireRate         float64 `json:"hire_rate"`
	VerifiedHireRate float64 `json:"verified_hire_rate"`
	ReportedHireRate float64 `json:"reported_hire_rate"`
}

// OutcomeTimeMetric summarizes time between two milestones in days.
type OutcomeTimeMetric struct {
	Samples    int64   `json:"samples"`
	AvgDays    float64 `json:"avg_days"`
	MedianDays float64 `json:"median_days"`
}

// OutcomeBreakdown is one aggregate cell. It contains no candidate id.
type OutcomeBreakdown struct {
	Source       string `json:"source"`
	Outcome      string `json:"outcome"`
	Verification string `json:"verification"`
	Count        int64  `json:"count"`
}

// OutcomeSourceSummary is the per-source funnel breakdown.
type OutcomeSourceSummary struct {
	Source          string                 `json:"source"`
	Applications    int64                  `json:"applications"`
	Outcomes        map[string]int64       `json:"outcomes"`
	Verification    map[string]int64       `json:"verification"`
	HiredPlatform   int64                  `json:"hired_platform_confirmed"`
	HiredReported   int64                  `json:"hired_candidate_reported"`
	Disputed        int64                  `json:"disputed"`
	JobClosures     int64                  `json:"job_closures"`
	ConversionRates OutcomeConversionRates `json:"conversion_rates"`
	TimeToResponse  OutcomeTimeMetric      `json:"time_to_response"`
	TimeToInterview OutcomeTimeMetric      `json:"time_to_interview"`
}

// OutcomeMetrics is the privacy-safe aggregate payload returned by the admin
// endpoint and available to dashboards.
type OutcomeMetrics struct {
	Window             OutcomeMetricsWindow   `json:"window"`
	Funnel             OutcomeFunnel          `json:"funnel"`
	CurrentOutcomes    map[string]int64       `json:"current_outcomes"`
	VerifiedVsReported map[string]int64       `json:"verified_vs_reported"`
	Disputed           int64                  `json:"disputed"`
	Breakdowns         []OutcomeBreakdown     `json:"breakdowns"`
	BySource           []OutcomeSourceSummary `json:"by_source"`
	ConversionRates    OutcomeConversionRates `json:"conversion_rates"`
	TimeToResponse     OutcomeTimeMetric      `json:"time_to_response"`
	TimeToInterview    OutcomeTimeMetric      `json:"time_to_interview"`
}

type outcomeAcc struct {
	apps               int64
	outcomes           map[string]int64
	verification       map[string]int64
	reachedApplied     int64
	reachedResponse    int64
	reachedInterview   int64
	reachedOffer       int64
	reachedHired       int64
	verifiedHired      int64
	reportedHired      int64
	disputed           int64
	jobClosed          int64
	responseDurations  []float64
	interviewDurations []float64
}

func newOutcomeAcc() *outcomeAcc {
	return &outcomeAcc{outcomes: map[string]int64{}, verification: map[string]int64{}}
}

func (a *outcomeAcc) add(st OutcomeState) {
	a.apps++
	if st.Disputed {
		a.disputed++
	}
	if st.CurrentOutcome != "" {
		a.outcomes[string(st.CurrentOutcome)]++
	}
	if st.Verification != "" {
		a.verification[string(st.Verification)]++
	}
	if st.AppliedAt != nil {
		a.reachedApplied++
	}
	if st.FirstResponseAt != nil {
		a.reachedResponse++
		if st.AppliedAt != nil && st.FirstResponseAt.After(*st.AppliedAt) {
			a.responseDurations = append(a.responseDurations, st.FirstResponseAt.Sub(*st.AppliedAt).Hours()/24)
		}
	}
	if st.FirstInterviewAt != nil {
		a.reachedInterview++
		if st.AppliedAt != nil && st.FirstInterviewAt.After(*st.AppliedAt) {
			a.interviewDurations = append(a.interviewDurations, st.FirstInterviewAt.Sub(*st.AppliedAt).Hours()/24)
		}
	}
	if st.FirstOfferAt != nil {
		a.reachedOffer++
	}
	if st.CurrentOutcome == OutcomeHired {
		a.reachedHired++
		switch NormalizeOutcomeVerification(st.Verification) {
		case VerificationATSReported, VerificationCorroborated:
			if !st.Disputed {
				a.verifiedHired++
			}
		case VerificationCandidateReported:
			a.reportedHired++
		}
	}
	if st.JobClosedAt != nil {
		a.jobClosed++
	}
}

func (a *outcomeAcc) funnelAndRates() (OutcomeFunnel, OutcomeConversionRates, OutcomeTimeMetric, OutcomeTimeMetric) {
	f := OutcomeFunnel{
		Applications: a.apps, Applied: a.reachedApplied, Response: a.reachedResponse,
		Interview: a.reachedInterview, Offer: a.reachedOffer, Hired: a.reachedHired,
		JobClosed: a.jobClosed,
	}
	base := float64(f.Applied)
	if base == 0 {
		base = float64(f.Applications)
	}
	rate := func(n int64) float64 {
		if base <= 0 {
			return 0
		}
		return round4(float64(n) / base)
	}
	c := OutcomeConversionRates{
		ResponseRate: rate(f.Response), InterviewRate: rate(f.Interview),
		OfferRate: rate(f.Offer), HireRate: rate(f.Hired),
		VerifiedHireRate: rate(a.verifiedHired), ReportedHireRate: rate(a.reportedHired),
	}
	tr := OutcomeTimeMetric{
		Samples: int64(len(a.responseDurations)), AvgDays: round2(avg(a.responseDurations)),
		MedianDays: round2(median(a.responseDurations)),
	}
	ti := OutcomeTimeMetric{
		Samples: int64(len(a.interviewDurations)), AvgDays: round2(avg(a.interviewDurations)),
		MedianDays: round2(median(a.interviewDurations)),
	}
	return f, c, tr, ti
}

// Metrics aggregates the outcome state table for applications applied or
// updated inside [since, until]. It never returns candidate identifiers.
func (s *OutcomeStore) Metrics(ctx context.Context, since, until time.Time) (OutcomeMetrics, error) {
	if until.IsZero() {
		until = time.Now().UTC()
	}
	if since.IsZero() {
		since = until.Add(-30 * 24 * time.Hour)
	}
	days := int(math.Round(until.Sub(since).Hours() / 24))
	if days < 0 {
		days = 0
	}
	out := OutcomeMetrics{
		Window:             OutcomeMetricsWindow{Days: days, Since: since.UTC(), Until: until.UTC()},
		CurrentOutcomes:    map[string]int64{},
		VerifiedVsReported: map[string]int64{},
		Breakdowns:         []OutcomeBreakdown{},
		BySource:           []OutcomeSourceSummary{},
	}

	rows, err := s.db.QueryContext(ctx, `
SELECT `+outcomeStateCols+`
FROM application_outcome_states
WHERE (applied_at IS NOT NULL AND applied_at >= $1 AND applied_at <= $2)
   OR (last_event_at >= $1 AND last_event_at <= $2)`, since.UTC(), until.UTC())
	if err != nil {
		return out, fmt.Errorf("applications: outcome metrics query: %w", err)
	}
	defer func() { _ = rows.Close() }()

	all := newOutcomeAcc()
	bySource := map[string]*outcomeAcc{}
	for rows.Next() {
		var (
			r                                                 OutcomeStateRecord
			applied, resp, interview, offer, terminal, closed sql.NullTime
		)
		if err := rows.Scan(&r.ApplicationID, &r.CandidateID, &r.Source, &r.Channel, &r.JobSource,
			&r.CurrentOutcome, &r.Verification, &applied, &resp, &interview, &offer,
			&r.TerminalOutcome, &terminal, &closed, &r.LastEventID, &r.LastEventAt,
			&r.LastRevision, &r.Disputed, &r.ConflictReason, &r.Provisional,
			&r.CreatedAt, &r.UpdatedAt); err != nil {
			return out, fmt.Errorf("applications: outcome metrics scan: %w", err)
		}
		st := OutcomeState{
			ApplicationID: r.ApplicationID, CandidateID: r.CandidateID, Source: r.Source,
			Channel: r.Channel, JobSource: r.JobSource, CurrentOutcome: Outcome(r.CurrentOutcome),
			Verification: NormalizeOutcomeVerification(OutcomeVerification(r.Verification)), AppliedAt: nullTimePtr(applied),
			FirstResponseAt: nullTimePtr(resp), FirstInterviewAt: nullTimePtr(interview),
			FirstOfferAt: nullTimePtr(offer), TerminalOutcome: Outcome(r.TerminalOutcome),
			TerminalAt: nullTimePtr(terminal), JobClosedAt: nullTimePtr(closed),
			LastEventID: r.LastEventID, LastEventAt: r.LastEventAt,
			LastRevision: r.LastRevision, Disputed: r.Disputed, ConflictReason: r.ConflictReason,
			Provisional: r.Provisional, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
		}
		all.add(st)
		src := st.Source
		if src == "" {
			src = "unknown"
		}
		a := bySource[src]
		if a == nil {
			a = newOutcomeAcc()
			bySource[src] = a
		}
		a.add(st)
		if st.CurrentOutcome != "" {
			out.CurrentOutcomes[string(st.CurrentOutcome)]++
			if st.Verification != "" {
				if st.Disputed {
					out.VerifiedVsReported["disputed"]++
				} else {
					out.VerifiedVsReported[string(st.Verification)]++
				}
			}
		}
	}
	if err := rows.Err(); err != nil {
		return out, err
	}

	out.Funnel, out.ConversionRates, out.TimeToResponse, out.TimeToInterview = all.funnelAndRates()
	out.Disputed = all.disputed

	sources := make([]string, 0, len(bySource))
	for src := range bySource {
		sources = append(sources, src)
	}
	sort.Strings(sources)
	for _, src := range sources {
		a := bySource[src]
		_, sc, str, sti := a.funnelAndRates()
		out.BySource = append(out.BySource, OutcomeSourceSummary{
			Source: src, Applications: a.apps, Outcomes: cloneCounts(a.outcomes),
			Verification: cloneCounts(a.verification), HiredPlatform: a.verifiedHired,
			HiredReported: a.reportedHired, Disputed: a.disputed, JobClosures: a.jobClosed,
			ConversionRates: sc, TimeToResponse: str, TimeToInterview: sti,
		})
	}

	brows, err := s.db.QueryContext(ctx, `
SELECT COALESCE(NULLIF(source,''),'unknown') AS source,
       COALESCE(NULLIF(current_outcome,''),'unknown') AS outcome,
       CASE WHEN verification = 'platform_confirmed' THEN 'ats_reported'
            ELSE COALESCE(NULLIF(verification,''),'unknown') END AS verification,
       count(*)
FROM application_outcome_states
WHERE (applied_at IS NOT NULL AND applied_at >= $1 AND applied_at <= $2)
   OR (last_event_at >= $1 AND last_event_at <= $2)
GROUP BY 1, 2, 3
ORDER BY 1, 2, 3`, since.UTC(), until.UTC())
	if err != nil {
		return out, fmt.Errorf("applications: outcome metrics breakdown: %w", err)
	}
	defer func() { _ = brows.Close() }()
	for brows.Next() {
		var b OutcomeBreakdown
		if err := brows.Scan(&b.Source, &b.Outcome, &b.Verification, &b.Count); err != nil {
			return out, fmt.Errorf("applications: outcome breakdown scan: %w", err)
		}
		out.Breakdowns = append(out.Breakdowns, b)
	}
	if err := brows.Err(); err != nil {
		return out, err
	}
	return out, nil
}

func cloneCounts(in map[string]int64) map[string]int64 {
	out := make(map[string]int64, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func avg(v []float64) float64 {
	if len(v) == 0 {
		return 0
	}
	var sum float64
	for _, x := range v {
		sum += x
	}
	return sum / float64(len(v))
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

func round2(v float64) float64 { return math.Round(v*100) / 100 }
func round4(v float64) float64 { return math.Round(v*10000) / 10000 }
