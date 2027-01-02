package candidatestore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/lib/pq"
	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/locale"
	"github.com/stawi-opportunities/opportunities/pkg/matching"
	"github.com/stawi-opportunities/opportunities/pkg/roles"
)

// SeekerProfileFromFields builds the matcher's view of a candidate from the
// profile bag (CV sectioning merged with stated preferences).
func SeekerProfileFromFields(pf *ProfileFields) *matching.SeekerProfile {
	if pf == nil {
		return nil
	}
	p := &matching.SeekerProfile{Band: matching.BandUnknown, Years: pf.YearsExperience}
	add := func(t string) {
		t = strings.TrimSpace(t)
		if t == "" || len(p.Titles) >= 6 || !looksLikeTitle(t) {
			return
		}
		for _, have := range p.Titles {
			if strings.EqualFold(have, t) {
				return
			}
		}
		p.Titles = append(p.Titles, t)
	}
	add(pf.TargetJobTitle)
	add(pf.CurrentTitle)
	for _, t := range []string{pf.TargetJobTitle, pf.CurrentTitle} {
		if t = strings.TrimSpace(t); t != "" && looksLikeTitle(t) {
			p.CurrentTitles = append(p.CurrentTitles, t)
		}
	}
	for _, r := range pf.PreferredRoles {
		add(r)
	}
	for i, wh := range pf.WorkHistory {
		if i >= 3 {
			break
		}
		if t, ok := wh["title"].(string); ok {
			add(t)
		}
	}
	// An everyday occupation's other names (English, Swahili) are the same
	// job: a seeker who wrote "Mpishi" also matches listings titled "Cook",
	// and one who wrote "Watchman" those titled "Security Guard".
	for _, t := range append([]string(nil), p.Titles...) {
		for _, eq := range roles.Equivalents(t) {
			add(eq)
		}
	}
	if len(pf.Industries) > 0 {
		p.Industry = pf.Industries[0]
	}
	p.Skills = firstN(nonEmptyStrings(append(append([]string{}, pf.StrongSkills...), pf.Skills...)), 12)
	p.Band = SeniorityBand(firstNonEmptyStr(pf.Seniority, pf.ExperienceLevel), pf.YearsExperience)
	// A seeker whose current role leads people ("Regional Sales Manager",
	// "Head of HR") is at least lead level, whatever the seniority word says.
	// A supervisor title alone does not make them a manager.
	own := firstNonEmptyStr(pf.CurrentTitle, pf.TargetJobTitle)
	if pf.YearsExperience >= 5 && matching.ManagesPeople(own) {
		p.Manages = true
		if tb := matching.TitleBand(own); tb > p.Band {
			p.Band = tb
		}
	} else if pf.YearsExperience >= 3 && matching.SupervisesPeople(own) {
		// A supervisor steps down mildly to frontline titles, unblocked.
		p.Supervises = true
	}

	// Home is the first place the CV names; every place named (CV location,
	// stated preferences) is acceptable for on-site work.
	for _, loc := range pf.Locations {
		for _, cc := range matching.ParsePlace(loc).Countries {
			if p.HomeCountry == "" {
				p.HomeCountry = cc
			}
			p.AcceptCountries = appendUniq(p.AcceptCountries, cc)
		}
	}
	for _, c := range pf.Countries {
		cc := matching.CountryCode(c)
		if cc == "" {
			if pl := matching.ParsePlace(c); len(pl.Countries) > 0 {
				cc = pl.Countries[0]
			}
		}
		if cc == "" {
			continue
		}
		if p.HomeCountry == "" {
			p.HomeCountry = cc
		}
		p.AcceptCountries = appendUniq(p.AcceptCountries, cc)
	}
	// Remote only: the profile's "remote" preference (the CV sectioning keeps
	// it only for CVs that say remote only; cv.remotePreference) or a summary
	// that says so.
	rp := strings.ToLower(strings.TrimSpace(pf.RemotePref))
	explicitNotOnly := rp == "flexible" || rp == "hybrid" || rp == "onsite" || rp == "on-site" || rp == "office"
	p.RemoteOnly = rp == "remote" || rp == "remote only" || rp == "remote-only" || rp == "remote_only" ||
		(!explicitNotOnly && RemoteOnlyStated(pf.Bio))
	p.OnsiteOnly = !p.RemoteOnly && (rp == "onsite" || rp == "on-site" || rp == "office")
	p.Languages = LanguageCodes(pf.Languages)
	p.LanguagesUnstated = len(nonEmptyStrings(pf.Languages)) == 0
	p.EvidenceText = profileEvidenceText(pf)
	return p
}

