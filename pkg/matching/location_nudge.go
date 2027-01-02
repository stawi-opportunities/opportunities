package matching

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/lib/pq"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
)

// The location nudge (FeedbackAvoidCountries) is shown to the seeker and can
// be reset; whenever it changes — a vote sets or clears a country, the
// seeker resets it, or its votes leave the window — the seeker is matched
// again (apps/matching me/v1 Rematcher): matches on on-site listings in a
// newly avoided country are retired, and the ones a removed country had
// retired come back, before a fresh gap-fill run finds the rest.

// AvoidState is the stored nudge of one seeker.
type AvoidState struct {
	// Countries are the stored countries (stated ones included; the caller
	// removes those with candidatestore.AvoidableCountries).
	Countries []string
	// Until is when the list stops holding (nil: no list).
	Until *time.Time
}

// ErrNoProfile is returned when the candidate has no profile row.
var ErrNoProfile = errors.New("matching: candidate profile not found")

// AvoidState reads the seeker's stored nudge; an expired one reads as empty.
func (s *FeedbackStore) AvoidState(ctx context.Context, candidateID string) (AvoidState, error) {
	var (
		have  pq.StringArray
		until sql.NullTime
	)
	err := s.db.QueryRowContext(ctx, `
SELECT CASE WHEN match_avoid_until IS NULL OR match_avoid_until > now() THEN COALESCE(match_avoid_countries, '{}') ELSE '{}' END,
       CASE WHEN match_avoid_until > now() THEN match_avoid_until END
  FROM candidate_profiles WHERE `+domain.CandidateKeyWhere+` `+domain.CandidateKeyPick, candidateID).Scan(&have, &until)
	if errors.Is(err, sql.ErrNoRows) {
		return AvoidState{}, ErrNoProfile
	}
	if err != nil {
		return AvoidState{}, fmt.Errorf("matching: location nudge: %w", err)
	}
	st := AvoidState{Countries: []string(have)}
	if st.Countries == nil {
		st.Countries = []string{}
	}
	if until.Valid && len(st.Countries) > 0 {
		t := until.Time
		st.Until = &t
	}
	return st, nil
}

// ResetAvoid clears the seeker's nudge; wrong-location votes cast before
// now no longer count towards it. It returns the list it cleared.
func (s *FeedbackStore) ResetAvoid(ctx context.Context, candidateID string) ([]string, error) {
	var before pq.StringArray
	err := inCandidateTx(ctx, s.db, candidateID, false, func(tx *sql.Tx) error {
		for attempt := 0; attempt < avoidWriteMaxAttempts; attempt++ {
			var (
				profileID string
				old       pq.StringArray
				version   int64
			)
			err := tx.QueryRowContext(ctx, `SELECT id, COALESCE(match_avoid_countries, '{}'), match_avoid_version
  FROM candidate_profiles WHERE `+domain.CandidateKeyWhere+` `+domain.CandidateKeyPick, candidateID).
				Scan(&profileID, &old, &version)
			if errors.Is(err, sql.ErrNoRows) {
				return ErrNoProfile
			}
			if err != nil {
				return err
			}
			res, err := tx.ExecContext(ctx, `UPDATE candidate_profiles
   SET match_avoid_countries = '{}', match_avoid_until = NULL,
       match_avoid_reset_at = now(),
       match_avoid_dirty_at = CASE WHEN $2 THEN now() ELSE match_avoid_dirty_at END,
       match_avoid_version = match_avoid_version + 1, updated_at = now()
 WHERE id = $1 AND match_avoid_version = $3 AND deleted_at IS NULL`,
				profileID, len(old) > 0, version)
			if err != nil {
				return err
			}
			n, err := res.RowsAffected()
			if err != nil {
				return err
			}
			if n > 0 {
				before = old
				return nil
			}
		}
		return fmt.Errorf("reset location nudge: contention after %d attempts", avoidWriteMaxAttempts)
	})
	if err != nil {
		if errors.Is(err, ErrNoProfile) {
			return nil, err
		}
		return nil, fmt.Errorf("matching: reset location nudge: %w", err)
	}
	if before == nil {
		before = pq.StringArray{}
	}
	return []string(before), nil
}

