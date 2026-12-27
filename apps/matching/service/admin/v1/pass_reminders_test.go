package v1

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/billing"
	"github.com/stawi-opportunities/opportunities/pkg/billing/billingtest"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/notify"
)

type fakePassStore struct {
	mu        sync.Mutex
	soon      []domain.PassNotice
	ended     []domain.PassNotice
	claimErr  error
	released  []string
	gotLead   time.Duration
	gotGrace  time.Duration
	claimedAt time.Time
}

func (f *fakePassStore) ClaimPassReminders(_ context.Context, now time.Time, lead time.Duration, _ int) ([]domain.PassNotice, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.gotLead, f.claimedAt = lead, now
	if f.claimErr != nil || len(f.soon) == 0 {
		return nil, f.claimErr
	}
	out := f.soon[:1] // the handler claims one at a time
	f.soon = f.soon[1:]
	return out, nil
}

func (f *fakePassStore) ReleasePassReminder(_ context.Context, n domain.PassNotice) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.released = append(f.released, "soon:"+n.CandidateID)
	return nil
}

func (f *fakePassStore) ClaimPassExpiryNotices(_ context.Context, _ time.Time, grace time.Duration, _ int) ([]domain.PassNotice, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.gotGrace = grace
	if len(f.ended) == 0 {
		return nil, nil
	}
	out := f.ended[:1]
	f.ended = f.ended[1:]
	return out, nil
}

func (f *fakePassStore) ReleasePassExpiryNotice(_ context.Context, n domain.PassNotice) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.released = append(f.released, "ended:"+n.CandidateID)
	return nil
}

