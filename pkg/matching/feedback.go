package matching

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/lib/pq"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
)

// Match feedback: a seeker says a listing is a "good" match or "not for me",
// with an optional reason. The vote is stored per (candidate, opportunity)
// in candidate_match_feedback, the last vote wins, and it is used at once:
//
//   - not_for_me hides the listing from the seeker's shortlist (the matches
//     feed) and from their digest emails;
//   - a "wrong location" reason can nudge the seeker's location preference
//     (FeedbackAvoidCountries);
//   - every vote is an eval label (the admin export) and a telemetry signal.
//
// Row-level security: candidate_match_feedback has FORCE ROW LEVEL SECURITY
// (apps/matching/migrations). A transaction sees and writes only the rows of
// the candidate bound to it with bindFeedbackCandidate; the service scope
// (bindFeedbackService) can read every row for aggregates and the export but
// can write none. Both settings are transaction-local (set_config is_local),
// so they never outlive the transaction, which keeps them correct behind a
// transaction-mode pooler. A transaction with neither binding sees nothing.
// Every query here also filters by candidate_id itself: the policy is the
// second line of defence, not the only one.

// Fail behaviour (one rule for every reader of the votes) — when the lookup
// fails (alerts, fan-out, digests): send nothing
// now. A not-for-me vote is an explicit "don't show me this"; sending the
// listing anyway breaks a promise the seeker can see, while holding a
// notification back loses nothing for good: a queued alert is retried with
// backoff, the next digest run covers a skipped digest, the shortlist shows
// every match, and a first-match promise is only claimed after the lookup
// succeeds. Readers that render the shortlist itself fail the request
// instead (the query reads the votes in the same transaction).

// Feedback votes.
const (
	VoteGood     = "good"
	VoteNotForMe = "not_for_me"
)

// Feedback reasons (only with VoteNotForMe).
const (
	ReasonWrongLevel     = "wrong_level"
	ReasonWrongField     = "wrong_field"
	ReasonWrongLocation  = "wrong_location"
	ReasonPay            = "pay"
	ReasonAlreadyApplied = "already_applied"
	ReasonOther          = "other"
)

// Feedback sources.
const (
	FeedbackSourceShortlist = "shortlist"
	FeedbackSourceListing   = "listing"
)

// FeedbackReasonTextMax is the longest "other" text kept (characters).
const FeedbackReasonTextMax = 140

// FeedbackReasons lists every valid reason, for validation and metrics.
var FeedbackReasons = []string{ReasonWrongLevel, ReasonWrongField, ReasonWrongLocation, ReasonPay, ReasonAlreadyApplied, ReasonOther}

// ErrFeedbackInvalid is returned for a vote, reason or text that is not allowed.
var ErrFeedbackInvalid = errors.New("matching: invalid feedback")

// ErrFeedbackLookup marks a failure to read the candidate's votes (as
// opposed to the rest of a query), for the lookup_failed metric.
var ErrFeedbackLookup = errors.New("matching: feedback lookup failed")

// ErrListingNotFound is returned when feedback names a listing that does not exist.
var ErrListingNotFound = errors.New("matching: listing not found")

// Feedback is one stored vote.
type Feedback struct {
	OpportunityID string    `json:"opportunity_id"`
	Vote          string    `json:"vote"`
	Reason        string    `json:"reason,omitempty"`
	ReasonText    string    `json:"reason_text,omitempty"`
	UpdatedAt     time.Time `json:"updated_at"`
}

// FeedbackInput is a vote to record.
type FeedbackInput struct {
	CandidateID   string
	OpportunityID string
	Vote          string
	Reason        string
	ReasonText    string
	Source        string
}

// Normalize validates the input and brings it to its stored form: the reason
// only goes with not_for_me, the text only with "other" (trimmed and cut to
// FeedbackReasonTextMax characters), and an unknown source becomes "".
func (in *FeedbackInput) Normalize() error {
	in.CandidateID = strings.TrimSpace(in.CandidateID)
	in.OpportunityID = strings.TrimSpace(in.OpportunityID)
	in.Vote = strings.TrimSpace(in.Vote)
	in.Reason = strings.TrimSpace(in.Reason)
	in.ReasonText = strings.Join(strings.Fields(in.ReasonText), " ")
	if in.CandidateID == "" || in.OpportunityID == "" {
		return fmt.Errorf("%w: candidate and opportunity are required", ErrFeedbackInvalid)
	}
	switch in.Vote {
	case VoteGood:
		if in.Reason != "" || in.ReasonText != "" {
			return fmt.Errorf("%w: a good match takes no reason", ErrFeedbackInvalid)
		}
	case VoteNotForMe:
		if in.Reason != "" && !validReason(in.Reason) {
			return fmt.Errorf("%w: unknown reason %q", ErrFeedbackInvalid, in.Reason)
		}
		if in.Reason != ReasonOther {
			in.ReasonText = ""
		}
	default:
		return fmt.Errorf("%w: vote must be %q or %q", ErrFeedbackInvalid, VoteGood, VoteNotForMe)
	}
	if r := []rune(in.ReasonText); len(r) > FeedbackReasonTextMax {
		in.ReasonText = string(r[:FeedbackReasonTextMax])
	}
	if in.Source != FeedbackSourceShortlist && in.Source != FeedbackSourceListing {
		in.Source = ""
	}
	return nil
}