// profileEvidenceText joins the real fields stored on the candidate profile
// so explanations can cite them without inventing evidence. It is not used
// for ranking.
func profileEvidenceText(pf *ProfileFields) string {
	if pf == nil {
		return ""
	}
	var parts []string
	add := func(s string) {
		if s = strings.TrimSpace(s); s != "" {
			parts = append(parts, s)
		}
	}
	add(pf.CurrentTitle)
	add(pf.TargetJobTitle)
	add(pf.Bio)
	add(pf.Education)
	for _, xs := range [][]string{
		pf.PreferredRoles, pf.Industries, pf.StrongSkills, pf.Skills,
		pf.WorkingSkills, pf.ToolsFrameworks, pf.Certifications, pf.Languages,
	} {
		add(strings.Join(nonEmptyStrings(xs), ", "))
	}
	for _, wh := range pf.WorkHistory {
		for _, k := range []string{"title", "company", "employer", "summary", "description"} {
			if v, ok := wh[k].(string); ok {
				add(v)
			}
		}
	}
	for _, ed := range pf.EducationHistory {
		for _, k := range []string{"degree", "field", "field_of_study", "school", "institution", "notes"} {
			if v, ok := ed[k].(string); ok {
				add(v)
			}
		}
	}
	return strings.Join(parts, "\n")
}

var reYears = regexp.MustCompile(`\d+`)

// reNotATitle matches preferred-role entries that describe a wish rather than
// name a job ("fully remote roles", "ICU positions in Kenya or the UK",
// "leadership roles").
var reNotATitle = regexp.MustCompile(`(?i)\b(roles|positions|opportunities|jobs)\b|-track\b`)

func looksLikeTitle(t string) bool {
	return !reNotATitle.MatchString(t) && !genericTitles[strings.ToLower(strings.TrimSpace(t))] &&
		!domain.IsEmploymentType(t) && len(strings.Fields(t)) <= 8
}

// genericTitles name no occupation: matching on them pulls in any field.
var genericTitles = map[string]bool{
	"associate": true, "volunteer": true, "intern": true, "internship": true, "trainee": true,
	"graduate": true, "graduate trainee": true, "graduate programme": true, "graduate program": true,
	"student placement": true, "student placements": true, "national service personnel": true,
	"consultant": true, "freelancer": true, "contractor": true, "employee": true, "staff": true,
}

var reRemoteOnly = regexp.MustCompile(`(?i)\b(only (open to|interested in|looking for|seeking|considering) (fully |100% )?remote|remote[- ]only|remote (roles|positions|work|jobs|opportunities) only|only remote)\b`)

// RemoteOnlyStated reports whether text (a CV or profile summary) says the
// person wants remote work only.
func RemoteOnlyStated(text string) bool { return reRemoteOnly.MatchString(text) }

// SeniorityBand maps a free-text seniority / experience level and years of
// experience onto a matching band.
func SeniorityBand(level string, years int) int {
	l := strings.ToLower(level)
	switch {
	case strings.Contains(l, "intern") || strings.Contains(l, "student") || strings.Contains(l, "graduate") || strings.Contains(l, "trainee"):
		return matching.BandEntry
	case strings.Contains(l, "exec") || strings.Contains(l, "director") || strings.Contains(l, "c-level") || strings.Contains(l, "chief") || strings.Contains(l, "vp"):
		return matching.BandExec
	case strings.Contains(l, "lead") || strings.Contains(l, "principal") || strings.Contains(l, "head") || strings.Contains(l, "manager"):
		return matching.BandLead
	case strings.Contains(l, "senior") || strings.Contains(l, "expert"):
		return matching.BandSenior
	case strings.Contains(l, "mid") || strings.Contains(l, "intermediate") || strings.Contains(l, "experienced"):
		return matching.BandMid
	case strings.Contains(l, "junior") || strings.Contains(l, "entry"):
		return matching.BandEntry
	}
	if years == 0 && reYears.MatchString(l) {
		return matching.BandUnknown
	}
	switch {
	case years <= 0:
		return matching.BandUnknown
	case years < 2:
		return matching.BandEntry
	case years < 5:
		return matching.BandMid
	case years < 10:
		return matching.BandSenior
	default:
		return matching.BandLead
	}
}

