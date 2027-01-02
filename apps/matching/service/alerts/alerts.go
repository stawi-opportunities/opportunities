// Package alerts sends match alerts for all three match paths: the HTTP
// match, the preference rematch and the new job fan-out. Alerts are precise
// (owner decision 2026-12-09): one excellent match beats several the seeker
// will not look at.
//
// A paid candidate's alert (template matches.ready) goes out at once and
// names at most matching.PaidAlertMaxMatches matches at or above the alert
// floor (MATCHING_ALERT_MIN_SCORE), best first, never one already alerted;
// with nothing qualifying nothing is sent.
//
// A free (unsubscribed) candidate gets no match alerts, only a teaser
// (template matches.free): once per free-tier delay (ui/data/free_tier.json
// alertDelayHours) at most, and that delay after the match that triggered it,
// their best strong match found by then, without the fit score or apply
// link, with how many more strong matches they have, the local Starter price
// and a one-tap subscribe link. No strong match, no teaser.
package alerts

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"buf.build/gen/go/antinvestor/notification/connectrpc/go/v2/notification/v1/notificationv1connect"
	notificationv1 "buf.build/gen/go/antinvestor/notification/protocolbuffers/go/notification/v1"
	"github.com/pitabwire/util"
	"github.com/rs/xid"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/billing"
	"github.com/stawi-opportunities/opportunities/pkg/freetier"
	"github.com/stawi-opportunities/opportunities/pkg/leasedoutbox"
	"github.com/stawi-opportunities/opportunities/pkg/matching"
	"github.com/stawi-opportunities/opportunities/pkg/notify"
	"github.com/stawi-opportunities/opportunities/pkg/telemetry"
)

// Match is one match in an alert.
type Match struct {
	CanonicalID string  `json:"canonical_id"`
	Title       string  `json:"title,omitempty"`
	Company     string  `json:"company,omitempty"`
	ApplyURL    string  `json:"apply_url,omitempty"`
	Slug        string  `json:"slug,omitempty"`
	Score       float64 `json:"score,omitempty"`
}

// Alert is one match alert for one candidate (the match key their matches
// are stored under).
type Alert struct {
	CandidateID string  `json:"candidate_id"`
	BatchID     string  `json:"batch_id"`
	Matches     []Match `json:"matches"`
	// FirstMatch marks the alert promised by the empty shortlist ("we'll
	// email you when one fits"): it goes to candidates who have not turned on
	// every-match alerts, so delivery re-checks WantsFirstMatch instead.
	FirstMatch bool `json:"first_match,omitempty"`
	// RecommendationID is the pending recommendation reservation held for a
	// queued alert (internal outbox bookkeeping; never sent to the notification
	// service).
	RecommendationID string `json:"recommendation_id,omitempty"`
}

const (
	deliverLease    = 2 * time.Minute
	maxAttempts     = 8
	retryBase       = time.Minute
	retryCap        = time.Hour
	settledRetained = 30 * 24 * time.Hour
	// teaserKey marks a free teaser's outbox dedupe key
	// (candidate|teaser|window).
	teaserKey = "|teaser|"
)

var outbox = leasedoutbox.Table{Name: matching.MatchAlertOutboxRecord{}.TableName(), MaxAttempts: maxAttempts}

// Claimer records which matches a candidate was alerted to, so none is
// named twice (*matching.Store).
type Claimer interface {
	ClaimAlertMatches(ctx context.Context, candidateID string, opportunityIDs []string, minScore float64, limit int) ([]matching.DigestMatch, error)
	ReleaseAlertMatches(ctx context.Context, candidateID string, opportunityIDs []string) error
	ClaimTeaserMatch(ctx context.Context, candidateID string, minScore float64, foundBefore time.Time, skip []string) (matching.DigestMatch, bool, error)
	CountStrongMatches(ctx context.Context, candidateID string, minScore float64, exclude []string) (int, error)
}

// RecommendationGate enforces the discovery policy: one pending
// recommendation at a time and active jobs below the candidate's
// active_job_limit. *matching.Store implements it.
type RecommendationGate interface {
	EligibleForDiscovery(ctx context.Context, candidateID string) (bool, error)
	ReserveRecommendation(ctx context.Context, candidateID, opportunityID, matchID, batchID string) (string, bool, error)
	EnsureRecommendation(ctx context.Context, existingID, candidateID, batchID string) (string, bool, error)
	ConfirmRecommendation(ctx context.Context, id, candidateID, opportunityID, matchID string) (bool, error)
	ReleaseRecommendation(ctx context.Context, id, status, reason string) error
	ExpireClosedRecommendations(ctx context.Context, limit int) (int64, error)
}