func validReason(r string) bool {
	for _, x := range FeedbackReasons {
		if x == r {
			return true
		}
	}
	return false
}

// FeedbackResult is what recording (or clearing) a vote changed.
type FeedbackResult struct {
	Feedback *Feedback
	// AvoidCountries is the seeker's feedback-derived avoid list after the
	// change; AvoidBefore the list before it; AvoidChanged says they differ.
	// These are the stored lists: the countries the seeker states as home or
	// acceptable are still in them (candidatestore.AvoidableCountries removes
	// those for matching and for what the seeker is told).
	AvoidCountries []string
	AvoidBefore    []string
	AvoidChanged   bool
}

// FeedbackStore reads and writes candidate_match_feedback.
type FeedbackStore struct{ db *sql.DB }

// NewFeedbackStore returns a store on db.
func NewFeedbackStore(db *sql.DB) *FeedbackStore { return &FeedbackStore{db: db} }

// feedbackCandidateSetting and feedbackScopeSetting are the transaction-local
// settings the candidate_match_feedback policy reads.
const (
	feedbackCandidateSetting = "stawi.feedback_candidate"
	feedbackScopeSetting     = "stawi.feedback_scope"
	feedbackScopeService     = "service"
)

type execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

// bindFeedbackCandidate scopes candidate_match_feedback to one candidate for
// the rest of tx.
func bindFeedbackCandidate(ctx context.Context, tx execer, candidateID string) error {
	if _, err := tx.ExecContext(ctx, `SELECT set_config('`+feedbackCandidateSetting+`', $1, true)`, candidateID); err != nil {
		return fmt.Errorf("bind feedback candidate: %w", err)
	}
	return nil
}

// bindFeedbackService lets tx read every candidate's feedback (aggregates,
// export, system reads). The policy never lets it write.
func bindFeedbackService(ctx context.Context, tx execer) error {
	if _, err := tx.ExecContext(ctx, `SELECT set_config('`+feedbackScopeSetting+`', '`+feedbackScopeService+`', true)`); err != nil {
		return fmt.Errorf("bind feedback service scope: %w", err)
	}
	return nil
}

// inCandidateTx runs fn in a transaction bound to candidateID.
func inCandidateTx(ctx context.Context, db *sql.DB, candidateID string, readOnly bool, fn func(*sql.Tx) error) (err error) {
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: readOnly})
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback()
		}
	}()
	if err = bindFeedbackCandidate(ctx, tx, candidateID); err != nil {
		return err
	}
	if err = fn(tx); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return fmt.Errorf("commit: %w", err)
	}
	return nil
}

// inServiceTx runs fn in a read-only transaction with the service scope.
func inServiceTx(ctx context.Context, db *sql.DB, fn func(*sql.Tx) error) (err error) {
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err = bindFeedbackService(ctx, tx); err != nil {
		return err
	}
	return fn(tx)
}