// ExpireAvoid clears up to limit nudges whose votes have left the window
// and returns the match keys of the seekers whose list it cleared (to be
// matched again). Concurrent sweeps claim each row through the conditional
// update itself: the expiry predicate is rechecked after any concurrent
// writer commits, so a cleared row is never returned twice and a freshly
// renewed nudge is left alone.
func (s *FeedbackStore) ExpireAvoid(ctx context.Context, limit int) ([]string, error) {
	if limit <= 0 {
		limit = 500
	}
	rows, err := s.db.QueryContext(ctx, `
UPDATE candidate_profiles p SET match_avoid_countries = '{}', match_avoid_until = NULL,
       match_avoid_dirty_at = now(), updated_at = now(),
       match_avoid_version = match_avoid_version + 1
 WHERE p.id IN (SELECT id FROM candidate_profiles
                 WHERE match_avoid_until <= now() AND cardinality(match_avoid_countries) > 0
                   AND deleted_at IS NULL
                 ORDER BY match_avoid_until LIMIT $1)
   AND p.match_avoid_until <= now() AND cardinality(p.match_avoid_countries) > 0
   AND p.deleted_at IS NULL
RETURNING COALESCE(NULLIF(p.profile_id, ''), p.id)`, limit)
	if err != nil {
		return nil, fmt.Errorf("matching: expire location nudges: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var keys []string
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			return nil, fmt.Errorf("matching: expire location nudges: %w", err)
		}
		keys = append(keys, k)
	}
	return keys, rows.Err()
}

// ReasonTextRetention is how long the seeker's own words ("other" reason
// text) are kept; after it the vote and its reason stay, the text is
// cleared.
const ReasonTextRetention = 365 * 24 * time.Hour

// ClearOldReasonText clears reason_text on votes last changed before
// ReasonTextRetention, for up to limit candidates per call, and returns how
// many votes it cleared. Writes run per candidate under their binding (the
// service scope cannot write).
func (s *FeedbackStore) ClearOldReasonText(ctx context.Context, limit int) (int, error) {
	if limit <= 0 {
		limit = 500
	}
	var cands []string
	err := inServiceTx(ctx, s.db, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `
SELECT DISTINCT candidate_id FROM candidate_match_feedback
 WHERE reason_text <> '' AND updated_at < now() - make_interval(secs => $1)
 LIMIT $2`, ReasonTextRetention.Seconds(), limit)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var c string
			if err := rows.Scan(&c); err != nil {
				return err
			}
			cands = append(cands, c)
		}
		return rows.Err()
	})
	if err != nil {
		return 0, fmt.Errorf("matching: old reason text: %w", err)
	}
	cleared := 0
	for _, c := range cands {
		if err := inCandidateTx(ctx, s.db, c, false, func(tx *sql.Tx) error {
			res, err := tx.ExecContext(ctx, `UPDATE candidate_match_feedback SET reason_text = ''
 WHERE candidate_id = $1 AND reason_text <> '' AND updated_at < now() - make_interval(secs => $2)`,
				c, ReasonTextRetention.Seconds())
			if err != nil {
				return err
			}
			n, _ := res.RowsAffected()
			cleared += int(n)
			return nil
		}); err != nil {
			return cleared, fmt.Errorf("matching: clear old reason text: %w", err)
		}
	}
	return cleared, nil
}

// EraseCandidate deletes every vote of the candidate (account erasure).
func (s *FeedbackStore) EraseCandidate(ctx context.Context, candidateID string) (int, error) {
	var n int64
	err := inCandidateTx(ctx, s.db, candidateID, false, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `DELETE FROM candidate_match_feedback WHERE candidate_id = $1`, candidateID)
		if err != nil {
			return err
		}
		n, _ = res.RowsAffected()
		return nil
	})
	if err != nil {
		return 0, fmt.Errorf("matching: erase feedback: %w", err)
	}
	return int(n), nil
}