func TestPassReminders_SendsAndReleasesFailures(t *testing.T) {
	end := time.Date(2026, 12, 29, 8, 0, 0, 0, time.UTC)
	store := &fakePassStore{
		soon: []domain.PassNotice{
			{CandidateID: "xid_1", ProfileID: "prof_1", PlanID: "starter", PeriodEnd: end, Country: "KE"},
			{CandidateID: "xid_fail", ProfileID: "prof_fail", PlanID: "managed", PeriodEnd: end},
		},
		ended: []domain.PassNotice{{CandidateID: "legacy_prof", PlanID: "", PeriodEnd: end}},
	}
	var sent []notify.Message
	send := func(_ context.Context, msg notify.Message) error {
		if msg.ProfileID == "prof_fail" {
			return errors.New("notification down")
		}
		sent = append(sent, msg)
		return nil
	}
	h := PassRemindersHandler(PassRemindersDeps{
		Store: store, Send: send, PublicSiteURL: "https://site.test/",
		Now: func() time.Time { return end.Add(-48 * time.Hour) }, Markets: billingtest.Markets(),
	})
	rec := httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodPost, "/_admin/billing/pass_reminders", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	var resp passRemindersResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if resp.Reminded != 1 || resp.ExpiryNotice != 1 || resp.Failed != 1 {
		t.Fatalf("resp = %+v", resp)
	}
	if store.gotLead != 72*time.Hour || store.gotGrace != 72*time.Hour {
		t.Fatalf("lead=%v grace=%v", store.gotLead, store.gotGrace)
	}
	if len(store.released) != 1 || store.released[0] != "soon:xid_fail" {
		t.Fatalf("released = %v, want only the failed send", store.released)
	}
	if len(sent) != 2 {
		t.Fatalf("sent %d", len(sent))
	}
	soon := sent[0]
	if soon.Template != notify.DefaultTemplatePassEndingSoon || soon.ProfileID != "prof_1" {
		t.Fatalf("reminder = %+v", soon)
	}
	if soon.Variables["renew_url"] != "https://site.test/dashboard/?renew=starter#billing" ||
		soon.Variables["access_until"] != "29 December 2026" || soon.Variables["plan_name"] == "" {
		t.Fatalf("reminder vars = %v", soon.Variables)
	}
	if soon.Variables[notify.WAKeyPlanName] != "Starter" || soon.Variables[notify.WAKeyAccessUntil] != "29 December 2026" {
		t.Fatalf("reminder WhatsApp parameters = %v", soon.Variables)
	}
	if soon.Variables["price"] != "US$11 (KES 1,433 today)" {
		t.Fatalf("reminder states the dollar price and today's amount: %v", soon.Variables["price"])
	}
	ended := sent[1]
	if ended.Variables["price"] != "" {
		t.Fatalf("no known plan: no price is named, got %v", ended.Variables["price"])
	}
	if ended.Template != notify.DefaultTemplatePassEnded || ended.ProfileID != "legacy_prof" {
		t.Fatalf("expiry = %+v (legacy rows: the id is the profile id)", ended)
	}
	if ended.Variables["renew_url"] != "https://site.test/dashboard/?renew=starter#billing" {
		t.Fatalf("expired pass with no plan renews starter: %v", ended.Variables["renew_url"])
	}

	// A second run finds nothing left to claim and sends nothing.
	sent = nil
	h(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/_admin/billing/pass_reminders", nil))
	if len(sent) != 0 {
		t.Fatalf("second run sent %d", len(sent))
	}
}

func TestPassReminders_NoClientReleasesEveryClaim(t *testing.T) {
	store := &fakePassStore{
		soon:  []domain.PassNotice{{CandidateID: "a", ProfileID: "pa"}},
		ended: []domain.PassNotice{{CandidateID: "b", ProfileID: "pb"}},
	}
	rec := httptest.NewRecorder()
	PassRemindersHandler(PassRemindersDeps{Store: store})(rec, httptest.NewRequest(http.MethodPost, "/", nil))
	if len(store.released) != 2 {
		t.Fatalf("released = %v", store.released)
	}
}

func TestPassReminders_ClaimErrorIs500(t *testing.T) {
	store := &fakePassStore{claimErr: errors.New("db down")}
	rec := httptest.NewRecorder()
	PassRemindersHandler(PassRemindersDeps{Store: store})(rec, httptest.NewRequest(http.MethodPost, "/", nil))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	PassRemindersHandler(PassRemindersDeps{Store: store})(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET status %d", rec.Code)
	}
}

// A cancelled run stops claiming: unclaimed passes are left for the next run.
func TestPassReminders_CancelledRunClaimsNothingMore(t *testing.T) {
	store := &fakePassStore{soon: []domain.PassNotice{{CandidateID: "a", ProfileID: "pa"}, {CandidateID: "b", ProfileID: "pb"}}}
	ctx, cancel := context.WithCancel(context.Background())
	send := func(context.Context, notify.Message) error { cancel(); return nil }
	rec := httptest.NewRecorder()
	PassRemindersHandler(PassRemindersDeps{Store: store, Send: send})(rec,
		httptest.NewRequest(http.MethodPost, "/", nil).WithContext(ctx))
	if len(store.soon) != 1 {
		t.Fatalf("left unclaimed = %d, want 1", len(store.soon))
	}
}

// A subscription's renewal notice uses its own template, carries the pay link
// and the checkout reference the WhatsApp button needs, and never leaves a
// WhatsApp parameter empty.
func TestRenewalPayReminder_RenewalDueTemplate(t *testing.T) {
	tests := []struct {
		name       string
		notice     billing.RenewalNotice
		wantPlan   string
		wantUntil  string
		wantRef    any
		wantRefSet bool
	}{
		{name: "complete", notice: billing.RenewalNotice{CandidateID: "c1", ProfileID: "p1", PlanCode: "starter",
			PeriodEnd: time.Date(2026, 12, 29, 8, 0, 0, 0, time.UTC), PayURL: "https://pay.test/c/sess_9", CheckoutRef: "sess_9"},
			wantPlan: "Starter", wantUntil: "29 December 2026", wantRef: "sess_9", wantRefSet: true},
		{name: "unknown plan, no period end, no reference", notice: billing.RenewalNotice{CandidateID: "c2", PlanCode: "gone",
			PayURL: "https://pay.test/x"},
			wantPlan: notify.WAFallbackPlanName, wantUntil: notify.WAFallbackDate},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got notify.Message
			remind := RenewalPayReminder(func(_ context.Context, msg notify.Message) error { got = msg; return nil },
				notify.Templates{}, "https://site.test")
			require.NoError(t, remind(context.Background(), tt.notice))
			require.Equal(t, notify.DefaultTemplateRenewalDue, got.Template)
			require.Equal(t, tt.notice.PayURL, got.Variables["pay_url"])
			require.Equal(t, tt.wantPlan, got.Variables[notify.WAKeyPlanName])
			require.Equal(t, tt.wantUntil, got.Variables[notify.WAKeyAccessUntil])
			ref, set := got.Variables[notify.WAKeyCheckoutRef]
			require.Equal(t, tt.wantRefSet, set, "without a reference the template is skipped, not sent empty")
			if set {
				require.Equal(t, tt.wantRef, ref)
			}
		})
	}
}