// Put records the candidate's vote on a listing, replacing any earlier vote.
// It snapshots the listing's on-site country and the match the vote was cast
// on, then refreshes the feedback-derived avoid list. Idempotent: the same
// vote twice leaves one row.
func (s *FeedbackStore) Put(ctx context.Context, in FeedbackInput) (FeedbackResult, error) {
	if err := in.Normalize(); err != nil {
		return FeedbackResult{}, err
	}
	var res FeedbackResult
	err := inCandidateTx(ctx, s.db, in.CandidateID, false, func(tx *sql.Tx) error {
		var (
			country, locationText, remoteType, title string
			remote                                   bool
		)
		err := tx.QueryRowContext(ctx, `
SELECT COALESCE(country, ''), remote, COALESCE(attributes->>'remote_type', ''),
       concat_ws(', ', NULLIF(attributes->>'location_text', ''), NULLIF(city, ''), NULLIF(region, '')),
       title
  FROM opportunities WHERE canonical_id = $1`, in.OpportunityID).Scan(&country, &remote, &remoteType, &locationText, &title)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrListingNotFound
		}
		if err != nil {
			return fmt.Errorf("listing: %w", err)
		}
		listingCountry := OnsiteCountry(JobFacts{Title: title, Country: country, LocationText: locationText, Remote: remote, RemoteType: remoteType})

		var (
			matchID string
			score   sql.NullFloat64
		)
		err = tx.QueryRowContext(ctx, `
SELECT match_id, COALESCE(rerank_score, score) FROM candidate_matches
 WHERE candidate_id = $1 AND opportunity_id = $2`, in.CandidateID, in.OpportunityID).Scan(&matchID, &score)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("match: %w", err)
		}
		var scoreArg any
		if score.Valid {
			scoreArg = score.Float64
		}

		var fb Feedback
		if err := tx.QueryRowContext(ctx, `
INSERT INTO candidate_match_feedback
       (candidate_id, opportunity_id, match_id, match_score, vote, reason, reason_text, source, listing_country, created_at, updated_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, now(), now())
ON CONFLICT (candidate_id, opportunity_id) DO UPDATE SET
       match_id = EXCLUDED.match_id, match_score = EXCLUDED.match_score, vote = EXCLUDED.vote,
       reason = EXCLUDED.reason, reason_text = EXCLUDED.reason_text, source = EXCLUDED.source,
       listing_country = EXCLUDED.listing_country, updated_at = now()
RETURNING opportunity_id, vote, reason, reason_text, updated_at`,
			in.CandidateID, in.OpportunityID, matchID, scoreArg, in.Vote, in.Reason, in.ReasonText, in.Source, listingCountry,
		).Scan(&fb.OpportunityID, &fb.Vote, &fb.Reason, &fb.ReasonText, &fb.UpdatedAt); err != nil {
			return fmt.Errorf("upsert: %w", err)
		}
		res.Feedback = &fb
		res.AvoidCountries, res.AvoidBefore, res.AvoidChanged, err = refreshAvoidCountries(ctx, tx, in.CandidateID)
		return err
	})
	if err != nil {
		if errors.Is(err, ErrListingNotFound) {
			return FeedbackResult{}, err
		}
		return FeedbackResult{}, fmt.Errorf("matching: record feedback: %w", err)
	}
	return res, nil
}

