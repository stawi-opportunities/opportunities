package matching

import (
	"context"
	"database/sql"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// Admin reads of match feedback. All run under the service scope (every
// candidate's rows, read-only); none returns who voted.

// FeedbackReasonCount is the not-for-me votes with one reason.
type FeedbackReasonCount struct {
	Reason string `json:"reason"`
	Votes  int    `json:"votes"`
	// Share is Votes / all not-for-me votes in the window.
	Share float64 `json:"share"`
}

// FeedbackMetrics are the aggregate feedback numbers for a window.
type FeedbackMetrics struct {
	Since    time.Time `json:"since"`
	Votes    int       `json:"votes"`
	Good     int       `json:"good"`
	NotForMe int       `json:"not_for_me"`
	// Voters is how many seekers voted at least once.
	Voters int `json:"voters"`
	// ShortlistMatches are the matches found in the window at or above the
	// shortlist floor (what seekers could see); Voted how many of them got
	// a vote. FeedbackRate is Voted / ShortlistMatches.
	ShortlistMatches int     `json:"shortlist_matches"`
	Voted            int     `json:"voted"`
	FeedbackRate     float64 `json:"feedback_rate"`
	// NotForMeRate is NotForMe / Votes.
	NotForMeRate float64 `json:"not_for_me_rate"`
	// NotForMeByReason lists every reason ("none" for no reason given).
	NotForMeByReason []FeedbackReasonCount `json:"not_for_me_by_reason"`
}

// Metrics aggregates the votes cast (or last changed) since `since`.
// shortlistFloor is the floor a match must reach to be shown.
func (s *FeedbackStore) Metrics(ctx context.Context, since time.Time, shortlistFloor float64) (FeedbackMetrics, error) {
	m := FeedbackMetrics{Since: since.UTC(), NotForMeByReason: []FeedbackReasonCount{}}
	err := inServiceTx(ctx, s.db, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `
SELECT vote, reason, count(*) FROM candidate_match_feedback
 WHERE updated_at >= $1 GROUP BY vote, reason`, since)
		if err != nil {
			return fmt.Errorf("votes: %w", err)
		}
		byReason := map[string]int{}
		for rows.Next() {
			var (
				vote, reason string
				n            int
			)
			if err := rows.Scan(&vote, &reason, &n); err != nil {
				_ = rows.Close()
				return fmt.Errorf("votes: %w", err)
			}
			m.Votes += n
			if vote == VoteGood {
				m.Good += n
				continue
			}
			m.NotForMe += n
			if reason == "" {
				reason = "none"
			}
			byReason[reason] += n
		}
		if err := rows.Close(); err != nil {
			return fmt.Errorf("votes: %w", err)
		}
		for _, r := range append(append([]string{}, FeedbackReasons...), "none") {
			c := FeedbackReasonCount{Reason: r, Votes: byReason[r]}
			if m.NotForMe > 0 {
				c.Share = ratio(c.Votes, m.NotForMe)
			}
			m.NotForMeByReason = append(m.NotForMeByReason, c)
		}
		if err := tx.QueryRowContext(ctx, `SELECT count(DISTINCT candidate_id) FROM candidate_match_feedback WHERE updated_at >= $1`,
			since).Scan(&m.Voters); err != nil {
			return fmt.Errorf("voters: %w", err)
		}
		return tx.QueryRowContext(ctx, `
SELECT count(*),
       count(*) FILTER (WHERE EXISTS (SELECT 1 FROM candidate_match_feedback f
                                       WHERE f.candidate_id = m.candidate_id AND f.opportunity_id = m.opportunity_id))
  FROM candidate_matches m
 WHERE m.created_at >= $1 AND m.status NOT IN ('overflow', 'retired')
   AND COALESCE(m.rerank_score, m.score) >= $2`, since, shortlistFloor).Scan(&m.ShortlistMatches, &m.Voted)
	})
	if err != nil {
		return FeedbackMetrics{}, fmt.Errorf("matching: feedback metrics: %w", err)
	}
	m.FeedbackRate = ratio(m.Voted, m.ShortlistMatches)
	m.NotForMeRate = ratio(m.NotForMe, m.Votes)
	return m, nil
}

