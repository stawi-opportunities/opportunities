package whatsappbot

import (
	"context"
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
	"github.com/stawi-opportunities/opportunities/pkg/leasedoutbox"
	"github.com/stawi-opportunities/opportunities/pkg/notify"
)

// Alert delivery settings.
const (
	alertLease       = 2 * time.Minute
	alertMaxAttempts = 8
	alertRetryBase   = 5 * time.Minute
	alertRetryCap    = 2 * time.Hour
	alertRetained    = 30 * 24 * time.Hour
)

var alertOutbox = leasedoutbox.Table{Name: AlertOutboxRecord{}.TableName(), MaxAttempts: alertMaxAttempts}

// Alerts sends WhatsApp match alerts: at most one message a day per
// seeker ("N new jobs match you", Meta template), outside quiet hours, to
// seekers with WhatsApp alerts on. It runs behind the email match alert
// (apps/matching/service/alerts), after the free-tier delay and cut, so
// the count is what that alert revealed.
type Alerts struct {
	DB     func(ctx context.Context, readOnly bool) *gorm.DB
	Notify notificationv1connect.NotificationServiceClient
	// Template is the service-notification template whose
	// extra.whatsapp names the Meta template.
	Template string
	SiteURL  string
	// Location is the seekers' clock for the day and quiet hours
	// (default Africa/Nairobi).
	Location *time.Location
	// QuietStart / QuietEnd are hours (0-23): nothing is sent from
	// QuietStart until QuietEnd (default 21 to 7).
	QuietStart, QuietEnd int
	// Wants reports whether the candidate still has WhatsApp alerts on and
	// their language (re-checked when the message is due). An error is a
	// failed lookup, never "off": the alert is retried.
	Wants func(ctx context.Context, candidateID string) (on bool, lang string, err error)
	// Now is the clock (tests).
	Now func() time.Time
}

func (a *Alerts) now() time.Time {
	if a.Now != nil {
		return a.Now()
	}
	return time.Now()
}

func (a *Alerts) loc() *time.Location {
	if a.Location != nil {
		return a.Location
	}
	return nairobi
}

var nairobi = func() *time.Location {
	if l, err := time.LoadLocation("Africa/Nairobi"); err == nil {
		return l
	}
	return time.FixedZone("EAT", 3*60*60)
}()

func (a *Alerts) quiet() (start, end int) {
	start, end = a.QuietStart, a.QuietEnd
	if start == 0 && end == 0 {
		return 21, 7
	}
	return start, end
}

// NextSendTime is the first time at or after t outside quiet hours.
func (a *Alerts) NextSendTime(t time.Time) time.Time {
	start, end := a.quiet()
	local := t.In(a.loc())
	h := local.Hour()
	inQuiet := false
	if start > end { // overnight, e.g. 21-7
		inQuiet = h >= start || h < end
	} else if start < end {
		inQuiet = h >= start && h < end
	}
	if !inQuiet {
		return t
	}
	day := local
	if start > end && h >= start {
		day = local.AddDate(0, 0, 1)
	}
	return time.Date(day.Year(), day.Month(), day.Day(), end, 0, 0, 0, a.loc())
}

// Add counts count new matches into the candidate's WhatsApp alert for
// the day it will be sent (one message a day). Nothing happens for a
// candidate with WhatsApp alerts off.
func (a *Alerts) Add(ctx context.Context, candidateID, profileID string, count int) error {
	if a == nil || a.DB == nil || count <= 0 || candidateID == "" || profileID == "" {
		return nil
	}
	on, lang := false, ""
	if a.Wants != nil {
		var err error
		if on, lang, err = a.Wants(ctx, candidateID); err != nil {
			return fmt.Errorf("whatsappbot: alert preference: %w", err)
		}
	}
	if !on {
		return nil
	}
	due := a.NextSendTime(a.now())
	key := candidateID + "|" + due.In(a.loc()).Format("2006-01-02")
	err := a.DB(ctx, false).WithContext(ctx).Exec(`
INSERT INTO whatsapp_alert_outbox (id, candidate_id, profile_id, dedupe_key, count, language, status, next_attempt_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (dedupe_key) DO UPDATE SET count = whatsapp_alert_outbox.count + EXCLUDED.count, modified_at = now()
WHERE whatsapp_alert_outbox.status = ?`,
		xid.New().String(), candidateID, profileID, key, count, orLang(lang), leasedoutbox.Pending, due, leasedoutbox.Pending).Error
	if err != nil {
		return fmt.Errorf("whatsappbot: queue alert: %w", err)
	}
	return nil
}

