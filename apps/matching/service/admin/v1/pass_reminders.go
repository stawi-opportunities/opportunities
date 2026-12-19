package v1

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"buf.build/gen/go/antinvestor/notification/connectrpc/go/v2/notification/v1/notificationv1connect"
	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/pkg/billing"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/notify"
)

// PassNoticeStore claims the pass emails that are due, at most once per
// pass period, and releases a claim whose email was not sent.
// *repository.CandidateRepository implements it.
type PassNoticeStore interface {
	ClaimPassReminders(ctx context.Context, now time.Time, lead time.Duration, limit int) ([]domain.PassNotice, error)
	ReleasePassReminder(ctx context.Context, n domain.PassNotice) error
	ClaimPassExpiryNotices(ctx context.Context, now time.Time, grace time.Duration, limit int) ([]domain.PassNotice, error)
	ReleasePassExpiryNotice(ctx context.Context, n domain.PassNotice) error
}

// PassNoticeSender delivers one templated email. notify.Send over the
// platform notification client implements it in production.
type PassNoticeSender func(ctx context.Context, msg notify.Message) error

// PassRemindersDeps bundles the pass reminder sweep's collaborators.
type PassRemindersDeps struct {
	Store PassNoticeStore
	// Send delivers the email; nil sends nothing (every claim is released).
	Send      PassNoticeSender
	Templates notify.Templates
	// PublicSiteURL builds the renew and dashboard links.
	PublicSiteURL string
	// Markets states what mobile money charges today beside the US dollar
	// price of the next month.
	Markets billing.Markets
	// Batch bounds the emails of each kind per run (default 200).
	Batch int
	// Now is the clock (nil: time.Now).
	Now func() time.Time
}

// NotifySender adapts a notification client into a PassNoticeSender.
func NotifySender(cli notificationv1connect.NotificationServiceClient) PassNoticeSender {
	if cli == nil {
		return nil
	}
	return func(ctx context.Context, msg notify.Message) error {
		return notify.Send(ctx, cli, msg)
	}
}

// passExpiryGrace is how long after a pass ended its "pass ended" email may
// still go out; older expiries are not worth a late email.
const passExpiryGrace = 3 * 24 * time.Hour

type passRemindersResponse struct {
	OK           bool `json:"ok"`
	Reminded     int  `json:"reminded"`
	ExpiryNotice int  `json:"expiry_notices"`
	Failed       int  `json:"failed"`
}

// PassRemindersHandler serves POST /_admin/billing/pass_reminders, fired by
// Trustage hourly. Paid plans are one-month passes that never renew on
// their own, so this is how holders hear about the end of a pass and what
// the next month costs (in US dollars, and by mobile money today):
//
//   - billing.ReminderLead (3 days) before it ends: "your pass ends soon"
//   - after it ended (within 3 days): "your pass has ended"
//
// Both carry a link to buy the next month. Holders who cancelled (turned
// reminders off) get neither. Each email is claimed in the database just
// before it is sent, once per pass period, so overlapping or retried runs
// never send it twice; a send failure releases the claim for the next run.
// Only a crash between one claim and its send loses that one email.
func PassRemindersHandler(deps PassRemindersDeps) http.HandlerFunc {
	batch := deps.Batch
	if batch <= 0 {
		batch = 200
	}
	nowFn := deps.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	site := strings.TrimRight(deps.PublicSiteURL, "/")
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, `{"error":"method not allowed"}`, http.StatusMethodNotAllowed)
			return
		}
		ctx := r.Context()
		log := util.Log(ctx)
		now := nowFn().UTC()
		resp := passRemindersResponse{OK: true}

		kinds := []struct {
			template string
			claim    func() ([]domain.PassNotice, error)
			release  func(domain.PassNotice) error
			sent     *int
		}{
			{deps.Templates.PassEndingSoonTemplate(),
				func() ([]domain.PassNotice, error) {
					return deps.Store.ClaimPassReminders(ctx, now, billing.ReminderLead, 1)
				},
				func(n domain.PassNotice) error { return deps.Store.ReleasePassReminder(ctx, n) },
				&resp.Reminded},
			{deps.Templates.PassEndedTemplate(),
				func() ([]domain.PassNotice, error) {
					return deps.Store.ClaimPassExpiryNotices(ctx, now, passExpiryGrace, 1)
				},
				func(n domain.PassNotice) error { return deps.Store.ReleasePassExpiryNotice(ctx, n) },
				&resp.ExpiryNotice},
		}
		for _, k := range kinds {
			// One claim at a time, checking for cancellation before each:
			// a run cut short leaves the unclaimed rest for the next run
			// instead of stamping emails it can no longer send.
			for range batch {
				if ctx.Err() != nil {
					break
				}
				claimed, err := k.claim()
				if err != nil {
					log.WithError(err).Error("pass-reminders: claim failed")
					http.Error(w, `{"error":"claim failed"}`, http.StatusInternalServerError)
					return
				}
				if len(claimed) == 0 {
					break
				}
				n := claimed[0]
				if sendPassNotice(ctx, deps, site, k.template, n) {
					*k.sent++
					continue
				}
				resp.Failed++
				if relErr := k.release(n); relErr != nil {
					log.WithError(relErr).WithField("candidate_id", n.CandidateID).
						Error("pass-reminders: release claim failed; this email for this pass is lost")
				}
			}
		}

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	}
}

