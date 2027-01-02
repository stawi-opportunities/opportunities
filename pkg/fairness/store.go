package fairness

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/stawi-opportunities/opportunities/pkg/matching"
)

// Store loads the aggregate-quality dataset from the product database and
// builds fairness reports. All reads run in one read-only transaction with
// the feedback service scope so not-for-me votes are applied consistently;
// no database locks are taken.
type Store struct {
	DB             *sql.DB
	ShortlistFloor float64
	Now            func() time.Time
}

// NewStore constructs a fairness store using the matching shortlist floor.
func NewStore(db *sql.DB, shortlistFloor float64) *Store {
	return &Store{DB: db, ShortlistFloor: shortlistFloor}
}

func (s *Store) floor() float64 {
	if s == nil || s.ShortlistFloor <= 0 || s.ShortlistFloor > 1 {
		return DefaultShortlistFloor
	}
	return s.ShortlistFloor
}

func (s *Store) now() time.Time {
	if s != nil && s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

// Report computes the aggregate fairness report for the last days days.
// days is clamped to 1..MaximumWindowDays (default DefaultWindowDays when
// non-positive).
func (s *Store) Report(ctx context.Context, days int) (Report, error) {
	if s == nil || s.DB == nil {
		return Report{}, errors.New("fairness: database unavailable")
	}
	if days < 1 {
		days = DefaultWindowDays
	}
	if days > MaximumWindowDays {
		days = MaximumWindowDays
	}
	now := s.now()
	since, until := WindowFor(days, now)
	ds, err := s.load(ctx, since, until)
	if err != nil {
		return Report{}, err
	}
	return Compute(ds, Options{
		Since: since, Until: until, ShortlistFloor: s.floor(), Now: now,
	}), nil
}

func (s *Store) load(ctx context.Context, since, until time.Time) (Dataset, error) {
	var ds Dataset
	err := matching.InFeedbackServiceScope(ctx, s.DB, func(tx *sql.Tx) error {
		attrs, keyMap, candidates, err := loadCandidates(ctx, tx, until)
		if err != nil {
			return err
		}
		ds.Candidates = candidates

		matched, err := loadMatchedCandidates(ctx, tx, since, until, s.floor(), keyMap)
		if err != nil {
			return err
		}
		ds.MatchedCandidateKeys = matched

		outcomes, err := loadOutcomes(ctx, tx, since, until, keyMap, attrs)
		if err != nil {
			return err
		}
		ds.Outcomes = outcomes

		exposures, err := loadExposureCells(ctx, tx, since, until, s.floor())
		if err != nil {
			return err
		}
		ds.ExposureCells = exposures
		return nil
	})
	if err != nil {
		return Dataset{}, fmt.Errorf("fairness: load report data: %w", err)
	}
	return ds, nil
}

func loadCandidates(ctx context.Context, q *sql.Tx, until time.Time) (map[string]CandidateInput, map[string]string, []CandidateInput, error) {
	rows, err := q.QueryContext(ctx, `
SELECT id, COALESCE(profile_id, ''), COALESCE(target_job_title, ''),
       COALESCE(current_title, ''), COALESCE(preferred_roles, ''),
       COALESCE(education_history, '[]'::jsonb)::text
  FROM candidate_profiles
 WHERE deleted_at IS NULL AND created_at <= $1
 ORDER BY id`, until.UTC())
	if err != nil {
		return nil, nil, nil, fmt.Errorf("profiles: %w", err)
	}
	defer func() { _ = rows.Close() }()

	attrs := map[string]CandidateInput{}
	keyMap := map[string]string{}
	var out []CandidateInput
	for rows.Next() {
		var id, profileID, target, current, preferred, eduRaw string
		if err := rows.Scan(&id, &profileID, &target, &current, &preferred, &eduRaw); err != nil {
			return nil, nil, nil, fmt.Errorf("profiles scan: %w", err)
		}
		canonical := strings.TrimSpace(profileID)
		if canonical == "" {
			canonical = id
		}
		keyMap[id] = canonical
		if key := strings.TrimSpace(profileID); key != "" {
			keyMap[key] = canonical
		}
		c := CandidateInput{
			Key:                canonical,
			Occupation:         OccupationFromFields(target, current, preferred),
			GraduationYearBand: GraduationYearBandJSON(eduRaw),
			SchoolTier:         SchoolTier(),
		}
		attrs[canonical] = c
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, nil, fmt.Errorf("profiles rows: %w", err)
	}
	return attrs, keyMap, out, nil
}

func loadMatchedCandidates(ctx context.Context, q *sql.Tx, since, until time.Time, floor float64, keyMap map[string]string) ([]string, error) {
	rows, err := q.QueryContext(ctx, `
SELECT m.candidate_id
  FROM candidate_matches m
  JOIN opportunities o ON o.canonical_id = m.opportunity_id
   AND `+matching.OpenListingSQL("o")+`
 WHERE m.created_at >= $1 AND m.created_at <= $2
   AND m.status NOT IN ('overflow', 'dismissed', 'retired')
   AND COALESCE(m.rerank_score, m.score) >= $3`+
		matching.NotForMeFilter("m.candidate_id", "m.opportunity_id")+`
 GROUP BY m.candidate_id
 ORDER BY m.candidate_id`, since.UTC(), until.UTC(), floor)
	if err != nil {
		return nil, fmt.Errorf("matched candidates: %w", err)
	}
	defer func() { _ = rows.Close() }()
	seen := map[string]struct{}{}
	for rows.Next() {
		var candidateID string
		if err := rows.Scan(&candidateID); err != nil {
			return nil, fmt.Errorf("matched candidates scan: %w", err)
		}
		key := keyMap[candidateID]
		if key == "" {
			key = candidateID
		}
		seen[key] = struct{}{}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("matched candidates rows: %w", err)
	}
	return sortedKeys(seen), nil
}

func loadOutcomes(ctx context.Context, q *sql.Tx, since, until time.Time, keyMap map[string]string, attrs map[string]CandidateInput) ([]OutcomeInput, error) {
	rows, err := q.QueryContext(ctx, `
SELECT st.candidate_id,
       EXISTS (
         SELECT 1 FROM application_outcome_milestones mi
          WHERE mi.application_id = st.application_id
            AND mi.outcome = 'interview'
            AND mi.status = 'active'
            AND mi.counted
            AND NOT mi.disputed
            AND mi.fused_verification IN ('ats_reported', 'corroborated')
            AND mi.first_occurred_at <= $2
            AND NOT st.disputed
       ) AS verified_interview,
       EXISTS (
         SELECT 1 FROM application_outcome_milestones mi
          WHERE mi.application_id = st.application_id
            AND mi.outcome = 'interview'
            AND mi.status = 'active'
            AND mi.counted
            AND NOT mi.disputed
            AND mi.fused_verification IN ('email_detected', 'email_confirmed')
            AND mi.first_occurred_at <= $2
            AND NOT st.disputed
       ) AS email_only_interview
  FROM application_outcome_states st
 WHERE COALESCE(st.applied_at, st.created_at) >= $1
   AND COALESCE(st.applied_at, st.created_at) <= $2
 ORDER BY st.application_id`, since.UTC(), until.UTC())
	if err != nil {
		return nil, fmt.Errorf("outcomes: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []OutcomeInput
	for rows.Next() {
		var candidateID string
		var verified, emailOnly bool
		if err := rows.Scan(&candidateID, &verified, &emailOnly); err != nil {
			return nil, fmt.Errorf("outcomes scan: %w", err)
		}
		key := keyMap[candidateID]
		if key == "" {
			key = candidateID
		}
		attr, ok := attrs[key]
		if !ok {
			attr = CandidateInput{
				Key: key, Occupation: OccupationUnknown,
				GraduationYearBand: GraduationBandUnknown,
				SchoolTier:         SchoolTierUnknown,
			}
		}
		out = append(out, OutcomeInput{
			CandidateKey:       key,
			Occupation:         attr.Occupation,
			GraduationYearBand: attr.GraduationYearBand,
			SchoolTier:         attr.SchoolTier,
			VerifiedInterview:  verified,
			EmailOnlyInterview: emailOnly,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("outcomes rows: %w", err)
	}
	return out, nil
}

type exposureCellKey struct {
	Occupation string
	Seniority  string
	Location   string
}

func loadExposureCells(ctx context.Context, q *sql.Tx, since, until time.Time, floor float64) ([]ExposureCellInput, error) {
	rows, err := q.QueryContext(ctx, `
SELECT m.candidate_id, m.opportunity_id,
       COALESCE(o.title, ''), COALESCE(o.seniority, ''),
       COALESCE(o.country, ''), COALESCE(o.remote, false)
  FROM candidate_matches m
  JOIN opportunities o ON o.canonical_id = m.opportunity_id
   AND `+matching.OpenListingSQL("o")+`
 WHERE m.created_at >= $1 AND m.created_at <= $2
   AND m.status NOT IN ('overflow', 'dismissed', 'retired')
   AND COALESCE(m.rerank_score, m.score) >= $3`+
		matching.NotForMeFilter("m.candidate_id", "m.opportunity_id"), since.UTC(), until.UTC(), floor)
	if err != nil {
		return nil, fmt.Errorf("exposure cells: %w", err)
	}
	defer func() { _ = rows.Close() }()

	listingCounts := map[exposureCellKey]map[string]int{}
	seekers := map[exposureCellKey]map[string]struct{}{}
	for rows.Next() {
		var candidateID, opportunityID, title, seniority, country string
		var remote bool
		if err := rows.Scan(&candidateID, &opportunityID, &title, &seniority, &country, &remote); err != nil {
			return nil, fmt.Errorf("exposure cells scan: %w", err)
		}
		key := exposureCellKey{
			Occupation: NormalizeOccupation(title),
			Seniority:  NormalizeSeniority(seniority),
			Location:   NormalizeLocation(country, remote),
		}
		if listingCounts[key] == nil {
			listingCounts[key] = map[string]int{}
		}
		listingCounts[key][opportunityID]++
		if seekers[key] == nil {
			seekers[key] = map[string]struct{}{}
		}
		seekers[key][candidateID] = struct{}{}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("exposure cells rows: %w", err)
	}

	keys := make([]exposureCellKey, 0, len(listingCounts))
	for key := range listingCounts {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].Occupation != keys[j].Occupation {
			return keys[i].Occupation < keys[j].Occupation
		}
		if keys[i].Seniority != keys[j].Seniority {
			return keys[i].Seniority < keys[j].Seniority
		}
		return keys[i].Location < keys[j].Location
	})
	out := make([]ExposureCellInput, 0, len(keys))
	for _, key := range keys {
		listingMap := listingCounts[key]
		listingKeys := make([]string, 0, len(listingMap))
		for id := range listingMap {
			listingKeys = append(listingKeys, id)
		}
		sort.Strings(listingKeys)
		listings := make([]ListingExposureInput, 0, len(listingKeys))
		for _, id := range listingKeys {
			listings = append(listings, ListingExposureInput{Key: id, Exposures: listingMap[id]})
		}
		out = append(out, ExposureCellInput{
			Occupation: key.Occupation,
			Seniority:  key.Seniority,
			Location:   key.Location,
			Listings:   listings,
			Seekers:    sortedKeys(seekers[key]),
		})
	}
	return out, nil
}

func sortedKeys[T any](m map[string]T) []string {
	out := make([]string, 0, len(m))
	for key := range m {
		out = append(out, key)
	}
	sort.Strings(out)
	return out
}