// LanguageCodes maps CV language entries ("English (fluent)", "Kiswahili",
// "fr", "fil") to the codes postings carry, always including English.
func LanguageCodes(langs []string) []string {
	var out []string
	for _, l := range langs {
		for _, code := range locale.LanguagesIn(l) {
			out = appendUniq(out, code)
		}
	}
	// The CV was written (or is read) in English: English is always workable.
	return appendUniq(out, "en")
}

func appendUniq(xs []string, x string) []string {
	for _, v := range xs {
		if v == x {
			return xs
		}
	}
	return append(xs, x)
}

func nonEmptyStrings(xs []string) []string {
	out := make([]string, 0, len(xs))
	seen := map[string]bool{}
	for _, x := range xs {
		x = strings.TrimSpace(x)
		if x == "" || seen[strings.ToLower(x)] {
			continue
		}
		seen[strings.ToLower(x)] = true
		out = append(out, x)
	}
	return out
}

func firstN(xs []string, n int) []string {
	if len(xs) > n {
		return xs[:n]
	}
	return xs
}

func firstNonEmptyStr(xs ...string) string {
	for _, x := range xs {
		if strings.TrimSpace(x) != "" {
			return x
		}
	}
	return ""
}

// LoadSeekerProfile returns the seeker profile stored under the first key
// that has a candidate_profiles row (nil, nil when none does).
func LoadSeekerProfile(ctx context.Context, db *sql.DB, keys ...string) (*matching.SeekerProfile, error) {
	for _, k := range keys {
		if strings.TrimSpace(k) == "" {
			continue
		}
		pf, _, err := GetProfileFields(ctx, db, k)
		if errors.Is(err, ErrProfileNotFound) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("seeker profile %s: %w", k, err)
		}
		p := SeekerProfileFromFields(pf)
		if err := applySeniorityWiden(ctx, db, k, p); err != nil {
			return nil, err
		}
		return p, nil
	}
	return nil, nil
}

// Embedder embeds one text.
type Embedder interface {
	Embed(ctx context.Context, text string) ([]float32, error)
}

// SeekerForMatch loads the seeker profile (CV sectioning + preferences)
// stored under the first of keys and embeds its match query, so a match run
// ranks with the current profile. It soft-fails: without a profile it returns
// (nil, stored) — semantic matching on the stored vector — and when the embed
// fails it keeps the seeker rules on the stored vector.
func SeekerForMatch(ctx context.Context, db *sql.DB, emb Embedder, stored []float32, keys ...string) (*matching.SeekerProfile, []float32) {
	if db == nil {
		return nil, stored
	}
	seeker, err := LoadSeekerProfile(ctx, db, keys...)
	if err != nil {
		util.Log(ctx).WithError(err).Warn("matching: seeker profile unavailable; semantic match only")
		return nil, stored
	}
	if !seeker.Known() {
		return nil, stored
	}
	q := seeker.QueryText()
	if q == "" || emb == nil {
		return seeker, stored
	}
	vec, err := emb.Embed(ctx, q)
	if err != nil || len(vec) == 0 {
		util.Log(ctx).WithError(err).Warn("matching: seeker query embed failed; using the stored vector")
		return seeker, stored
	}
	return seeker, vec
}

// SeekerStore loads seeker profiles for the matcher (matching.SeekerLookup).
type SeekerStore struct{ DB *sql.DB }

// SeekerProfiles returns the seeker profile of each candidate that has a
// candidate_profiles row.
func (s SeekerStore) SeekerProfiles(ctx context.Context, candidateIDs []string) (map[string]*matching.SeekerProfile, error) {
	out := make(map[string]*matching.SeekerProfile, len(candidateIDs))
	for _, id := range candidateIDs {
		if _, done := out[id]; done || strings.TrimSpace(id) == "" {
			continue
		}
		pf, _, err := GetProfileFields(ctx, s.DB, id)
		if errors.Is(err, ErrProfileNotFound) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("seeker profiles: %w", err)
		}
		p := SeekerProfileFromFields(pf)
		if err := applySeniorityWiden(ctx, s.DB, id, p); err != nil {
			return nil, err
		}
		out[id] = p
	}
	return out, nil
}

