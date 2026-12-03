// Package alerts sends the every-match alert (template matches.ready) for
// all three match paths: the HTTP match, the preference rematch and the new
// job fan-out. A paid candidate's alert goes out at once. An unpaid
// candidate's waits the free tier's alert delay (ui/data/free_tier.json
// alertDelayHours) in match_alert_outbox and is then delivered with only the
// matches their free shortlist unlocks.
package alerts

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"buf.build/gen/go/antinvestor/notification/connectrpc/go/v2/notification/v1/notificationv1connect"
	notificationv1 "buf.build/gen/go/antinvestor/notification/protocolbuffers/go/notification/v1"
	"github.com/pitabwire/util"
	"github.com/rs/xid"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/background"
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

// Alert is one match alert for one candidate (candidate_profiles.id).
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
)

var outbox = leasedoutbox.Table{Name: matching.MatchAlertOutboxRecord{}.TableName(), MaxAttempts: maxAttempts}

// Dispatcher delivers match alerts.
type Dispatcher struct {
	Notify    notificationv1connect.NotificationServiceClient
	Templates notify.Templates
	// ProfileID maps candidate id to the platform profile id (nil: same id).
	ProfileID func(ctx context.Context, candidateID string) string
	SiteURL   string
	// UpgradeURL is the pricing page a free-tier teaser links to (empty:
	// <SiteURL>/pricing/).
	UpgradeURL string
	// FreeTier decides who waits and what they see (nil fails closed: every
	// candidate is unpaid).
	FreeTier *freetier.Gate
	// DB holds match_alert_outbox. Required when FreeTier delays alerts.
	DB func(ctx context.Context, readOnly bool) *gorm.DB
	// WantsAlerts is re-checked when a delayed alert falls due (nil: yes).
	WantsAlerts func(ctx context.Context, candidateID string) bool
	// WantsFirstMatch is re-checked for a FirstMatch alert (nil: yes): the
	// candidate still accepts email from Stawi CV.
	WantsFirstMatch func(ctx context.Context, candidateID string) bool
	// Hidden lists the listings the candidate marked "not for me"; they are
	// left out of every alert, including one queued before the vote (nil:
	// none are).
	Hidden func(ctx context.Context, candidateID string) (map[string]struct{}, error)
	// RestoreFirstMatch puts back the empty shortlist's first-match promise
	// (candidatestore.RestoreFirstMatchAlert) when a FirstMatch alert is
	// dropped because every listing in it was marked "not for me", so the
	// next match keeps the promise (nil: the promise stays used).
	RestoreFirstMatch func(ctx context.Context, candidateID string) error
	// WhatsApp, when set, also counts each delivered alert into the
	// seeker's daily WhatsApp alert (nil: email only).
	WhatsApp WhatsAppAlerts
}

// withoutNotForMe drops the listings the candidate marked "not for me". A
// failed lookup returns the error: nothing is sent now (fail closed — a
// queued alert is retried, an immediate one is covered by the digest; see
// "Fail behaviour" in pkg/matching/feedback.go).
func (d *Dispatcher) withoutNotForMe(ctx context.Context, a Alert) (Alert, error) {
	if d.Hidden == nil || len(a.Matches) == 0 {
		return a, nil
	}
	hidden, err := d.Hidden(ctx, a.CandidateID)
	if err != nil {
		telemetry.RecordFeedbackLookupFailed(telemetry.FeedbackPathAlerts)
		return a, fmt.Errorf("alerts: match feedback: %w", err)
	}
	if len(hidden) == 0 {
		return a, nil
	}
	keep := make([]Match, 0, len(a.Matches))
	for _, m := range a.Matches {
		if _, h := hidden[m.CanonicalID]; !h {
			keep = append(keep, m)
		}
	}
	a.Matches = keep
	return a, nil
}