// DeliverDue sends up to limit due alerts and returns how many it sent.
func (a *Alerts) DeliverDue(ctx context.Context, limit int) (int, error) {
	if a == nil || a.DB == nil || a.Notify == nil {
		return 0, nil
	}
	db := a.DB(ctx, false).WithContext(ctx)
	token := xid.New().String()
	var rows []AlertOutboxRecord
	if err := alertOutbox.Claim(db, token, alertLease, limit, &rows); err != nil {
		return 0, err
	}
	sent := 0
	for _, row := range rows {
		log := util.Log(ctx).WithField("candidate_id", row.CandidateID).WithField("id", row.ID)
		// Quiet hours are checked again: a retry or a late drain must not
		// send at night.
		if next := a.NextSendTime(a.now()); next.After(a.now()) {
			_ = alertOutbox.MarkFailed(db, row.ID, token, time.Until(next), map[string]any{"attempts": gorm.Expr("attempts - 1")})
			continue
		}
		if err := alertOutbox.Renew(db, row.ID, token, alertLease); err != nil {
			continue
		}
		lang := row.Language
		if a.Wants != nil {
			on, l, err := a.Wants(ctx, row.CandidateID)
			if err != nil {
				log.WithError(err).Warn("whatsappbot: alert preference lookup failed; will retry")
				_ = alertOutbox.MarkFailed(db, row.ID, token, leasedoutbox.Backoff(alertRetryBase, alertRetryCap, row.Attempts), nil)
				continue
			}
			if !on {
				_ = alertOutbox.MarkSent(db, row.ID, token, nil) // turned off while it waited
				continue
			}
			if l != "" {
				lang = l
			}
		}
		if err := a.send(ctx, row, lang); err != nil {
			log.WithError(err).Warn("whatsappbot: alert delivery failed; will retry")
			_ = alertOutbox.MarkFailed(db, row.ID, token, leasedoutbox.Backoff(alertRetryBase, alertRetryCap, row.Attempts), nil)
			continue
		}
		if err := alertOutbox.MarkSent(db, row.ID, token, nil); err != nil {
			log.WithError(err).Warn("whatsappbot: alert mark sent failed")
			continue
		}
		sent++
	}
	return sent, nil
}

func (a *Alerts) send(ctx context.Context, row AlertOutboxRecord, lang string) error {
	if a.Template == "" {
		return errors.New("whatsappbot: alert template not configured")
	}
	return notify.Send(ctx, a.Notify, notify.Message{
		// The row id: a retry after an accepted send is stored once.
		ID:        row.ID,
		Template:  a.Template,
		ProfileID: row.ProfileID,
		Channel:   ChannelWhatsApp,
		Language:  orLang(lang),
		Variables: map[string]any{
			"count":         fmt.Sprint(row.Count),
			"dashboard_url": strings.TrimRight(a.SiteURL, "/") + "/dashboard/#matches",
		},
		Priority:    notificationv1.PRIORITY_LOW,
		PrioritySet: true,
	})
}

// Loop drains due alerts every interval and drops settled rows after 30
// days. Register it through background.Option.
func (a *Alerts) Loop(interval time.Duration) background.Loop {
	return background.Loop{Name: "whatsapp-alert-outbox", Run: func(ctx context.Context) error {
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			for {
				n, err := a.DeliverDue(ctx, 100)
				if err != nil && ctx.Err() == nil {
					util.Log(ctx).WithError(err).Warn("whatsappbot: alert drain failed")
				}
				if err != nil || n < 100 {
					break
				}
			}
			if err := a.DB(ctx, false).WithContext(ctx).Exec(
				`DELETE FROM whatsapp_alert_outbox WHERE status IN (?, ?) AND modified_at < now() - make_interval(secs => ?)`,
				leasedoutbox.Sent, leasedoutbox.Failed, alertRetained.Seconds()).Error; err != nil && ctx.Err() == nil {
				util.Log(ctx).WithError(err).Warn("whatsappbot: alert retention sweep failed")
			}
			select {
			case <-ctx.Done():
				return nil
			case <-t.C:
			}
		}
	}}
}