// Dispatcher delivers match alerts.
type Dispatcher struct {
	Notify    notificationv1connect.NotificationServiceClient
	Templates notify.Templates
	// ProfileID maps candidate id to the platform profile id (nil: same id).
	ProfileID func(ctx context.Context, candidateID string) string
	SiteURL   string
	// SubscribeURL is the teaser's one-tap subscribe link (empty:
	// <SiteURL>/dashboard/?renew=starter#billing, which opens Starter
	// checkout once the seeker is signed in).
	SubscribeURL string
	// MinScore is the alert floor (MATCHING_ALERT_MIN_SCORE; see
	// matching.AlertFloor).
	MinScore float64
	// Claims records alerted matches. Required: without it no alert is
	// sent, since nothing could stop a match being named twice.
	Claims Claimer
	// Recommendations enforces the pending-recommendation/active-job policy.
	// When nil and Claims implements RecommendationGate (as *matching.Store
	// does), Claims is used.
	Recommendations RecommendationGate
	// Country is the candidate's country (ISO alpha-2, "" unknown), which
	// prices the teaser's Starter offer (nil or "": the USD price).
	Country func(ctx context.Context, candidateID string) string
	// Markets adds what mobile money charges today to the teaser's price.
	Markets billing.Markets
	// FreeTier decides who has paid and the teaser delay (nil fails closed:
	// every candidate is unpaid).
	FreeTier *freetier.Gate
	// DB holds match_alert_outbox. Required when FreeTier delays alerts.
	DB func(ctx context.Context, readOnly bool) *gorm.DB
	// WantsAlerts says whether a paid candidate turned on every-match alerts;
	// checked at delivery (nil: yes).
	WantsAlerts func(ctx context.Context, candidateID string) bool
	// WantsFirstMatch is checked instead for a paid FirstMatch alert (nil:
	// yes): the candidate still accepts email from Stawi CV.
	WantsFirstMatch func(ctx context.Context, candidateID string) bool
	// WantsTeaser says whether a free candidate still accepts email from
	// Stawi CV; checked when the teaser falls due (nil: yes).
	WantsTeaser func(ctx context.Context, candidateID string) bool
	// Hidden lists the listings the candidate marked "not for me"; they are
	// left out of every alert, including one queued before the vote (nil:
	// none are).
	Hidden func(ctx context.Context, candidateID string) (map[string]struct{}, error)
	// RestoreFirstMatch puts back the empty shortlist's first-match promise
	// (candidatestore.RestoreFirstMatchAlert) when a FirstMatch alert sends
	// nothing (every listing in it rejected or too weak), so the next strong
	// match keeps the promise (nil: the promise stays used).
	RestoreFirstMatch func(ctx context.Context, candidateID string) error
	// Now is the clock (nil: time.Now).
	Now func() time.Time
}

func (d *Dispatcher) now() time.Time {
	if d.Now != nil {
		return d.Now()
	}
	return time.Now()
}

func (d *Dispatcher) gate() RecommendationGate {
	if d == nil {
		return nil
	}
	if d.Recommendations != nil {
		return d.Recommendations
	}
	if g, ok := d.Claims.(RecommendationGate); ok {
		return g
	}
	return nil
}

// CanOffer reports whether the candidate may be offered a new job right now
// (no pending recommendation, active jobs below the limit, no active
// interview/offer). It fails closed on a policy lookup error.
func (d *Dispatcher) CanOffer(ctx context.Context, candidateID string) bool {
	gate := d.gate()
	if gate == nil {
		return true
	}
	ok, err := gate.EligibleForDiscovery(ctx, candidateID)
	if err != nil {
		util.Log(ctx).WithError(err).WithField("candidate_id", candidateID).
			Warn("alerts: discovery eligibility lookup failed; no alert sent")
		return false
	}
	return ok
}

// Qualifies reports whether a match scoring score may be named in an alert.
func (d *Dispatcher) Qualifies(score float64) bool {
	return d != nil && score >= matching.AlertFloor(d.MinScore)
}