// Delete clears the candidate's vote on a listing (undo). Idempotent.
func (s *FeedbackStore) Delete(ctx context.Context, candidateID, opportunityID string) (FeedbackResult, error) {
	candidateID, opportunityID = strings.TrimSpace(candidateID), strings.TrimSpace(opportunityID)
	if candidateID == "" || opportunityID == "" {
		return FeedbackResult{}, fmt.Errorf("%w: candidate and opportunity are required", ErrFeedbackInvalid)
	}
	var res FeedbackResult
	err := inCandidateTx(ctx, s.db, candidateID, false, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM candidate_match_feedback WHERE candidate_id = $1 AND opportunity_id = $2`,
			candidateID, opportunityID); err != nil {
			return fmt.Errorf("delete: %w", err)
		}
		var err error
		res.AvoidCountries, res.AvoidBefore, res.AvoidChanged, err = refreshAvoidCountries(ctx, tx, candidateID)
		return err
	})
	if err != nil {
		return FeedbackResult{}, fmt.Errorf("matching: clear feedback: %w", err)
	}
	return res, nil
}

// MaxFeedbackLookup caps how many listings one Get reads.
const MaxFeedbackLookup = 100

// Get returns the candidate's votes on the given listings (missing ones are
// absent from the map).
func (s *FeedbackStore) Get(ctx context.Context, candidateID string, opportunityIDs []string) (map[string]Feedback, error) {
	out := map[string]Feedback{}
	if strings.TrimSpace(candidateID) == "" || len(opportunityIDs) == 0 {
		return out, nil
	}
	if len(opportunityIDs) > MaxFeedbackLookup {
		opportunityIDs = opportunityIDs[:MaxFeedbackLookup]
	}
	err := inCandidateTx(ctx, s.db, candidateID, true, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `
SELECT opportunity_id, vote, reason, reason_text, updated_at FROM candidate_match_feedback
 WHERE candidate_id = $1 AND opportunity_id = ANY($2)`, candidateID, pq.StringArray(opportunityIDs))
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var f Feedback
			if err := rows.Scan(&f.OpportunityID, &f.Vote, &f.Reason, &f.ReasonText, &f.UpdatedAt); err != nil {
				return err
			}
			out[f.OpportunityID] = f
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("matching: read feedback: %w", err)
	}
	return out, nil
}

// HiddenOpportunityIDs returns the listings the candidate marked not for
// them (excluded from their digests).
func (s *FeedbackStore) HiddenOpportunityIDs(ctx context.Context, candidateID string) (map[string]struct{}, error) {
	out := map[string]struct{}{}
	if strings.TrimSpace(candidateID) == "" {
		return out, nil
	}
	err := inCandidateTx(ctx, s.db, candidateID, true, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `
SELECT opportunity_id FROM candidate_match_feedback WHERE candidate_id = $1 AND vote = '`+VoteNotForMe+`'`, candidateID)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				return err
			}
			out[id] = struct{}{}
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("matching: hidden listings: %w", err)
	}
	return out, nil
}

// InCandidateFeedbackScope runs fn in a transaction bound to candidateID,
// for callers outside this package whose query uses NotForMeFilter.
func InCandidateFeedbackScope(ctx context.Context, db *sql.DB, candidateID string, fn func(*sql.Tx) error) error {
	return inCandidateTx(ctx, db, candidateID, true, fn)
}

// InFeedbackServiceScope runs fn in a read-only transaction with the service
// scope so aggregate readers outside this package can read every seeker's
// votes through NotForMeFilter.
func InFeedbackServiceScope(ctx context.Context, db *sql.DB, fn func(*sql.Tx) error) error {
	return inServiceTx(ctx, db, fn)
}

// NotForMeFilter is notForMeFilter for callers outside this package (run
// the query through InCandidateFeedbackScope).
func NotForMeFilter(cand, col string) string { return notForMeFilter(cand, col) }

// notForMeFilter is the predicate that leaves out listings the bound
// candidate marked not for them. col is the opportunity id column, cand the
// candidate placeholder. The surrounding query must run in a transaction
// bound with bindFeedbackCandidate, or the policy hides every vote.
func notForMeFilter(cand, col string) string {
	return ` AND NOT EXISTS (SELECT 1 FROM candidate_match_feedback f
  WHERE f.candidate_id = ` + cand + ` AND f.opportunity_id = ` + col + ` AND f.vote = '` + VoteNotForMe + `')`
}

// Preference nudge from "wrong location" (conservative by design):
//
//   - Only on-site or hybrid listings in exactly one resolvable country
//     count (OnsiteCountry). Remote listings and listings whose place is
//     ambiguous never move the preference: "wrong location" on them is too
//     vague to act on.
//   - A country is avoided only after avoidMinVotes such votes on different
//     listings in it within avoidWindow. One vote can be a one-off ("not that
//     city"); two independent ones say "not this country".
//   - The list keeps at most avoidMaxCountries, the most-voted first.
//   - It is derived, never edited: it is recomputed from the votes on every
//     change, so undoing or changing a vote takes the nudge back.
//   - Stated preferences win: SeekerProfile applies the list only to
//     countries the seeker did not name as home or acceptable (see
//     candidatestore), and only to on-site listings (LocationFit).
//
// Other reasons do not change preferences automatically: "wrong level" and
// "wrong field" have no reliable direction (too senior or too junior, which
// field instead), "pay" rests on salary data most listings lack, and
// "already applied" says the match was right. They still hide the listing
// and feed the eval and metrics.
const (
	avoidMinVotes     = 2
	avoidWindow       = 180 * 24 * time.Hour
	avoidMaxCountries = 5
)

// FeedbackAvoidCountries computes the avoid list from the candidate's votes
// (only those cast after the seeker last reset it) and when it stops holding: the earliest time a listed country falls below
// avoidMinVotes votes inside avoidWindow (nil for an empty list). The reader
// drops the whole list after that (until the next vote recomputes it), so
// the nudge never outlives its votes. tx must be bound to the candidate.
func FeedbackAvoidCountries(ctx context.Context, tx *sql.Tx, candidateID string) ([]string, *time.Time, error) {
	rows, err := tx.QueryContext(ctx, `
SELECT listing_country,
       (array_agg(updated_at ORDER BY updated_at DESC))[$3] + make_interval(secs => $2) AS until
  FROM candidate_match_feedback
 WHERE candidate_id = $1 AND vote = '`+VoteNotForMe+`' AND reason = '`+ReasonWrongLocation+`'
   AND listing_country <> '' AND updated_at >= now() - make_interval(secs => $2)
   AND updated_at > COALESCE((SELECT match_avoid_reset_at FROM candidate_profiles
                               WHERE `+domain.CandidateKeyWhere+` `+domain.CandidateKeyPick+`), '-infinity')
 GROUP BY listing_country
HAVING count(*) >= $3
 ORDER BY count(*) DESC, listing_country
 LIMIT $4`, candidateID, avoidWindow.Seconds(), avoidMinVotes, avoidMaxCountries)
	if err != nil {
		return nil, nil, fmt.Errorf("avoid countries: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := []string{}
	var until *time.Time
	for rows.Next() {
		var (
			cc string
			u  time.Time
		)
		if err := rows.Scan(&cc, &u); err != nil {
			return nil, nil, fmt.Errorf("avoid countries: %w", err)
		}
		out = append(out, cc)
		if until == nil || u.Before(*until) {
			until = &u
		}
	}
	return out, until, rows.Err()
}

// avoidWriteMaxAttempts bounds optimistic retries when concurrent feedback
// or nudge changes bump MatchAvoidVersion between a read and its write.
const avoidWriteMaxAttempts = 16

// refreshAvoidCountries recomputes the avoid list and stores it, with when
// it stops holding, on the candidate's profile row; it reports the new list,
// the old one and whether the list changed. A candidate without a profile
// row keeps no list. Concurrent writers coordinate through the profile's
// MatchAvoidVersion compare-and-set instead of a database lock: a writer
// that lost a race retries against the votes and list the winner committed.
func refreshAvoidCountries(ctx context.Context, tx *sql.Tx, candidateID string) (after, before []string, changed bool, err error) {
	for attempt := 0; attempt < avoidWriteMaxAttempts; attempt++ {
		var (
			profileID string
			have      pq.StringArray
			version   int64
		)
		err = tx.QueryRowContext(ctx, `SELECT id, COALESCE(match_avoid_countries, '{}'), match_avoid_version
 FROM candidate_profiles WHERE `+domain.CandidateKeyWhere+` `+domain.CandidateKeyPick, candidateID).
			Scan(&profileID, &have, &version)
		noProfile := errors.Is(err, sql.ErrNoRows)
		if err != nil && !noProfile {
			return nil, nil, false, fmt.Errorf("profile avoid countries: %w", err)
		}
		want, until, err := FeedbackAvoidCountries(ctx, tx, candidateID)
		if err != nil {
			return nil, nil, false, err
		}
		before = []string(have)
		if before == nil {
			before = []string{}
		}
		if noProfile {
			return want, before, false, nil
		}
		changed = !sameStrings(have, want)
		res, err := tx.ExecContext(ctx, `UPDATE candidate_profiles SET match_avoid_countries = $2, match_avoid_until = $3,
       match_avoid_dirty_at = CASE WHEN $4 THEN now() ELSE match_avoid_dirty_at END,
       match_avoid_version = match_avoid_version + 1, updated_at = now()
 WHERE id = $1 AND match_avoid_version = $5 AND deleted_at IS NULL`,
			profileID, pq.StringArray(want), until, changed, version)
		if err != nil {
			return nil, nil, false, fmt.Errorf("store avoid countries: %w", err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return nil, nil, false, fmt.Errorf("store avoid countries rows: %w", err)
		}
		if n > 0 {
			return want, before, changed, nil
		}
	}
	return nil, nil, false, fmt.Errorf("store avoid countries: contention after %d attempts", avoidWriteMaxAttempts)
}

func sameStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	x := append([]string(nil), a...)
	y := append([]string(nil), b...)
	sort.Strings(x)
	sort.Strings(y)
	for i := range x {
		if x[i] != y[i] {
			return false
		}
	}
	return true
}

// OnsiteCountry is the one ISO-2 country an on-site or hybrid listing is
// in, read the way LocationFit reads it; "" for a remote listing or one
// whose place names no country or several.
func OnsiteCountry(j JobFacts) string {
	place := ParsePlace(j.LocationText)
	if len(place.Countries) == 0 && len(place.Regions) == 0 {
		fromTitle := parsePlaceInTitle(j.Title)
		place.Countries = fromTitle.Countries
		place.RemoteWord = place.RemoteWord || fromTitle.RemoteWord
	}
	remote := j.Remote || strings.EqualFold(j.RemoteType, "remote") ||
		(place.RemoteWord && !strings.EqualFold(j.RemoteType, "hybrid") && !strings.EqualFold(j.RemoteType, "onsite"))
	if remote {
		return ""
	}
	if cc := CountryCode(j.Country); cc != "" {
		place.Countries = appendUnique(place.Countries, cc)
	}
	if len(place.Countries) != 1 {
		return ""
	}
	return place.Countries[0]
}
