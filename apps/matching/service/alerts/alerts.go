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

	"github.com/stawi-opportunities/opportunities/pkg/background"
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
	// Country is the candidate's country (ISO alpha-2, "" unknown), which
	// prices the teaser's Starter offer (nil or "": the USD price).
	Country func(ctx context.Context, candidateID string) string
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
// (except two racing across a window boundary).
func (d *Dispatcher) enqueue(ctx context.Context, a Alert, delay time.Duration) error {
	if d.DB == nil {
		return errors.New("alerts: no outbox database")
	}
	payload, err := json.Marshal(a)
	if err != nil {
		return fmt.Errorf("alerts: encode: %w", err)
	}
	err = d.DB(ctx, false).WithContext(ctx).Exec(`
INSERT INTO match_alert_outbox (id, candidate_id, dedupe_key, payload, status, next_attempt_at)
SELECT ?, ?, ?, ?::jsonb, ?, now() + make_interval(secs => ?)
WHERE NOT EXISTS (
  SELECT 1 FROM match_alert_outbox
   WHERE candidate_id = ? AND dedupe_key LIKE ? AND created_at > now() - make_interval(secs => ?)
)
ON CONFLICT (dedupe_key) DO NOTHING`,
		xid.New().String(), a.CandidateID,
		a.CandidateID+teaserKey+strconv.FormatInt(d.now().Unix()/max(int64(delay.Seconds()), 1), 10), string(payload),
		leasedoutbox.Pending, delay.Seconds(),
		a.CandidateID, likeEscape(a.CandidateID)+likeEscape(teaserKey)+"%", delay.Seconds()).Error
	if err != nil {
		return fmt.Errorf("alerts: enqueue: %w", err)
	}
	return nil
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
	// The claim reads the matches as stored: the listing as it is now and
	// the score the floor was checked against.
	claimed, err := d.Claims.ClaimAlertMatches(ctx, a.CandidateID, ids, d.MinScore, matching.PaidAlertMaxMatches)
	if err != nil {
		return false, fmt.Errorf("alerts: claim: %w", err)
	}
	if len(claimed) == 0 {
		return false, nil // every strong match in it was alerted already
	}
	site := strings.TrimRight(d.SiteURL, "/")
	claimedIDs := make([]string, 0, len(claimed))
	matches := make([]any, 0, len(claimed))
	for _, m := range claimed {
		claimedIDs = append(claimedIDs, m.OpportunityID)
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
		if rErr := d.Claims.ReleaseAlertMatches(ctx, a.CandidateID, claimedIDs); rErr != nil {
			util.Log(ctx).WithError(rErr).WithField("candidate_id", a.CandidateID).
				Error("alerts: release failed after a failed send; those matches will not be alerted")
		}
		return false, err
	}
	return true, nil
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
	m, ok, err := d.Claims.ClaimTeaserMatch(ctx, a.CandidateID, d.MinScore, foundBefore, skip)
	if err != nil {
		return false, fmt.Errorf("alerts: claim teaser: %w", err)
	}
	if !ok {
		return false, d.restore(ctx, a)
	}
	release := func() {
		if rErr := d.Claims.ReleaseAlertMatches(ctx, a.CandidateID, []string{m.OpportunityID}); rErr != nil {
			util.Log(ctx).WithError(rErr).WithField("candidate_id", a.CandidateID).
				Error("alerts: teaser release failed after a failed send; that match will not be named again")
		}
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
		"price":         StarterPrice(country),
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

// StarterPrice is the monthly Starter price a payer in country is charged
// by default, as people read it ("KES 1,300", "US$10").
func StarterPrice(country string) string {
	p := billing.PriceFor(starterPlan(), strings.ToUpper(strings.TrimSpace(country)))
	return billing.FormatPrice(p.AmountMinor, p.Currency)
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
		}
	}
	return sent, nil
}

// Loop drains due alerts every interval and drops settled rows after 30
// days. Register it through background.Option.
func (d *Dispatcher) Loop(interval time.Duration) background.Loop {
	return background.Loop{Name: "match-alert-outbox", Run: func(ctx context.Context) error {
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			for {
				n, err := d.DeliverDue(ctx, 100)
				if err != nil {
					util.Log(ctx).WithError(err).Warn("alerts: outbox drain failed")
				}
				if err != nil || n < 100 {
					break
				}
			}
			if err := d.DB(ctx, false).WithContext(ctx).Exec(
				`DELETE FROM match_alert_outbox WHERE status IN (?, ?) AND modified_at < now() - make_interval(secs => ?)`,
				leasedoutbox.Sent, leasedoutbox.Failed, settledRetained.Seconds()).Error; err != nil && ctx.Err() == nil {
				util.Log(ctx).WithError(err).Warn("alerts: outbox retention sweep failed")
			}
			select {
			case <-ctx.Done():
				return nil
			case <-t.C:
			}
		}
	}}
}