// Seniority widening choices (candidate_profiles.match_seniority_widen).
const (
	WidenBelow = "below"
	WidenAbove = "above"
	WidenBoth  = "both"
)

func applySeniorityWiden(ctx context.Context, db *sql.DB, key string, p *matching.SeekerProfile) error {
	var (
		w     string
		avoid pq.StringArray
	)
	// The feedback-derived avoid list counts only while its votes are inside
	// their window (match_avoid_until; matching.FeedbackAvoidCountries).
	err := db.QueryRowContext(ctx, `SELECT COALESCE(match_seniority_widen, ''),
		CASE WHEN match_avoid_until IS NULL OR match_avoid_until > now() THEN COALESCE(match_avoid_countries, '{}') ELSE '{}' END
		FROM candidate_profiles WHERE `+domain.CandidateKeyWhere+` `+domain.CandidateKeyPick, key).Scan(&w, &avoid)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("seniority widening %s: %w", key, err)
	}
	if w == WidenBelow || w == WidenBoth {
		p.AcceptBelow = 1
	}
	if w == WidenAbove || w == WidenBoth {
		p.AcceptAbove = 1
	}
	p.AvoidCountries = AvoidableCountries(p, avoid)
	return nil
}

// AvoidableCountries is the feedback-derived avoid list less the countries
// the seeker states as home or acceptable: a stated preference always wins
// over what their "wrong location" votes suggest.
func AvoidableCountries(p *matching.SeekerProfile, avoid []string) []string {
	var out []string
	for _, cc := range avoid {
		cc = strings.ToUpper(strings.TrimSpace(cc))
		if cc == "" || cc == p.HomeCountry {
			continue
		}
		stated := false
		for _, a := range p.AcceptCountries {
			if a == cc {
				stated = true
				break
			}
		}
		if !stated {
			out = appendUniq(out, cc)
		}
	}
	return out
}

// AddSeniorityWiden records "include roles one level below/above" (dir is
// WidenBelow or WidenAbove), keeping an earlier choice in the other direction.
func AddSeniorityWiden(ctx context.Context, db *sql.DB, key, dir string) error {
	if dir != WidenBelow && dir != WidenAbove {
		return fmt.Errorf("seniority widening: unknown direction %q", dir)
	}
	res, err := db.ExecContext(ctx, `UPDATE candidate_profiles SET match_seniority_widen = CASE
		WHEN COALESCE(match_seniority_widen, '') IN ('', $2) THEN $2 ELSE 'both' END, updated_at = now()
		WHERE id = (`+oneProfileID+`)`, key, dir)
	if err != nil {
		return fmt.Errorf("seniority widening %s: %w", key, err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrProfileNotFound
	}
	return nil
}

// AcceptsEmail reports whether the candidate still takes email from the
// product: email digests not "off" and the email channel on.
func AcceptsEmail(ctx context.Context, db *sql.DB, candidateID string) (bool, error) {
	var ok bool
	err := db.QueryRowContext(ctx,
		`SELECT COALESCE(email_digest, 'weekly') <> 'off' AND COALESCE(comm_email, true) FROM candidate_profiles WHERE `+
			domain.CandidateKeyWhere+` `+domain.CandidateKeyPick,
		candidateID,
	).Scan(&ok)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("email preference for %s: %w", candidateID, err)
	}
	return ok, nil
}

// WantsMatchAlerts reports whether the candidate gets every-match alerts
// (domain.MatchAlertsOn: on for a subscriber until they turn it off). An
// unknown candidate does not.
func WantsMatchAlerts(ctx context.Context, db *sql.DB, candidateID string) (bool, error) {
	var on bool
	err := db.QueryRowContext(ctx,
		`SELECT `+domain.MatchAlertsOnSQL+` FROM candidate_profiles WHERE `+
			domain.CandidateKeyWhere+` `+domain.CandidateKeyPick,
		candidateID,
	).Scan(&on)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("match alerts for %s: %w", candidateID, err)
	}
	return on, nil
}

