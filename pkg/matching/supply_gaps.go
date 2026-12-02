package matching

import (
	"context"
	"database/sql"
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// Supply gaps: where seekers' shortlists are empty or thin, grouped by
// occupation and country, so sourcing knows which listings are missing. A
// shortlist counts what the seeker's matches feed shows: active matches at
// or above the shortlist floor on live listings, less the ones they marked
// not for them.

// SupplyGap is one (occupation, country) group of seekers.
type SupplyGap struct {
	Occupation string `json:"occupation"`
	// Country is the seeker's ISO-2 home or first preferred country ("" when
	// unknown).
	Country string `json:"country"`
	Seekers int    `json:"seekers"`
	// Empty seekers have no shortlist match; Thin ones fewer than the thin
	// threshold.
	Empty int `json:"empty"`
	Thin  int `json:"thin"`
	// GapShare is (Empty + Thin) / Seekers.
	GapShare float64 `json:"gap_share"`
}

// SupplyGapOptions tune the report.
type SupplyGapOptions struct {
	// Floor is the shortlist floor (ShortlistFloor of MATCHING_MIN_SCORE).
	Floor float64
	// Thin is the shortlist size under which a non-empty shortlist is thin
	// (default 3).
	Thin int
	// MinSeekers drops groups with fewer seekers (default and floor:
	// MinGroupSize, so no group small enough to point at a person is shown).
	MinSeekers int
	// Limit caps the groups returned (default 200).
	Limit int
	// MaxSeekers caps how many seekers are read (default 50 000).
	MaxSeekers int
}

// SupplyGaps reads every enabled seeker's shortlist size and groups them.
// Groups are ordered by the most seekers without enough matches.
func SupplyGaps(ctx context.Context, db *sql.DB, opt SupplyGapOptions) ([]SupplyGap, error) {
	if opt.Thin <= 0 {
		opt.Thin = 3
	}
	if opt.MinSeekers < MinGroupSize {
		opt.MinSeekers = MinGroupSize
	}
	if opt.Limit <= 0 {
		opt.Limit = 200
	}
	if opt.MaxSeekers <= 0 {
		opt.MaxSeekers = 50000
	}
	type key struct{ occ, cc string }
	groups := map[key]*SupplyGap{}
	// The not-for-me filter reads feedback rows of every seeker: service scope.
	err := inServiceTx(ctx, db, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `
SELECT COALESCE(p.target_job_title, ''), COALESCE(p.current_title, ''),
       COALESCE(p.preferred_countries, ''), COALESCE(p.preferred_locations, ''),
       (SELECT count(*) FROM candidate_matches m
          JOIN opportunities o ON o.canonical_id = m.opportunity_id
           AND COALESCE(o.status, 'active') = 'active' AND COALESCE(o.hidden, false) = false
         WHERE m.candidate_id = i.candidate_id
           AND m.status NOT IN ('overflow', 'dismissed', 'retired')
           AND COALESCE(m.rerank_score, m.score) >= $1`+notForMeFilter("i.candidate_id", "m.opportunity_id")+`) AS shortlist
  FROM candidate_match_indexes i
  JOIN LATERAL (
       SELECT target_job_title, current_title, preferred_countries, preferred_locations
         FROM candidate_profiles c
        WHERE (c.profile_id = i.candidate_id OR c.id = i.candidate_id) AND c.deleted_at IS NULL
        ORDER BY CASE WHEN c.profile_id = i.candidate_id THEN 0 ELSE 1 END
        LIMIT 1) p ON true
 WHERE i.enabled
 LIMIT $2`, opt.Floor, opt.MaxSeekers)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var (
				target, current, countries, locations string
				n                                     int
			)
			if err := rows.Scan(&target, &current, &countries, &locations, &n); err != nil {
				return err
			}
			k := key{NormalizeOccupation(firstNonBlank(target, current)), seekerCountry(countries, locations)}
			g := groups[k]
			if g == nil {
				g = &SupplyGap{Occupation: k.occ, Country: k.cc}
				groups[k] = g
			}
			g.Seekers++
			switch {
			case n == 0:
				g.Empty++
			case n < opt.Thin:
				g.Thin++
			}
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("matching: supply gaps: %w", err)
	}
	out := make([]SupplyGap, 0, len(groups))
	for _, g := range groups {
		if g.Seekers < opt.MinSeekers || g.Empty+g.Thin == 0 {
			continue
		}
		g.GapShare = ratio(g.Empty+g.Thin, g.Seekers)
		out = append(out, *g)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Empty+a.Thin != b.Empty+b.Thin {
			return a.Empty+a.Thin > b.Empty+b.Thin
		}
		if a.Empty != b.Empty {
			return a.Empty > b.Empty
		}
		if a.Occupation != b.Occupation {
			return a.Occupation < b.Occupation
		}
		return a.Country < b.Country
	})
	if len(out) > opt.Limit {
		out = out[:opt.Limit]
	}
	return out, nil
}

func firstNonBlank(xs ...string) string {
	for _, x := range xs {
		if strings.TrimSpace(x) != "" {
			return x
		}
	}
	return ""
}

// seekerCountry is the first country the seeker's preferred countries (or,
// failing that, locations) name.
func seekerCountry(countries, locations string) string {
	for _, list := range []string{countries, locations} {
		for _, part := range strings.Split(list, ",") {
			if cc := CountryCode(part); cc != "" {
				return cc
			}
			if pl := ParsePlace(part); len(pl.Countries) > 0 {
				return pl.Countries[0]
			}
		}
	}
	return ""
}

var (
	reOccParens    = regexp.MustCompile(`\([^)]*\)`)
	reOccSplit     = regexp.MustCompile(`\s+(-|–|—|\||/|at|@)\s+|,`)
	reOccSeniority = regexp.MustCompile(`^(head of|senior|snr|sr|junior|jnr|jr|lead|principal|chief|head|mid[- ]level|entry[- ]level|graduate|trainee|intern|assistant|associate)\.?\s+`)
)

// NormalizeOccupation reduces a job title to an occupation key for the
// supply-gap report: lower case, the first part only ("Nurse - ICU" →
// "nurse"), no parentheses and no leading seniority words ("Senior
// Accountant" → "accountant"). "(unknown)" when nothing is left.
func NormalizeOccupation(title string) string {
	t := strings.ToLower(strings.TrimSpace(title))
	t = reOccParens.ReplaceAllString(t, " ")
	if loc := reOccSplit.FindStringIndex(t); loc != nil {
		t = t[:loc[0]]
	}
	t = strings.Join(strings.Fields(t), " ")
	for {
		next := reOccSeniority.ReplaceAllString(t, "")
		if next == t {
			break
		}
		t = next
	}
	if t == "" {
		return "(unknown)"
	}
	return t
}