func ratio(n, d int) float64 {
	if d == 0 {
		return 0
	}
	return float64(int(float64(n)/float64(d)*10000+0.5)) / 10000
}

// Eval labels.
const (
	LabelRelevant    = "relevant"
	LabelNotRelevant = "not_relevant"
)

// FeedbackLabel is one vote as an eval label. A good match is relevant; so
// is "not for me: already applied" (the match was right, the seeker only
// had it already); every other not-for-me is not relevant.
type FeedbackLabel struct {
	ListingID  string   `json:"listing_id"`
	Label      string   `json:"label"`
	Vote       string   `json:"vote"`
	Reason     string   `json:"reason,omitempty"`
	MatchScore *float64 `json:"match_score,omitempty"`
}

// LabelFor maps a vote and reason to an eval label.
func LabelFor(vote, reason string) string {
	if vote == VoteGood || reason == ReasonAlreadyApplied {
		return LabelRelevant
	}
	return LabelNotRelevant
}

// ExportLabels calls fn once per candidate who voted since `since`, with
// their labels (listing order). The candidate id is for the caller to load
// the seeker's features and must not be written out. The reason text is
// never read: it is free text and may hold personal details. The votes are
// read first and the transaction closed before fn runs, so a slow caller
// (loading profiles, streaming to a client) never holds a connection.
func (s *FeedbackStore) ExportLabels(ctx context.Context, since time.Time, fn func(candidateID string, labels []FeedbackLabel) error) error {
	type group struct {
		cand   string
		labels []FeedbackLabel
	}
	var groups []group
	err := inServiceTx(ctx, s.db, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `
SELECT candidate_id, opportunity_id, vote, reason, match_score FROM candidate_match_feedback
 WHERE updated_at >= $1 ORDER BY candidate_id, opportunity_id`, since)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var (
				cand  string
				l     FeedbackLabel
				score sql.NullFloat64
			)
			if err := rows.Scan(&cand, &l.ListingID, &l.Vote, &l.Reason, &score); err != nil {
				return err
			}
			if score.Valid {
				v := score.Float64
				l.MatchScore = &v
			}
			l.Label = LabelFor(l.Vote, l.Reason)
			if len(groups) == 0 || groups[len(groups)-1].cand != cand {
				groups = append(groups, group{cand: cand})
			}
			g := &groups[len(groups)-1]
			g.labels = append(g.labels, l)
		}
		return rows.Err()
	})
	if err != nil {
		return fmt.Errorf("matching: export feedback labels: %w", err)
	}
	for _, g := range groups {
		if err := fn(g.cand, g.labels); err != nil {
			return fmt.Errorf("matching: export feedback labels: %w", err)
		}
	}
	return nil
}

// EvalSeekerFeatures is the part of a SeekerProfile an eval case carries:
// what the matcher ranks with, and nothing that names the person (no name,
// contact details, CV text, employers or schools). Titles and skills are
// scrubbed of anything that looks like an email, a phone number or an
// "at <employer>" suffix.
type EvalSeekerFeatures struct {
	Titles          []string `json:"titles"`
	CurrentTitles   []string `json:"current_titles,omitempty"`
	Industry        string   `json:"industry,omitempty"`
	Skills          []string `json:"skills,omitempty"`
	Band            int      `json:"band"`
	Years           int      `json:"years"`
	HomeCountry     string   `json:"home_country,omitempty"`
	AcceptCountries []string `json:"accept_countries,omitempty"`
	RemoteOnly      bool     `json:"remote_only,omitempty"`
	OnsiteOnly      bool     `json:"onsite_only,omitempty"`
	Relocate        bool     `json:"relocate,omitempty"`
	Manages         bool     `json:"manages,omitempty"`
	Supervises      bool     `json:"supervises,omitempty"`
	AcceptBelow     int      `json:"accept_below,omitempty"`
	AcceptAbove     int      `json:"accept_above,omitempty"`
	Languages       []string `json:"languages,omitempty"`
	AvoidCountries  []string `json:"avoid_countries,omitempty"`
}