// SetRemotePreference sets candidate_profiles.remote_preference.
func SetRemotePreference(ctx context.Context, db *sql.DB, key, pref string) error {
	res, err := db.ExecContext(ctx, `UPDATE candidate_profiles SET remote_preference = $2, updated_at = now()
		WHERE id = (`+oneProfileID+`)`, key, pref)
	if err != nil {
		return fmt.Errorf("remote preference %s: %w", key, err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrProfileNotFound
	}
	return nil
}

// AddPreferredCountries appends ISO-2 countries to the candidate's
// preferred countries (kept as written; duplicates skipped). The write is a
// compare-and-set on the current value, retrying from the committed value
// when another widening wins, so concurrent widenings both land without a
// row lock.
func AddPreferredCountries(ctx context.Context, db *sql.DB, key string, add []string) error {
	const maxAttempts = 32
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("preferred countries %s: %w", key, err)
	}
	defer func() { _ = tx.Rollback() }()
	for attempt := 0; attempt < maxAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		var id, current string
		err = tx.QueryRowContext(ctx, `SELECT id, COALESCE(preferred_countries, '') FROM candidate_profiles
			WHERE id = (`+oneProfileID+`)`, key).Scan(&id, &current)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrProfileNotFound
		}
		if err != nil {
			return fmt.Errorf("preferred countries %s: %w", key, err)
		}
		merged, changed := mergePreferredCountries(current, add)
		if !changed {
			if err := tx.Commit(); err != nil {
				return fmt.Errorf("preferred countries %s: %w", key, err)
			}
			return nil
		}
		res, err := tx.ExecContext(ctx, `UPDATE candidate_profiles SET preferred_countries = $2, updated_at = now()
			WHERE id = $1 AND COALESCE(preferred_countries, '') = $3`,
			id, joinCSV(merged), current)
		if err != nil {
			return fmt.Errorf("preferred countries %s: %w", key, err)
		}
		if n, err := res.RowsAffected(); err == nil && n == 1 {
			if err := tx.Commit(); err != nil {
				return fmt.Errorf("preferred countries %s: %w", key, err)
			}
			return nil
		}
	}
	return fmt.Errorf("preferred countries %s: concurrent update contention", key)
}

func mergePreferredCountries(current string, add []string) ([]string, bool) {
	var merged []string
	have := map[string]bool{}
	for _, c := range append(strings.Split(current, ","), add...) {
		c = strings.TrimSpace(c)
		if c == "" {
			continue
		}
		k := strings.ToUpper(c)
		if cc := matching.CountryCode(c); cc != "" {
			k = cc
		}
		if have[k] {
			continue
		}
		have[k] = true
		merged = append(merged, c)
	}
	return merged, joinCSV(merged) != current
}

// oneProfileID selects the single candidate_profiles row a key ($1) names,
// the same row reads pick (profile_id first, then a legacy id).
const oneProfileID = `SELECT id FROM candidate_profiles WHERE ` + domain.CandidateKeyWhere + ` ` + domain.CandidateKeyPick

// MarkFirstMatchOwed records that the empty shortlist promised this
// candidate an email when their first match fits. Only a candidate who has
// seen the empty state is owed one: rows default to not owed, so existing
// candidates (and new ones whose shortlist was never empty) get no one-off
// first-match email. Idempotent: an existing promise keeps its timestamp.
// quiet is the alert delay of the candidate's tier: while a first-match
// alert claimed within it is still on its way (a free-tier alert waits that
// long, and its match may not show yet), no new promise is made.
func MarkFirstMatchOwed(ctx context.Context, db *sql.DB, key string, quiet time.Duration) error {
	_, err := db.ExecContext(ctx, `UPDATE candidate_profiles SET first_match_owed_at = now()
		WHERE id = (`+oneProfileID+`) AND first_match_owed_at IS NULL
		  AND (first_match_alerted_at IS NULL OR first_match_alerted_at <= now() - make_interval(secs => $2))`,
		key, quiet.Seconds())
	if err != nil {
		return fmt.Errorf("first match owed %s: %w", key, err)
	}
	return nil
}

// FirstMatchEmailPending reports whether the empty state can tell the
// candidate an email is coming: a first-match promise is outstanding, or a
// first-match alert claimed within quiet is still on its way, and they
// accept email (digests not off, email channel on).
func FirstMatchEmailPending(ctx context.Context, db *sql.DB, key string, quiet time.Duration) (bool, error) {
	var pending bool
	err := db.QueryRowContext(ctx, `SELECT (first_match_owed_at IS NOT NULL
			OR first_match_alerted_at > now() - make_interval(secs => $2))
		AND COALESCE(email_digest, 'weekly') <> 'off' AND COALESCE(comm_email, true)
		FROM candidate_profiles WHERE `+domain.CandidateKeyWhere+` `+domain.CandidateKeyPick, key, quiet.Seconds()).Scan(&pending)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("first match pending %s: %w", key, err)
	}
	return pending, nil
}