// TeaserCandidate reports whether the candidate is free (unsubscribed) and
// still accepts email: one a new strong match may earn a teaser. A failed
// tier lookup answers no (the match is not lost: the next one asks again).
func (d *Dispatcher) TeaserCandidate(ctx context.Context, candidateID string) bool {
	if d == nil {
		return false
	}
	paid, err := d.FreeTier.Paid(ctx, candidateID)
	return err == nil && !paid && d.wants(ctx, d.WantsTeaser, candidateID)
}

// strong keeps the matches at or above the alert floor, best first.
func (d *Dispatcher) strong(ms []Match) []Match {
	out := make([]Match, 0, len(ms))
	for _, m := range ms {
		if d.Qualifies(m.Score) {
			out = append(out, m)
		}
	}
	slices.SortStableFunc(out, func(a, b Match) int { return cmp.Compare(b.Score, a.Score) })
	return out
}

// hidden returns the listings the candidate marked "not for me". A failed
// lookup returns the error: nothing is sent now (fail closed — a queued alert
// is retried, an immediate one is covered by the digest; see "Fail
// behaviour" in pkg/matching/feedback.go).
func (d *Dispatcher) hidden(ctx context.Context, candidateID string) (map[string]struct{}, error) {
	if d.Hidden == nil {
		return nil, nil
	}
	h, err := d.Hidden(ctx, candidateID)
	if err != nil {
		telemetry.RecordFeedbackLookupFailed(telemetry.FeedbackPathAlerts)
		return nil, fmt.Errorf("alerts: match feedback: %w", err)
	}
	return h, nil
}

// restore gives back a FirstMatch alert's promise when it sent nothing.
func (d *Dispatcher) restore(ctx context.Context, a Alert) error {
	if !a.FirstMatch || d.RestoreFirstMatch == nil {
		return nil
	}
	if err := d.RestoreFirstMatch(ctx, a.CandidateID); err != nil {
		return fmt.Errorf("alerts: restore first-match promise: %w", err)
	}
	return nil
}

// Send delivers a now when the candidate has paid (or alerts are not
// delayed), and otherwise queues the free teaser for the free-tier delay. A
// failed tier lookup queues it: the delivery re-checks the tier, so a paid
// user loses nothing but time, and an unpaid one is only ever sent the
// teaser. An alert without a match at or above the floor does nothing.
func (d *Dispatcher) Send(ctx context.Context, a Alert) error {
	if d == nil || d.Notify == nil {
		return nil
	}
	if d.Claims == nil {
		util.Log(ctx).WithField("candidate_id", a.CandidateID).Error("alerts: no alert receipts store; alert not sent")
		return nil
	}
	a.Matches = d.strong(a.Matches)
	if len(a.Matches) == 0 {
		return d.restore(ctx, a)
	}
	if gate := d.gate(); gate != nil {
		ok, err := gate.EligibleForDiscovery(ctx, a.CandidateID)
		if err != nil {
			return fmt.Errorf("alerts: discovery eligibility: %w", err)
		}
		if !ok {
			return d.restore(ctx, a)
		}
	}
	delay := d.FreeTier.Lim().AlertDelay()
	if delay <= 0 {
		_, err := d.deliver(ctx, a, "", d.now())
		return err
	}
	paid, err := d.FreeTier.Paid(ctx, a.CandidateID)
	if err != nil {
		util.Log(ctx).WithError(err).WithField("candidate_id", a.CandidateID).
			Warn("alerts: tier lookup failed; queueing the alert for the free-tier delay")
	}
	if err == nil && paid {
		_, err := d.deliverPaid(ctx, a, "")
		return err
	}
	if err == nil && !d.wants(ctx, d.WantsTeaser, a.CandidateID) {
		return nil
	}
	return d.enqueue(ctx, a, delay)
}