// Send delivers a now when the candidate has paid (or alerts are not
// delayed) and otherwise queues it for the alert delay. A failed tier lookup
// queues it: the delivery re-checks the tier, so a paid user loses nothing
// but time, and an unpaid one is never sent locked matches.
func (d *Dispatcher) Send(ctx context.Context, a Alert) error {
	if d == nil || d.Notify == nil || len(a.Matches) == 0 {
		return nil
	}
	if d.FreeTier.Lim().AlertDelay() <= 0 {
		return d.deliver(ctx, a, "")
	}
	paid, err := d.FreeTier.Paid(ctx, a.CandidateID)
	if err != nil {
		util.Log(ctx).WithError(err).WithField("candidate_id", a.CandidateID).
			Warn("alerts: tier lookup failed; queueing the alert for the free-tier delay")
	}
	if err == nil && paid {
		return d.deliver(ctx, a, "")
	}
	return d.enqueue(ctx, a, d.FreeTier.Lim().AlertDelay())
}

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
VALUES (?, ?, ?, ?::jsonb, ?, now() + make_interval(secs => ?))
ON CONFLICT (dedupe_key) DO NOTHING`,
		xid.New().String(), a.CandidateID, a.CandidateID+"|"+a.BatchID, string(payload),
		leasedoutbox.Pending, delay.Seconds()).Error
	if err != nil {
		return fmt.Errorf("alerts: enqueue: %w", err)
	}
	return nil
}

// teaser is the free-tier line for n locked matches.
func teaser(n int) string {
	if n == 1 {
		return "1 new job matches your CV. See it"
	}
	return fmt.Sprintf("%d new jobs match your CV. See them all", n)
}

// deliver sends a with what the candidate may see now: for an unpaid one
// (template matches.free) only the matches on their free shortlist, and for
// the locked rest a teaser with the count, capped at the preview, and the
// upgrade link. id,
// when set, is the outbox row id: the notification service stores a
// repeated id once.
func (d *Dispatcher) deliver(ctx context.Context, a Alert, id string) error {
	a, err := d.withoutNotForMe(ctx, a)
	if err != nil {
		return err
	}
	if len(a.Matches) == 0 {
		if a.FirstMatch && d.RestoreFirstMatch != nil {
			if rErr := d.RestoreFirstMatch(ctx, a.CandidateID); rErr != nil {
				return fmt.Errorf("alerts: restore first-match promise: %w", rErr)
			}
		}
		return nil
	}
	view, err := d.FreeTier.View(ctx, a.CandidateID, a.CandidateID)
	if err != nil {
		return fmt.Errorf("alerts: free tier: %w", err)
	}
	matches := make([]any, 0, len(a.Matches))
	for _, m := range a.Matches {
		if !view.Allows(m.CanonicalID) {
			continue
		}
		row := map[string]any{"canonical_id": m.CanonicalID, "title": m.Title, "company": m.Company, "slug": m.Slug}
		if view.ShowDirectApply() {
			row["apply_url"] = m.ApplyURL
		}
		if view.ShowFitScore() {
			row["score"] = m.Score
		}
		matches = append(matches, row)
	}
	site := strings.TrimRight(d.SiteURL, "/")
	count, template := len(a.Matches), d.Templates.Ready()
	vars := map[string]any{
		"candidate_id":   a.CandidateID,
		"match_batch_id": a.BatchID,
		"dashboard_url":  site + "/dashboard/#matches",
		"matches":        matches,
	}
	if !view.Paid {
		// The locked part is only a teaser: how many (capped at the
		// preview) and where to upgrade, nothing of the jobs.
		locked := min(len(a.Matches)-len(matches), view.Limits.LockedPreview)
		count, template = len(matches)+locked, d.Templates.Free()
		vars["locked_count"] = float64(locked)
		if locked > 0 {
			vars["teaser"] = teaser(locked)
			upgrade := d.UpgradeURL
			if upgrade == "" {
				upgrade = site + "/pricing/"
			}
			vars["upgrade_url"] = upgrade
		}
	}
	vars["count"] = float64(count)
	profileID := a.CandidateID
	if d.ProfileID != nil {
		profileID = d.ProfileID(ctx, a.CandidateID)
	}
	if err := notify.Send(ctx, d.Notify, notify.Message{
		ID:          id,
		Template:    template,
		ProfileID:   profileID,
		Variables:   vars,
		Priority:    notificationv1.PRIORITY_HIGH,
		PrioritySet: true,
	}); err != nil {
		return err
	}
	// The WhatsApp alert counts what this alert revealed (after the delay
	// and the free-tier cut). Best effort: the email went out, and a retry
	// of this alert would count the matches twice.
	if d.WhatsApp != nil {
		if err := d.WhatsApp.Add(ctx, a.CandidateID, profileID, count); err != nil {
			util.Log(ctx).WithError(err).WithField("candidate_id", a.CandidateID).Warn("alerts: WhatsApp alert not queued")
		}
	}
	return nil
}

// WhatsAppAlerts takes the match counts of delivered alerts for seekers
// with WhatsApp alerts on (pkg/whatsappbot.Alerts).
type WhatsAppAlerts interface {
	Add(ctx context.Context, candidateID, profileID string, count int) error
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
		wants := d.WantsAlerts
		if a.FirstMatch {
			wants = d.WantsFirstMatch
		}
		if wants != nil && !wants(ctx, a.CandidateID) {
			_ = outbox.MarkSent(db, row.ID, token, nil) // turned off while it waited
			continue
		}
		if err := d.deliver(ctx, a, row.ID); err != nil {
			util.Log(ctx).WithError(err).WithField("id", row.ID).WithField("candidate_id", a.CandidateID).
				Warn("alerts: delayed alert delivery failed; will retry")
			_ = outbox.MarkFailed(db, row.ID, token, leasedoutbox.Backoff(retryBase, retryCap, row.Attempts), nil)
			continue
		}
		if err := outbox.MarkSent(db, row.ID, token, nil); err != nil {
			util.Log(ctx).WithError(err).WithField("id", row.ID).Warn("alerts: mark sent failed")
			continue
		}
		sent++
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