// DirtyAvoidKeys returns up to limit match keys whose nudge changed at
// least `settle` ago without their matches following it (a rematch that
// failed or was never run), oldest first.
func (s *FeedbackStore) DirtyAvoidKeys(ctx context.Context, settle time.Duration, limit int) ([]string, error) {
	if limit <= 0 {
		limit = 500
	}
	rows, err := s.db.QueryContext(ctx, `
SELECT COALESCE(NULLIF(profile_id, ''), id) FROM candidate_profiles
 WHERE match_avoid_dirty_at IS NOT NULL AND match_avoid_dirty_at <= now() - make_interval(secs => $1)
   AND deleted_at IS NULL
 ORDER BY match_avoid_dirty_at LIMIT $2`, settle.Seconds(), limit)
	if err != nil {
		return nil, fmt.Errorf("matching: dirty location nudges: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var keys []string
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			return nil, fmt.Errorf("matching: dirty location nudges: %w", err)
		}
		keys = append(keys, k)
	}
	return keys, rows.Err()
}

// retiredByNudge marks a match the location nudge retired (metadata).
const retiredByNudge = "location_nudge"

// avoidApplyMaxAttempts bounds optimistic retries when concurrent avoid
// writes or rematches bump MatchAvoidVersion while a list is applied.
const avoidApplyMaxAttempts = 16

// ApplyAvoidToMatches brings the candidate's existing matches in line with
// their avoid list. Concurrent avoid writers and rematches coordinate
// through the profile's MatchAvoidVersion compare-and-set instead of a
// database lock; a lost race rolls back and retries against the committed
// list, so concurrent rematches apply lists in order:
//
//   - the stored list is read in the same transaction (an expired one is
//     empty) and effective turns it into the list matching applies (stated
//     countries removed: candidatestore.AvoidableCountries);
//   - untouched 'new' matches on on-site listings only in an avoided
//     country are retired and marked as the nudge's;
//   - the nudge's own retirements outside the list come back — never a
//     match the fit-rule Retirer has retired since (metadata.retired) —
//     as 'new' up to the candidate's weekly budget for recent matches, the
//     rest parked as overflow (as UnretireListings does);
//   - it returns the profile's dirty mark as it read it (nil: none); the
//     caller clears it with ClearAvoidDirty once the follow-up gap-fill has
//     also succeeded, so a failure anywhere leaves it for the sweep.
//
// Matches the seeker acted on (viewed, applied, dismissed) are never touched:
// every match write is conditional on the row still being untouched and in
// the expected status when it commits.
func (s *Store) ApplyAvoidToMatches(ctx context.Context, candidateID string, effective func(stored []string) []string) (retired, restored int, mark *time.Time, err error) {
	for attempt := 0; attempt < avoidApplyMaxAttempts; attempt++ {
		if attempt > 0 && ctx.Err() != nil {
			return 0, 0, nil, ctx.Err()
		}
		retired, restored, mark, retry, err := s.applyAvoidAttempt(ctx, candidateID, effective)
		if err != nil {
			return 0, 0, nil, err
		}
		if !retry {
			return retired, restored, mark, nil
		}
	}
	return 0, 0, nil, fmt.Errorf("matching: apply avoid: contention after %d attempts", avoidApplyMaxAttempts)
}