// sendPassNotice emails one pass notice and reports whether it was sent.
func sendPassNotice(ctx context.Context, deps PassRemindersDeps, site, template string, n domain.PassNotice) bool {
	log := util.Log(ctx).WithField("candidate_id", n.CandidateID).WithField("template", template)
	if deps.Send == nil {
		log.Warn("pass-reminders: notification client nil — not sent")
		return false
	}
	profileID := strings.TrimSpace(n.ProfileID)
	if profileID == "" {
		profileID = n.CandidateID // legacy rows: id is the profile id
	}
	planName, price := "", ""
	plan := strings.TrimSpace(n.PlanID)
	if p, ok := billing.PlanByID(billing.PlanID(plan)); ok {
		planName = p.Name
		price = deps.Markets.For(ctx, n.Country, "").PriceToday(p, n.Country)
	}
	if plan == "" {
		plan = string(billing.PlanStarter)
	}
	err := deps.Send(ctx, notify.Message{
		Template:  template,
		ProfileID: profileID,
		Variables: map[string]any{
			"candidate_id":          n.CandidateID,
			"plan_name":             planName,
			"access_until":          n.PeriodEnd.UTC().Format("2 January 2006"),
			"price":                 price,
			"renew_url":             RenewURL(site, plan),
			"dashboard_url":         site + "/dashboard/#billing",
			notify.WAKeyPlanName:    notify.WAText(planName, notify.WAFallbackPlanName),
			notify.WAKeyAccessUntil: notify.WADate(n.PeriodEnd),
		},
	})
	if err != nil {
		log.WithError(err).Warn("pass-reminders: send failed; will retry next run")
		return false
	}
	return true
}

// RenewURL is the link in pass emails: the dashboard billing panel, with
// the plan to buy again.
func RenewURL(site, plan string) string {
	return strings.TrimRight(site, "/") + "/dashboard/?renew=" + url.QueryEscape(plan) + "#billing"
}

// RenewalPayReminder sends a billing subscription's "renewal due" notice
// with the renewal invoice's pay link (Templates.RenewalDueTemplate). It is
// the billing lifecycle consumer's RenewalReminder.
func RenewalPayReminder(send PassNoticeSender, templates notify.Templates, publicSiteURL string) billing.RenewalReminder {
	site := strings.TrimRight(publicSiteURL, "/")
	return func(ctx context.Context, n billing.RenewalNotice) error {
		if send == nil {
			return errors.New("renewal reminder: notification client not configured")
		}
		profileID := strings.TrimSpace(n.ProfileID)
		if profileID == "" {
			profileID = n.CandidateID
		}
		planName := ""
		if p, ok := billing.PlanByID(billing.PlanID(strings.TrimSpace(n.PlanCode))); ok {
			planName = p.Name
		}
		vars := map[string]any{
			"candidate_id":          n.CandidateID,
			"plan_name":             planName,
			"price":                 n.Price,
			"pay_url":               n.PayURL,
			"dashboard_url":         site + "/dashboard/#billing",
			"access_until":          "",
			notify.WAKeyPlanName:    notify.WAText(planName, notify.WAFallbackPlanName),
			notify.WAKeyAccessUntil: notify.WADate(n.PeriodEnd),
		}
		if !n.PeriodEnd.IsZero() {
			vars["access_until"] = n.PeriodEnd.UTC().Format("2 January 2006")
		}
		// The WhatsApp button rebuilds the pay link from the reference; without
		// one the template cannot be sent and the notice goes by email.
		if ref := strings.TrimSpace(n.CheckoutRef); ref != "" {
			vars[notify.WAKeyCheckoutRef] = ref
		}
		if err := send(ctx, notify.Message{
			Template:  templates.RenewalDueTemplate(),
			ProfileID: profileID,
			Variables: vars,
		}); err != nil {
			return fmt.Errorf("renewal reminder: %w", err)
		}
		return nil
	}
}