// Shortlister reads whether a candidate's shortlist shows a match (*matching.Store).
type Shortlister interface {
	HasShownMatch(ctx context.Context, candidateID string, window int, minScore float64) (bool, error)
}

// SettleFirstMatchPromise drops an outstanding first-match promise once the
// candidate's shortlist (at floor) shows a match: a refresh, a widening or a
// digest run that found one kept the promise another way. window is the
// free tier's visible count for an unpaid candidate (0: paid, the whole
// shortlist): matches marked "not for me" keep their rank but show nothing.
func SettleFirstMatchPromise(ctx context.Context, db *sql.DB, sl Shortlister, key string, window int, floor float64) error {
	shown, err := sl.HasShownMatch(ctx, key, window, floor)
	if err != nil {
		return fmt.Errorf("first match settle %s: %w", key, err)
	}
	if !shown {
		return nil
	}
	return ClearFirstMatchOwed(ctx, db, key)
}

// FirstMatchAlertOwed reports whether the candidate was promised a
// first-match email by the empty state (and has not been sent it since) and
// still accepts email (digests not off, email channel on).
func FirstMatchAlertOwed(ctx context.Context, db *sql.DB, key string) (bool, error) {
	var owed bool
	err := db.QueryRowContext(ctx, `SELECT first_match_owed_at IS NOT NULL
		AND COALESCE(email_digest, 'weekly') <> 'off' AND COALESCE(comm_email, true)
		FROM candidate_profiles WHERE `+domain.CandidateKeyWhere+` `+domain.CandidateKeyPick, key).Scan(&owed)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("first match owed %s: %w", key, err)
	}
	return owed, nil
}

// ClaimFirstMatchAlert takes the candidate's first-match promise right
// before the send: it clears the owed marker and stamps
// first_match_alerted_at. False when nothing is owed, or a concurrent
// fan-out claimed it first. The claim is one conditional UPDATE (row lock +
// re-check of first_match_owed_at under READ COMMITTED), so of any number of
// concurrent claimers exactly one sees RowsAffected == 1: the email is sent
// at most once per promise. A send that fails is restored
// (RestoreFirstMatchAlert) and may be retried by the next match; a process
// that dies between the claim and the send loses that one email (at most
// once, never twice).
func ClaimFirstMatchAlert(ctx context.Context, db *sql.DB, key string) (bool, error) {
	res, err := db.ExecContext(ctx, `UPDATE candidate_profiles SET first_match_owed_at = NULL, first_match_alerted_at = now()
		WHERE id = (`+oneProfileID+`) AND first_match_owed_at IS NOT NULL`, key)
	if err != nil {
		return false, fmt.Errorf("first match alert %s: %w", key, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("first match alert %s: %w", key, err)
	}
	return n == 1, nil
}

// RestoreFirstMatchAlert puts a claimed promise back after a send that
// failed (not sent, not queued), so the next match keeps it.
func RestoreFirstMatchAlert(ctx context.Context, db *sql.DB, key string) error {
	_, err := db.ExecContext(ctx, `UPDATE candidate_profiles SET first_match_owed_at = now()
		WHERE id = (`+oneProfileID+`) AND first_match_owed_at IS NULL`, key)
	if err != nil {
		return fmt.Errorf("first match restore %s: %w", key, err)
	}
	return nil
}

// ClearFirstMatchOwed drops an outstanding first-match promise without
// sending it: the candidate already has a match on their shortlist (a
// widening, or an every-match alert, kept the promise another way).
func ClearFirstMatchOwed(ctx context.Context, db *sql.DB, key string) error {
	_, err := db.ExecContext(ctx, `UPDATE candidate_profiles SET first_match_owed_at = NULL
		WHERE id = (`+oneProfileID+`) AND first_match_owed_at IS NOT NULL`, key)
	if err != nil {
		return fmt.Errorf("first match clear %s: %w", key, err)
	}
	return nil
}