var (
	reScrubEmail = regexp.MustCompile(`\S+@\S+`)
	reScrubPhone = regexp.MustCompile(`\+?\d[\d\s().-]{5,}\d`)
	reScrubAt    = regexp.MustCompile(`(?i)\s+(at|@)\s+.*$`)
)

func scrubFeature(s string) string {
	s = reScrubEmail.ReplaceAllString(s, "")
	s = reScrubPhone.ReplaceAllString(s, "")
	s = reScrubAt.ReplaceAllString(s, "")
	return strings.Join(strings.Fields(s), " ")
}

func scrubFeatures(in []string) []string {
	var out []string
	for _, s := range in {
		if s = scrubFeature(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// EvalFeaturesOf extracts the eval features of a seeker profile.
func EvalFeaturesOf(p *SeekerProfile) EvalSeekerFeatures {
	if p == nil {
		return EvalSeekerFeatures{Band: BandUnknown}
	}
	return EvalSeekerFeatures{
		Titles: scrubFeatures(p.Titles), CurrentTitles: scrubFeatures(p.CurrentTitles),
		Industry: scrubFeature(p.Industry), Skills: scrubFeatures(p.Skills),
		Band: p.Band, Years: p.Years, HomeCountry: p.HomeCountry, AcceptCountries: p.AcceptCountries,
		RemoteOnly: p.RemoteOnly, OnsiteOnly: p.OnsiteOnly, Relocate: p.Relocate,
		Manages: p.Manages, Supervises: p.Supervises, AcceptBelow: p.AcceptBelow, AcceptAbove: p.AcceptAbove,
		Languages: p.Languages, AvoidCountries: p.AvoidCountries,
	}
}

// Seeker rebuilds the matcher's seeker profile from eval features.
func (f EvalSeekerFeatures) Seeker() *SeekerProfile {
	return &SeekerProfile{
		Titles: f.Titles, CurrentTitles: f.CurrentTitles, Industry: f.Industry, Skills: f.Skills,
		Band: f.Band, Years: f.Years, HomeCountry: f.HomeCountry, AcceptCountries: f.AcceptCountries,
		RemoteOnly: f.RemoteOnly, OnsiteOnly: f.OnsiteOnly, Relocate: f.Relocate,
		Manages: f.Manages, Supervises: f.Supervises, AcceptBelow: f.AcceptBelow, AcceptAbove: f.AcceptAbove,
		Languages: f.Languages, AvoidCountries: f.AvoidCountries,
	}
}

// FeedbackEvalCase is one line of the feedback eval export: one seeker's
// features and their labelled listings. CaseID is a keyed hash of the
// candidate id (not reversible without the export's salt).
type FeedbackEvalCase struct {
	CaseID   string             `json:"case_id"`
	Features EvalSeekerFeatures `json:"features"`
	Labels   []FeedbackLabel    `json:"labels"`
}

// MinGroupSize is the small-group suppression threshold for everything
// feedback reports leave the database with: no supply-gap group and no
// exported eval case stands for fewer seekers than this. It is suppression
// on the riskiest pair of features, not a formal k-anonymity guarantee
// over every exported feature.
const MinGroupSize = 5

// caseGroup is the quasi-identifier of an eval case: its occupation and
// home country, the features most likely to single a seeker out.
func caseGroup(c FeedbackEvalCase) string {
	occ := "(unknown)"
	if len(c.Features.Titles) > 0 {
		occ = NormalizeOccupation(c.Features.Titles[0])
	}
	return occ + "|" + c.Features.HomeCountry
}

// SuppressSmallGroups keeps the cases whose occupation and home country at
// least k cases share, in their order, and reports how many it suppressed.
func SuppressSmallGroups(cases []FeedbackEvalCase, k int) (kept []FeedbackEvalCase, suppressed int) {
	n := map[string]int{}
	for _, c := range cases {
		n[caseGroup(c)]++
	}
	kept = make([]FeedbackEvalCase, 0, len(cases))
	for _, c := range cases {
		if n[caseGroup(c)] >= k {
			kept = append(kept, c)
		} else {
			suppressed++
		}
	}
	return kept, suppressed
}