// enqueue queues a free teaser due after delay: one per candidate and delay
// window. The key (candidate|teaser|window number) lets one of any racing
// inserts win, and a teaser queued or sent within the last delay holds back
// one in the next window too, so two never land closer than the delay
// (except two racing across a window boundary). A candidate with a pending
// recommendation or any queued alert is not queued again: the pending
// recommendation slot is reserved before the row is written.
func (d *Dispatcher) enqueue(ctx context.Context, a Alert, delay time.Duration) error {
	if d.DB == nil {
		return errors.New("alerts: no outbox database")
	}
	gate := d.gate()
	if gate != nil {
		recID, ok, err := gate.ReserveRecommendation(ctx, a.CandidateID, "", "", a.BatchID)
		if err != nil {
			return fmt.Errorf("alerts: reserve recommendation: %w", err)
		}
		if !ok {
			return nil
		}
		a.RecommendationID = recID
	}
	payload, err := json.Marshal(a)
	if err != nil {
		d.releaseRecommendation(ctx, gate, a.RecommendationID, "released", "encode_failed")
		return fmt.Errorf("alerts: encode: %w", err)
	}
	res := d.DB(ctx, false).WithContext(ctx).Exec(`
INSERT INTO match_alert_outbox (id, candidate_id, dedupe_key, payload, status, next_attempt_at)
SELECT ?, ?, ?, ?::jsonb, ?, now() + make_interval(secs => ?)
WHERE NOT EXISTS (
  SELECT 1 FROM match_alert_outbox
   WHERE candidate_id = ? AND dedupe_key LIKE ? AND created_at > now() - make_interval(secs => ?)
)
AND NOT EXISTS (
  SELECT 1 FROM match_alert_outbox
   WHERE candidate_id = ? AND status = ?
)
ON CONFLICT (dedupe_key) DO NOTHING`,
		xid.New().String(), a.CandidateID,
		a.CandidateID+teaserKey+strconv.FormatInt(d.now().Unix()/max(int64(delay.Seconds()), 1), 10), string(payload),
		leasedoutbox.Pending, delay.Seconds(),
		a.CandidateID, likeEscape(a.CandidateID)+likeEscape(teaserKey)+"%", delay.Seconds(),
		a.CandidateID, leasedoutbox.Pending)
	if res.Error != nil {
		d.releaseRecommendation(ctx, gate, a.RecommendationID, "released", "enqueue_failed")
		return fmt.Errorf("alerts: enqueue: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		d.releaseRecommendation(ctx, gate, a.RecommendationID, "released", "already_queued")
	}
	return nil
}

// releaseRecommendation clears a reservation when a send/queue does not
// happen; errors are logged (the alert path already decided not to send).
func (d *Dispatcher) releaseRecommendation(ctx context.Context, gate RecommendationGate, id, status, reason string) {
	if gate == nil || id == "" {
		return
	}
	if err := gate.ReleaseRecommendation(ctx, id, status, reason); err != nil {
		util.Log(ctx).WithError(err).WithField("recommendation_id", id).
			Warn("alerts: release recommendation failed")
	}
}

func likeEscape(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

// deliver sends a as the candidate's tier allows: a paid alert with the best
// unalerted strong matches, a free teaser with their best strong match found
// by foundBefore. id, when set, is the outbox row id: the notification
// service stores a repeated id once.
func (d *Dispatcher) deliver(ctx context.Context, a Alert, id string, foundBefore time.Time) (bool, error) {
	if d.Claims == nil {
		util.Log(ctx).WithField("candidate_id", a.CandidateID).Error("alerts: no alert receipts store; alert not sent")
		return false, nil
	}
	paid, err := d.FreeTier.Paid(ctx, a.CandidateID)
	if err != nil {
		return false, fmt.Errorf("alerts: tier: %w", err)
	}
	if paid {
		return d.deliverPaid(ctx, a, id)
	}
	return d.deliverTeaser(ctx, a, id, foundBefore)
}

func (d *Dispatcher) wants(ctx context.Context, f func(context.Context, string) bool, candidateID string) bool {
	return f == nil || f(ctx, candidateID)
}

func (d *Dispatcher) deliverPaid(ctx context.Context, a Alert, id string) (bool, error) {
	wants := d.WantsAlerts
	if a.FirstMatch {
		wants = d.WantsFirstMatch
	}
	if !d.wants(ctx, wants, a.CandidateID) {
		return false, nil
	}
	hidden, err := d.hidden(ctx, a.CandidateID)
	if err != nil {
		return false, err
	}
	seen := make(map[string]bool, len(a.Matches))
	ids := make([]string, 0, len(a.Matches))
	for _, m := range d.strong(a.Matches) {
		if _, h := hidden[m.CanonicalID]; h || seen[m.CanonicalID] {
			continue
		}
		seen[m.CanonicalID] = true
		ids = append(ids, m.CanonicalID)
	}
	if len(ids) == 0 {
		return false, d.restore(ctx, a)
	}
	gate := d.gate()
	var recID string
	if gate != nil {
		var ok bool
		recID, ok, err = gate.EnsureRecommendation(ctx, a.RecommendationID, a.CandidateID, a.BatchID)
		if err != nil {
			return false, fmt.Errorf("alerts: ensure recommendation: %w", err)
		}
		if !ok {
			if a.RecommendationID != "" {
				d.releaseRecommendation(ctx, gate, a.RecommendationID, "released", "not_eligible")
			}
			return false, nil
		}
	}
	// The claim reads the matches as stored: the listing as it is now and
	// the score the floor was checked against.
	claimed, err := d.Claims.ClaimAlertMatches(ctx, a.CandidateID, ids, d.MinScore, matching.PaidAlertMaxMatches)
	if err != nil {
		d.releaseRecommendation(ctx, gate, recID, "released", "claim_failed")
		return false, fmt.Errorf("alerts: claim: %w", err)
	}
	if len(claimed) == 0 {
		d.releaseRecommendation(ctx, gate, recID, "released", "no_match")
		return false, nil // every strong match in it was alerted already
	}
	if gate != nil {
		ok, cErr := gate.ConfirmRecommendation(ctx, recID, a.CandidateID, claimed[0].OpportunityID, claimed[0].MatchID)
		if cErr != nil {
			d.releaseClaimed(ctx, a.CandidateID, claimed)
			d.releaseRecommendation(ctx, gate, recID, "released", "confirm_failed")
			return false, fmt.Errorf("alerts: confirm recommendation: %w", cErr)
		}
		if !ok {
			d.releaseClaimed(ctx, a.CandidateID, claimed)
			d.releaseRecommendation(ctx, gate, recID, "released", "not_eligible")
			return false, nil
		}
	}
	site := strings.TrimRight(d.SiteURL, "/")
	matches := make([]any, 0, len(claimed))
	for _, m := range claimed {
		matches = append(matches, map[string]any{
			"canonical_id": m.OpportunityID, "title": m.Title, "company": m.Company, "slug": m.Slug,
			"job_url": jobURL(site, m.Slug), "apply_url": m.ApplyURL,
			"score": m.Score, "fit_pct": FitPercent(m.Score),
		})
	}
	vars := map[string]any{
		"candidate_id":   a.CandidateID,
		"match_batch_id": a.BatchID,
		"dashboard_url":  site + "/dashboard/#matches",
		"matches":        matches,
		"count":          float64(len(matches)),
		"several":        len(matches) > 1,
	}
	if err := d.send(ctx, id, d.Templates.Ready(), a.CandidateID, vars); err != nil {
		d.releaseClaimed(ctx, a.CandidateID, claimed)
		d.releaseRecommendation(ctx, gate, recID, "released", "send_failed")
		return false, err
	}
	return true, nil
}

func (d *Dispatcher) releaseClaimed(ctx context.Context, candidateID string, claimed []matching.DigestMatch) {
	if len(claimed) == 0 {
		return
	}
	ids := make([]string, 0, len(claimed))
	for _, m := range claimed {
		ids = append(ids, m.OpportunityID)
	}
	if rErr := d.Claims.ReleaseAlertMatches(ctx, candidateID, ids); rErr != nil {
		util.Log(ctx).WithError(rErr).WithField("candidate_id", candidateID).
			Error("alerts: release failed after a failed send; those matches will not be alerted")
	}
}

func (d *Dispatcher) deliverTeaser(ctx context.Context, a Alert, id string, foundBefore time.Time) (bool, error) {
	if !d.wants(ctx, d.WantsTeaser, a.CandidateID) {
		return false, nil
	}
	hidden, err := d.hidden(ctx, a.CandidateID)
	if err != nil {
		return false, err
	}
	skip := make([]string, 0, len(hidden))
	for h := range hidden {
		skip = append(skip, h)
	}
	gate := d.gate()
	var recID string
	if gate != nil {
		var ok bool
		recID, ok, err = gate.EnsureRecommendation(ctx, a.RecommendationID, a.CandidateID, a.BatchID)
		if err != nil {
			return false, fmt.Errorf("alerts: ensure recommendation: %w", err)
		}
		if !ok {
			if a.RecommendationID != "" {
				d.releaseRecommendation(ctx, gate, a.RecommendationID, "released", "not_eligible")
			}
			return false, nil
		}
	}
	m, ok, err := d.Claims.ClaimTeaserMatch(ctx, a.CandidateID, d.MinScore, foundBefore, skip)
	if err != nil {
		d.releaseRecommendation(ctx, gate, recID, "released", "claim_failed")
		return false, fmt.Errorf("alerts: claim teaser: %w", err)
	}
	if !ok {
		d.releaseRecommendation(ctx, gate, recID, "released", "no_match")
		return false, d.restore(ctx, a)
	}
	if gate != nil {
		confirmed, cErr := gate.ConfirmRecommendation(ctx, recID, a.CandidateID, m.OpportunityID, m.MatchID)
		if cErr != nil {
			d.releaseClaimed(ctx, a.CandidateID, []matching.DigestMatch{m})
			d.releaseRecommendation(ctx, gate, recID, "released", "confirm_failed")
			return false, fmt.Errorf("alerts: confirm recommendation: %w", cErr)
		}
		if !confirmed {
			d.releaseClaimed(ctx, a.CandidateID, []matching.DigestMatch{m})
			d.releaseRecommendation(ctx, gate, recID, "released", "not_eligible")
			return false, nil
		}
	}
	release := func() {
		d.releaseClaimed(ctx, a.CandidateID, []matching.DigestMatch{m})
		d.releaseRecommendation(ctx, gate, recID, "released", "send_failed")
	}
	more, err := d.Claims.CountStrongMatches(ctx, a.CandidateID, d.MinScore, []string{m.OpportunityID})
	if err != nil {
		release()
		return false, fmt.Errorf("alerts: count strong matches: %w", err)
	}
	country := ""
	if d.Country != nil {
		country = d.Country(ctx, a.CandidateID)
	}
	site := strings.TrimRight(d.SiteURL, "/")
	subscribe := d.SubscribeURL
	if subscribe == "" {
		subscribe = site + "/dashboard/?renew=" + string(billing.PlanStarter) + "#billing"
	}
	job := jobURL(site, m.Slug)
	vars := map[string]any{
		"candidate_id":   a.CandidateID,
		"match_batch_id": a.BatchID,
		"dashboard_url":  site + "/dashboard/#matches",
		"title":          m.Title,
		"company":        m.Company,
		"job_url":        job,
		"matches": []any{map[string]any{
			"canonical_id": m.OpportunityID, "title": m.Title, "company": m.Company,
			"slug": m.Slug, "job_url": job,
		}},
		"count":         float64(1),
		"more_count":    float64(more),
		"more_plural":   more > 1,
		"delay_text":    DelayText(d.FreeTier.Lim().AlertDelay()),
		"plan_name":     starterPlan().Name,
		"price":         d.Markets.For(ctx, country, "").PriceToday(starterPlan(), country),
		"subscribe_url": subscribe,
	}
	if err := d.send(ctx, id, d.Templates.Free(), a.CandidateID, vars); err != nil {
		release()
		return false, err
	}
	return true, nil
}

func (d *Dispatcher) send(ctx context.Context, id, template, candidateID string, vars map[string]any) error {
	profileID := candidateID
	if d.ProfileID != nil {
		profileID = d.ProfileID(ctx, candidateID)
	}
	// No channel is named: service-notification delivers on the channel of
	// the profile's contact (WhatsApp for a phone, through the template's
	// extra.whatsapp; email for an email address).
	return notify.Send(ctx, d.Notify, notify.Message{
		ID:          id,
		Template:    template,
		ProfileID:   profileID,
		Variables:   vars,
		Priority:    notificationv1.PRIORITY_HIGH,
		PrioritySet: true,
	})
}

// jobURL is the public listing page of slug ("" without one).
func jobURL(site, slug string) string {
	if slug == "" {
		return site + "/jobs/"
	}
	return site + "/jobs/" + url.PathEscape(slug) + "/"
}

// FitPercent is score (0–1) as the whole percentage shown to seekers.
func FitPercent(score float64) float64 { return math.Round(score * 100) }

// DelayText reads the free-tier delay as people say it ("2 days", "6 hours").
func DelayText(delay time.Duration) string {
	h := int(delay.Hours())
	switch {
	case h > 0 && h%24 == 0 && h/24 == 1:
		return "1 day"
	case h > 0 && h%24 == 0:
		return strconv.Itoa(h/24) + " days"
	case h == 1:
		return "1 hour"
	}
	return strconv.Itoa(h) + " hours"
}

func starterPlan() billing.Plan {
	if p, ok := billing.PlanByID(billing.PlanStarter); ok {
		return p
	}
	return billing.Plan{ID: billing.PlanStarter, Name: "Starter"}
}

// DeliverDue sends up to limit queued alerts whose delay has passed and
// returns how many it sent. Concurrent callers (replicas) never send the
// same row twice; a failed send is retried with backoff.
func (d *Dispatcher) DeliverDue(ctx context.Context, limit int) (int, error) {
	if d == nil || d.DB == nil || d.Notify == nil {
		return 0, nil
	}
	db := d.DB(ctx, false).WithContext(ctx)
	token := xid.New().String()
	var rows []matching.MatchAlertOutboxRecord
	if err := outbox.Claim(db, token, deliverLease, limit, &rows); err != nil {
		return 0, err
	}
	sent := 0
	for _, row := range rows {
		if err := outbox.Renew(db, row.ID, token, deliverLease); err != nil {
			continue // another sender reclaimed it
		}
		var a Alert
		if err := json.Unmarshal(row.Payload, &a); err != nil {
			util.Log(ctx).WithError(err).WithField("id", row.ID).Error("alerts: undecodable outbox row; dropping it")
			_ = outbox.MarkSent(db, row.ID, token, nil)
			continue
		}
		ok, err := d.deliver(ctx, a, row.ID, row.CreatedAt)
		if err != nil {
			util.Log(ctx).WithError(err).WithField("id", row.ID).WithField("candidate_id", a.CandidateID).
				Warn("alerts: delayed alert delivery failed; will retry")
			_ = outbox.MarkFailed(db, row.ID, token, leasedoutbox.Backoff(retryBase, retryCap, row.Attempts), nil)
			continue
		}
		if err := outbox.MarkSent(db, row.ID, token, nil); err != nil {
			util.Log(ctx).WithError(err).WithField("id", row.ID).Warn("alerts: mark sent failed")
			continue
		}
		if ok {
			sent++
		} else {
			d.releaseRecommendation(ctx, d.gate(), a.RecommendationID, "released", "not_sent")
		}
	}
	return sent, nil
}

// SweepSummary is one alert-outbox sweep pass's outcome.
type SweepSummary struct {
	Sent                   int
	ExpiredRecommendations int64
	RetentionDeleted       int64
}

const (
	// SweepDefaultLimit bounds how many due alerts one Trustage pass delivers.
	SweepDefaultLimit = 500
	sweepBatchSize    = 100
)

// Sweep runs one bounded alert-outbox pass: expire closed pending
// recommendations, deliver up to limit due alerts in batches and delete
// settled rows past retention. It is the Trustage-scheduled replacement for
// the old in-process loop. Overlapping passes are safe through the outbox
// leases and unique dedupe keys; a failed claim answers an error so Trustage
// can retry. With no database configured it is a no-op.
func (d *Dispatcher) Sweep(ctx context.Context, limit int) (SweepSummary, error) {
	var sum SweepSummary
	if d == nil || d.DB == nil {
		return sum, nil
	}
	if limit <= 0 {
		limit = SweepDefaultLimit
	}
	if limit > SweepDefaultLimit {
		limit = SweepDefaultLimit
	}
	if gate := d.gate(); gate != nil {
		n, err := gate.ExpireClosedRecommendations(ctx, sweepBatchSize)
		if err != nil {
			if ctx.Err() == nil {
				util.Log(ctx).WithError(err).Warn("alerts: expire closed recommendations failed")
			}
		} else {
			sum.ExpiredRecommendations = n
			if n > 0 {
				util.Log(ctx).WithField("expired", n).Info("alerts: closed pending recommendations expired")
			}
		}
	}
	for sum.Sent < limit {
		batch := min(sweepBatchSize, limit-sum.Sent)
		n, err := d.DeliverDue(ctx, batch)
		if err != nil {
			return sum, fmt.Errorf("alerts: outbox sweep deliver due: %w", err)
		}
		sum.Sent += n
		if n < batch {
			break
		}
	}
	res := d.DB(ctx, false).WithContext(ctx).Exec(
		`DELETE FROM match_alert_outbox WHERE status IN (?, ?) AND modified_at < now() - make_interval(secs => ?)`,
		leasedoutbox.Sent, leasedoutbox.Failed, settledRetained.Seconds())
	if res.Error != nil {
		if ctx.Err() == nil {
			util.Log(ctx).WithError(res.Error).Warn("alerts: outbox retention sweep failed")
		}
		return sum, nil
	}
	sum.RetentionDeleted = res.RowsAffected
	return sum, nil
}