func (s *Store) applyAvoidAttempt(ctx context.Context, candidateID string, effective func(stored []string) []string) (retired, restored int, mark *time.Time, retry bool, err error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, 0, nil, false, fmt.Errorf("matching: apply avoid: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var (
		profileID  string
		stored     pq.StringArray
		dirty      sql.NullTime
		version    int64
		hasProfile bool
	)
	err = tx.QueryRowContext(ctx, `
SELECT id,
       CASE WHEN match_avoid_until IS NULL OR match_avoid_until > now() THEN COALESCE(match_avoid_countries, '{}') ELSE '{}' END,
       match_avoid_dirty_at, match_avoid_version
  FROM candidate_profiles WHERE `+domain.CandidateKeyWhere+` `+domain.CandidateKeyPick, candidateID).
		Scan(&profileID, &stored, &dirty, &version)
	if err == nil {
		hasProfile = true
	} else if !errors.Is(err, sql.ErrNoRows) {
		return 0, 0, nil, false, fmt.Errorf("matching: apply avoid: profile: %w", err)
	}
	if hasProfile {
		// Claim the avoid state optimistically before touching matches: a
		// concurrent Put, Reset, expiry or rematch that read the same
		// version will fail its compare-and-set and retry against our
		// committed result.
		res, err := tx.ExecContext(ctx, `UPDATE candidate_profiles
   SET match_avoid_version = match_avoid_version + 1
 WHERE id = $1 AND match_avoid_version = $2 AND deleted_at IS NULL`, profileID, version)
		if err != nil {
			return 0, 0, nil, false, fmt.Errorf("matching: apply avoid: claim: %w", err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return 0, 0, nil, false, fmt.Errorf("matching: apply avoid: claim rows: %w", err)
		}
		if n == 0 {
			return 0, 0, nil, true, nil
		}
	}

	avoid := []string(stored)
	if effective != nil {
		avoid = effective(avoid)
	}
	avoided := map[string]bool{}
	for _, cc := range avoid {
		avoided[cc] = true
	}
	rows, err := tx.QueryContext(ctx, `
SELECT m.match_id, m.status, COALESCE(m.metadata->>'retired_by', ''), m.metadata ? 'retired',
       m.created_at > now() - interval '7 days',
       COALESCE(o.title, ''), COALESCE(o.country, ''), COALESCE(o.remote, false),
       COALESCE(o.attributes->>'remote_type', ''),
       concat_ws(', ', NULLIF(o.attributes->>'location_text', ''), NULLIF(o.city, ''), NULLIF(o.region, ''))
  FROM candidate_matches m
  JOIN opportunities o ON o.canonical_id = m.opportunity_id
 WHERE m.candidate_id = $1
   AND m.viewed_at IS NULL AND m.applied_at IS NULL AND m.dismissed_at IS NULL
   AND (m.status = 'new' OR (m.status = 'retired' AND m.metadata->>'retired_by' = $2))
 ORDER BY COALESCE(m.rerank_score, m.score) DESC, m.created_at DESC`, candidateID, retiredByNudge)
	if err != nil {
		return 0, 0, nil, false, fmt.Errorf("matching: apply avoid: %w", err)
	}
	var toRetire, restoreRecent, restoreOld []string
	for rows.Next() {
		var (
			id, status, by string
			fitRetired     bool
			recent         bool
			j              JobFacts
		)
		if err = rows.Scan(&id, &status, &by, &fitRetired, &recent, &j.Title, &j.Country, &j.Remote, &j.RemoteType, &j.LocationText); err != nil {
			_ = rows.Close()
			return 0, 0, nil, false, fmt.Errorf("matching: apply avoid: %w", err)
		}
		cc := OnsiteCountry(j)
		in := cc != "" && avoided[cc]
		switch {
		case status == string(StatusNew) && in:
			toRetire = append(toRetire, id)
		case status == string(StatusRetired) && by == retiredByNudge && !fitRetired && !in:
			if recent {
				restoreRecent = append(restoreRecent, id)
			} else {
				restoreOld = append(restoreOld, id)
			}
		}
	}
	if err = rows.Err(); err != nil {
		_ = rows.Close()
		return 0, 0, nil, false, fmt.Errorf("matching: apply avoid: %w", err)
	}
	if err = rows.Close(); err != nil {
		return 0, 0, nil, false, fmt.Errorf("matching: apply avoid: %w", err)
	}
	if len(toRetire) > 0 {
		res, err := tx.ExecContext(ctx, `UPDATE candidate_matches
   SET status = 'retired', metadata = metadata || jsonb_build_object('retired_by', $2::text), updated_at = now()
 WHERE match_id = ANY($1)
   AND status = 'new'
   AND viewed_at IS NULL AND applied_at IS NULL AND dismissed_at IS NULL`,
			pq.StringArray(toRetire), retiredByNudge)
		if err != nil {
			return 0, 0, nil, false, fmt.Errorf("matching: apply avoid: retire: %w", err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return 0, 0, nil, false, fmt.Errorf("matching: apply avoid: retire rows: %w", err)
		}
		retired = int(n)
	}
	// Recent matches count against the weekly budget (after the retirements
	// above freed their slots); the best ones come back first.
	keep := len(restoreRecent)
	if keep > 0 {
		var budget sql.NullInt64
		var used int
		if err = tx.QueryRowContext(ctx, `
SELECT (SELECT weekly_cap FROM candidate_match_indexes WHERE candidate_id = $1),
       (SELECT count(*) FROM candidate_matches WHERE candidate_id = $1
          AND status NOT IN ('overflow', 'retired') AND created_at > now() - interval '7 days')`,
			candidateID).Scan(&budget, &used); err != nil {
			return 0, 0, nil, false, fmt.Errorf("matching: apply avoid: weekly budget: %w", err)
		}
		if budget.Valid {
			keep = min(keep, max(int(budget.Int64)-used, 0))
		}
	}
	restore := append(append([]string{}, restoreRecent[:keep]...), restoreOld...)
	park := restoreRecent[keep:]
	if len(restore) > 0 {
		res, err := tx.ExecContext(ctx, `UPDATE candidate_matches
   SET status = 'new', metadata = metadata - 'retired_by', updated_at = now()
 WHERE match_id = ANY($1)
   AND status = 'retired'
   AND metadata->>'retired_by' = $2
   AND NOT (metadata ? 'retired')
   AND viewed_at IS NULL AND applied_at IS NULL AND dismissed_at IS NULL`,
			pq.StringArray(restore), retiredByNudge)
		if err != nil {
			return 0, 0, nil, false, fmt.Errorf("matching: apply avoid: restore: %w", err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return 0, 0, nil, false, fmt.Errorf("matching: apply avoid: restore rows: %w", err)
		}
		restored = int(n)
	}
	if len(park) > 0 {
		if _, err := tx.ExecContext(ctx, `UPDATE candidate_matches
   SET status = 'overflow', metadata = metadata - 'retired_by', updated_at = now()
 WHERE match_id = ANY($1)
   AND status = 'retired'
   AND metadata->>'retired_by' = $2
   AND NOT (metadata ? 'retired')
   AND viewed_at IS NULL AND applied_at IS NULL AND dismissed_at IS NULL`,
			pq.StringArray(park), retiredByNudge); err != nil {
			return 0, 0, nil, false, fmt.Errorf("matching: apply avoid: park: %w", err)
		}
	}
	if err = tx.Commit(); err != nil {
		return 0, 0, nil, false, fmt.Errorf("matching: apply avoid: commit: %w", err)
	}
	if dirty.Valid {
		t := dirty.Time
		mark = &t
	}
	return retired, restored, mark, false, nil
}

// ClearAvoidDirty clears the profile's dirty mark when it is still the one
// a completed rematch read (a change since then keeps its own mark).
func (s *Store) ClearAvoidDirty(ctx context.Context, candidateID string, mark time.Time) error {
	if _, err := s.db.ExecContext(ctx, `UPDATE candidate_profiles SET match_avoid_dirty_at = NULL
 WHERE id = (SELECT id FROM candidate_profiles WHERE `+domain.CandidateKeyWhere+` `+domain.CandidateKeyPick+`)
   AND match_avoid_dirty_at = $2`, candidateID, mark); err != nil {
		return fmt.Errorf("matching: clear location nudge mark: %w", err)
	}
	return nil
}
