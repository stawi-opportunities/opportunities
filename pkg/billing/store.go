package billing

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/lib/pq"
)

// ErrNotFound is returned when a checkout row doesn't exist.
var ErrNotFound = errors.New("billing: checkout not found")

// checkoutColumns is the column list every checkout read scans (scanRow).
const checkoutColumns = `prompt_id, candidate_id, plan_id, route, status, subscription_id,
       amount_cents, currency, country, redirect_url, error, created_at, updated_at,
       activated_at, paid_at, kind, billing_subscription_id, billing_invoice_id,
       refund_state, refund_applied_at, billing_session_ref, paid_period_end,
       usd_cents, fx_rate_micros, fx_rate_id, fx_rate_at`

// KindSubscription marks a checkout that started a service-billing
// subscription: its prompt id is the billing checkout session ref, and
// activation confirms the payment with billing (ConfirmPayment) before the
// subscription period reaches candidate_profiles. Empty kind is a hosted
// checkout session we opened ourselves (one-time products, legacy passes).
const KindSubscription = "subscription"

// Checkout is one row of the candidate_checkouts ledger (migration 0020).
type Checkout struct {
	PromptID       string
	CandidateID    string
	PlanID         string
	Route          string
	Status         Status
	SubscriptionID string
	AmountCents    int64
	Currency       string
	Country        string
	RedirectURL    string
	Error          string
	CreatedAt      time.Time
	UpdatedAt      time.Time
	// ActivatedAt is set once the paid checkout's entitlement was granted.
	// nil on a paid row means activation failed and must be retried.
	ActivatedAt *time.Time
	// PaidAt is when the checkout first moved to paid.
	PaidAt *time.Time
	// Kind is KindSubscription for a billing subscription checkout,
	// KindInvoice for a one-time purchase invoiced in billing.
	Kind string
	// BillingSubscriptionID / BillingInvoiceID are the service-billing
	// subscription and signup invoice a subscription checkout pays, or the
	// invoice a one-time purchase pays.
	BillingSubscriptionID string
	BillingInvoiceID      string
	// BillingSessionRef is billing's checkout session of a KindInvoice
	// purchase (the prompt id is the purchase id).
	BillingSessionRef string
	// RefundState is "", "partial" or "full" (checkout's refund signal).
	RefundState string
	// RefundAppliedAt is when a full refund ended what the payment bought
	// (a seeker plan: claimed with the candidate change; a refunded job
	// post: set once the withdrawal completed, retried while nil).
	RefundAppliedAt *time.Time
	// PaidPeriodEnd is the end of the billing period this subscription
	// payment opened, recorded from billing's activated / billed events of
	// its invoice (nil: not recorded).
	PaidPeriodEnd *time.Time
	// USDCents is the product's price in US cents; 0 on rows from before it
	// was recorded. RateMicros (units per US dollar, in millionths), RateID
	// and RateAt are the exchange rate AmountCents was worked out at; empty
	// for a charge in US dollars.
	USDCents   int64
	RateMicros int64
	RateID     string
	RateAt     *time.Time
}

// PricedAt records what price the checkout charges: its US dollar amount
// and the rate it was worked out at.
func (c Checkout) PricedAt(p Price) Checkout {
	c.USDCents = p.USDCents
	if p.Rate.RateID != "" {
		at := p.Rate.At.UTC()
		c.RateMicros, c.RateID, c.RateAt = p.Rate.Micros, p.Rate.RateID, &at
	}
	return c
}

// IsSubscription reports whether the checkout started a billing subscription.
func (c Checkout) IsSubscription() bool { return c.Kind == KindSubscription }

// IsInvoice reports whether the checkout pays a billing invoice of a
// one-time purchase.
func (c Checkout) IsInvoice() bool { return c.Kind == KindInvoice }

// SessionRef is the checkout session status polls and refund checks read:
// billing's session of an invoiced purchase, else the prompt id (a
// subscription's session ref, or the chk_* order ref of a session the
// product opened).
func (c Checkout) SessionRef() string {
	if c.BillingSessionRef != "" {
		return c.BillingSessionRef
	}
	return c.PromptID
}

// Store is the raw-SQL persistence for candidate_checkouts. Same style as
// pkg/savedjobs.Store — the queries are aggregate-shaped and don't fit
// datastore.BaseRepository.
type Store struct {
	db *sql.DB
}

// NewStore wraps a *sql.DB. nil is tolerated by callers that gate on it.
func NewStore(db *sql.DB) *Store { return &Store{db: db} }

// Create inserts a pending checkout. prompt_id is the natural key; a
// duplicate prompt_id is an idempotent no-op error the caller can ignore.
func (s *Store) Create(ctx context.Context, c Checkout) error {
	if c.Status == "" {
		c.Status = StatusPending
	}
	const q = `
INSERT INTO candidate_checkouts
    (prompt_id, candidate_id, plan_id, route, status, subscription_id,
     amount_cents, currency, country, redirect_url, error,
     kind, billing_subscription_id, billing_invoice_id, billing_session_ref,
     usd_cents, fx_rate_micros, fx_rate_id, fx_rate_at)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19)
ON CONFLICT (prompt_id) DO NOTHING
`
	if _, err := s.db.ExecContext(ctx, q,
		c.PromptID, c.CandidateID, c.PlanID, c.Route, string(c.Status), c.SubscriptionID,
		c.AmountCents, c.Currency, c.Country, c.RedirectURL, c.Error,
		c.Kind, c.BillingSubscriptionID, c.BillingInvoiceID, c.BillingSessionRef,
		c.USDCents, c.RateMicros, c.RateID, c.RateAt,
	); err != nil {
		return fmt.Errorf("billing: create checkout: %w", err)
	}
	return nil
}

// GetByPromptID returns the checkout for promptID, or ErrNotFound.
func (s *Store) GetByPromptID(ctx context.Context, promptID string) (Checkout, error) {
	const q = `
SELECT ` + checkoutColumns + `
FROM candidate_checkouts
WHERE prompt_id = $1
`
	return s.scanOne(s.db.QueryRowContext(ctx, q, promptID))
}

// getByRef reads the checkout a payment notification names: by its prompt
// id, or by billing's checkout session of an invoiced purchase.
func (s *Store) getByRef(ctx context.Context, ref string) (Checkout, error) {
	const q = `
SELECT ` + checkoutColumns + `
FROM candidate_checkouts
WHERE prompt_id = $1 OR (billing_session_ref = $1 AND $1 <> '')
LIMIT 1
`
	return s.scanOne(s.db.QueryRowContext(ctx, q, ref))
}

// CanTransition reports whether a checkout may move from -> to. Statuses only
// move forward: a non-terminal checkout resolves to paid or failed, and a
// failed one may still become paid (a late successful charge is real money).
// A paid checkout never changes again, so replayed or out-of-order provider
// notifications cannot re-grant access or overwrite a payment.
func CanTransition(from, to Status) bool {
	switch to {
	case StatusPaid:
		return from == StatusPending || from == StatusRedirect || from == StatusFailed
	case StatusFailed:
		return from == StatusPending || from == StatusRedirect
	default:
		return false
	}
}

// ResolveStatus applies a terminal status to the checkout if CanTransition
// allows it. An already failed checkout closed for a newer one (errMsg starts
// with replacedPrefix) is marked so, once: it stays failed, and is not closed
// again by the next purchase. changed reports whether this call moved the row; when false the
// current row is returned untouched (already resolved). promptID may also be
// billing's checkout session of an invoiced purchase. A provider id is not
// stored on an invoiced purchase (its subscription_id stays empty).
// ErrNotFound when the prompt is unknown.
func (s *Store) ResolveStatus(ctx context.Context, promptID string, status Status, subscriptionID, errMsg string) (Checkout, bool, error) {
	const q = `
UPDATE candidate_checkouts
SET status = $2,
    subscription_id = CASE WHEN $3 <> '' AND kind <> 'invoice' THEN $3 ELSE subscription_id END,
    error = $4,
    paid_at = CASE WHEN $2 = 'paid' THEN COALESCE(paid_at, now()) ELSE paid_at END,
    updated_at = now()
WHERE (prompt_id = $1 OR (billing_session_ref = $1 AND $1 <> ''))
  AND (status IN ('pending', 'redirect') OR (status = 'failed' AND $2 = 'paid')
       OR (status = 'failed' AND $2 = 'failed' AND $4 LIKE $5 AND error NOT LIKE $5))
  AND $2 IN ('paid', 'failed')
RETURNING ` + checkoutColumns + `
`
	row, err := s.scanOne(s.db.QueryRowContext(ctx, q, promptID, string(status), subscriptionID, errMsg, replacedPrefix+"%"))
	if err == nil {
		return row, true, nil
	}
	if !errors.Is(err, ErrNotFound) {
		return Checkout{}, false, err
	}
	// No row moved: either the prompt is unknown or it is already resolved.
	cur, getErr := s.getByRef(ctx, promptID)
	if getErr != nil {
		return Checkout{}, false, getErr
	}
	return cur, false, nil
}

// MarkRefunded records that a paid checkout's money was given back.
// changed is false when it was already refunded. A checkout that was never
// paid cannot be refunded (ErrNotRefundable); nor can a paid one whose
// activation holds a live claim (ErrActivationRunning: it may be granting
// now). Once refunded no activation can be claimed, so whatever was granted
// before is all there is to withdraw. ErrNotFound when the prompt is
// unknown. Refunds are recorded by whoever issued them (the provider does
// not notify one): the caller withdraws what the checkout bought, then
// calls MarkRefundApplied.
func (s *Store) MarkRefunded(ctx context.Context, promptID string) (Checkout, bool, error) {
	const q = `
UPDATE candidate_checkouts
SET status = 'refunded', updated_at = now()
WHERE prompt_id = $1 AND status = 'paid'
  AND (activated_at IS NOT NULL OR activation_claimed_at IS NULL
       OR activation_claimed_at < now() - make_interval(secs => $2))
RETURNING ` + checkoutColumns + `
`
	row, err := s.scanOne(s.db.QueryRowContext(ctx, q, promptID, ActivationLease.Seconds()))
	if err == nil {
		return row, true, nil
	}
	if !errors.Is(err, ErrNotFound) {
		return Checkout{}, false, fmt.Errorf("billing: mark refunded: %w", err)
	}
	cur, getErr := s.GetByPromptID(ctx, promptID)
	if getErr != nil {
		return Checkout{}, false, getErr
	}
	switch cur.Status {
	case StatusRefunded:
		return cur, false, nil
	case StatusPaid:
		return cur, false, ErrActivationRunning
	}
	return cur, false, fmt.Errorf("%w: checkout is %s", ErrNotRefundable, cur.Status)
}

// ErrNotRefundable: only a paid checkout can be refunded.
var ErrNotRefundable = errors.New("billing: checkout was not paid")

// ErrActivationRunning: the paid checkout's activation holds a live claim
// (it may be granting now); a refund is recorded once it ends or its lease
// expires.
var ErrActivationRunning = errors.New("billing: checkout activation is running")

// MarkRefundApplied records that everything the refunded checkout bought
// was withdrawn. Idempotent: the first time wins.
func (s *Store) MarkRefundApplied(ctx context.Context, promptID string) error {
	const q = `
UPDATE candidate_checkouts
SET refund_applied_at = COALESCE(refund_applied_at, now()), updated_at = now()
WHERE prompt_id = $1 AND status = 'refunded'`
	res, err := s.db.ExecContext(ctx, q, promptID)
	if err != nil {
		return fmt.Errorf("billing: mark refund applied: %w", err)
	}
	if n, err := res.RowsAffected(); err == nil && n == 0 {
		return fmt.Errorf("%w: no refunded checkout %s", ErrNotFound, promptID)
	}
	return nil
}

// MaxActivationAttempts bounds how often a paid checkout's activation is
// claimed before the reconciler stops retrying it (it is then counted as
// stuck for operators).
const MaxActivationAttempts = 10

// ActivationLease is how long an activation claim is honoured before another
// caller may take over (a crashed or hung activator).
const ActivationLease = 10 * time.Minute

// ActivationClaim is the token of an activation claim (its timestamp);
// release is fenced on it so a holder that outlived its lease cannot clear a
// newer holder's claim.
type ActivationClaim struct{ At time.Time }

// ClaimActivation takes the exclusive right to grant a paid checkout's
// entitlement. ok=false means it is already activated, another caller holds a
// live claim, it is waiting out a retry backoff, or it exhausted its
// attempts — the caller must not run side effects.
func (s *Store) ClaimActivation(ctx context.Context, promptID string) (ActivationClaim, bool, error) {
	const q = `
UPDATE candidate_checkouts
SET activation_claimed_at = clock_timestamp(),
    activation_attempts = activation_attempts + 1,
    updated_at = now()
WHERE prompt_id = $1
  AND status = 'paid'
  AND activated_at IS NULL
  AND activation_attempts < $3
  AND (next_activation_at IS NULL OR next_activation_at <= now())
  AND (activation_claimed_at IS NULL OR activation_claimed_at < now() - make_interval(secs => $2))
RETURNING activation_claimed_at
`
	var at time.Time
	err := s.db.QueryRowContext(ctx, q, promptID, ActivationLease.Seconds(), MaxActivationAttempts).Scan(&at)
	if errors.Is(err, sql.ErrNoRows) {
		return ActivationClaim{}, false, nil
	}
	if err != nil {
		return ActivationClaim{}, false, fmt.Errorf("billing: claim activation: %w", err)
	}
	return ActivationClaim{At: at}, true, nil
}

// ReleaseActivation gives up a claim after a failed activation and schedules
// the next retry with exponential backoff (30s doubling, capped at 6h).
func (s *Store) ReleaseActivation(ctx context.Context, promptID string, claim ActivationClaim, cause error) error {
	msg := ""
	if cause != nil {
		msg = cause.Error()
	}
	if len(msg) > 2000 {
		msg = msg[:2000]
	}
	const q = `
UPDATE candidate_checkouts
SET activation_claimed_at = NULL,
    next_activation_at = now() + make_interval(secs => LEAST(30 * power(2, GREATEST(activation_attempts - 1, 0)), 21600)),
    activation_error = $2,
    updated_at = now()
WHERE prompt_id = $1 AND activated_at IS NULL AND activation_claimed_at = $3
`
	if _, err := s.db.ExecContext(ctx, q, promptID, msg, claim.At); err != nil {
		return fmt.Errorf("billing: release activation: %w", err)
	}
	return nil
}

// Activation outcomes recorded by MarkActivated.
const (
	OutcomeApplied     = "applied"
	OutcomeSuperseded  = "superseded"
	OutcomeAlreadyHeld = "already_held"
	// OutcomeDuplicateSubscription: a second billing subscription paid
	// while the candidate held another; it was cancelled in billing and
	// not granted. The payment is owed a refund.
	OutcomeDuplicateSubscription = "duplicate_subscription"
	// OutcomeRefundDue: the checkout was closed (its invoice voided) before
	// its payment arrived, so billing holds the money for a refund and
	// nothing was granted.
	OutcomeRefundDue = "refund_due"
)

// MarkActivated records that the paid checkout was handled (outcome) and
// clears the claim. Idempotent: the first timestamp and outcome win.
func (s *Store) MarkActivated(ctx context.Context, promptID, outcome string) error {
	const q = `
UPDATE candidate_checkouts
SET activated_at = COALESCE(activated_at, now()),
    activation_outcome = CASE WHEN activation_outcome = '' THEN $2 ELSE activation_outcome END,
    activation_claimed_at = NULL,
    activation_error = '',
    updated_at = now()
WHERE prompt_id = $1`
	if _, err := s.db.ExecContext(ctx, q, promptID, outcome); err != nil {
		return fmt.Errorf("billing: mark activated: %w", err)
	}
	return nil
}

// HasNewerActivatedSubscription reports whether another subscription checkout
// of the candidate that was paid after c is already active — i.e. the user's
// later purchase is live, so applying c (paid earlier) would overwrite it.
// Payment order decides on both sides (not checkout creation, and not
// activation order, which retries can reverse). paid_at is when we learned
// of the payment (the provider reports no payment time); rows without it
// fall back to their activation time.
func (s *Store) HasNewerActivatedSubscription(ctx context.Context, c Checkout) (bool, error) {
	oneTime := make([]string, 0, len(oneTimeProducts))
	for _, p := range oneTimeProducts {
		oneTime = append(oneTime, string(p.ID))
	}
	paidAt := c.CreatedAt
	if c.PaidAt != nil {
		paidAt = *c.PaidAt
	}
	const q = `
SELECT EXISTS (
  SELECT 1 FROM candidate_checkouts n
  WHERE n.candidate_id = $1
    AND n.prompt_id <> $2
    AND n.activated_at IS NOT NULL
    AND n.activation_outcome NOT IN ('superseded', 'refund_due')
    AND COALESCE(n.paid_at, n.activated_at) > $3
    AND NOT (n.plan_id = ANY($4::text[]))
)`
	var newer bool
	if err := s.db.QueryRowContext(ctx, q, c.CandidateID, c.PromptID, paidAt, pq.Array(oneTime)).Scan(&newer); err != nil {
		return false, fmt.Errorf("billing: newer activated subscription: %w", err)
	}
	return newer, nil
}

// CountSupersededSince counts paid checkouts not applied because a newer
// purchase was already active (money taken, nothing granted) since t.
func (s *Store) CountSupersededSince(ctx context.Context, t time.Time) (int64, error) {
	const q = `
SELECT count(*) FROM candidate_checkouts
WHERE status = 'paid' AND activation_outcome = 'superseded' AND activated_at >= $1`
	var n int64
	if err := s.db.QueryRowContext(ctx, q, t).Scan(&n); err != nil {
		return 0, fmt.Errorf("billing: count superseded: %w", err)
	}
	return n, nil
}

// CountDuplicateSubscriptionsUnrefunded counts paid duplicate subscription
// checkouts (OutcomeDuplicateSubscription) not refunded yet: each is money
// taken for nothing until support refunds it.
func (s *Store) CountDuplicateSubscriptionsUnrefunded(ctx context.Context) (int64, error) {
	const q = `
SELECT count(*) FROM candidate_checkouts
WHERE activation_outcome = $1 AND status = 'paid' AND refund_applied_at IS NULL`
	var n int64
	if err := s.db.QueryRowContext(ctx, q, OutcomeDuplicateSubscription).Scan(&n); err != nil {
		return 0, fmt.Errorf("billing: count duplicate subscriptions: %w", err)
	}
	return n, nil
}

// PendingReuseWindow is how long a pending subscription checkout's hosted
// page is offered again instead of opening a new one: inside checkout's
// session lifetime (30 minutes by default) with a margin to pay.
const PendingReuseWindow = 20 * time.Minute

// SubscriptionPayableWindow is how long a subscription checkout may still be
// paid: the card provider's page opened from a session (30 minutes) takes
// payment for 24 hours. Margin included.
const SubscriptionPayableWindow = 25 * time.Hour

// replacedPrefix starts the error of a checkout closed for a newer one.
const replacedPrefix = "replaced by "

// OpenPlanCheckouts returns the candidate's checkouts of monthly plans
// (subscriptions, and single months bought by mobile money), of any plan,
// created at or after since, that may still be paid or whose payment is
// still being applied, newest first: pending ones; failed ones
// not closed by us (the session expired or an attempt failed, while the
// card provider's page stays open); paid ones not activated yet.
func (s *Store) OpenPlanCheckouts(ctx context.Context, candidateID string, since time.Time) ([]Checkout, error) {
	const q = `
SELECT ` + checkoutColumns + `
FROM candidate_checkouts
WHERE candidate_id = $1 AND redirect_url <> '' AND created_at >= $3
  AND (kind = $2 OR (kind = $5 AND plan_id = ANY($6)))
  AND (status = 'pending'
       OR (status = 'failed' AND error NOT LIKE $4)
       OR (status = 'paid' AND activated_at IS NULL))
ORDER BY created_at DESC`
	rows, err := s.db.QueryContext(ctx, q, candidateID, KindSubscription, since, replacedPrefix+"%",
		KindInvoice, pq.Array(recurringPlanIDs()))
	if err != nil {
		return nil, fmt.Errorf("billing: open plan checkouts: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []Checkout
	for rows.Next() {
		c, scanErr := scanRow(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("billing: open plan checkouts rows: %w", err)
	}
	return out, nil
}

// recurringPlanIDs lists the monthly plans a month can be bought of.
func recurringPlanIDs() []string {
	plans := RecurringPlans()
	out := make([]string, len(plans))
	for i, p := range plans {
		out[i] = string(p.ID)
	}
	return out
}

// LastCheckoutID is the prompt id of the candidate's newest checkout, ""
// when there is none.
func (s *Store) LastCheckoutID(ctx context.Context, candidateID string) (string, error) {
	const q = `SELECT prompt_id FROM candidate_checkouts WHERE candidate_id = $1 ORDER BY created_at DESC, prompt_id LIMIT 1`
	var id string
	err := s.db.QueryRowContext(ctx, q, candidateID).Scan(&id)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("billing: last checkout: %w", err)
	}
	return id, nil
}

// LatestPendingRenewalInvoice implements PendingRenewals: the billing
// invoice of the newest open (pending) checkout of subscriptionID that
// names one, "" when there is none. A subscription's signup checkout is
// paid once it is active, so an open one pays a renewal.
func (s *Store) LatestPendingRenewalInvoice(ctx context.Context, subscriptionID string) (string, error) {
	const q = `
SELECT billing_invoice_id FROM candidate_checkouts
WHERE billing_subscription_id = $1 AND kind = $2 AND status = 'pending' AND billing_invoice_id <> ''
ORDER BY created_at DESC
LIMIT 1`
	var inv string
	err := s.db.QueryRowContext(ctx, q, subscriptionID, KindSubscription).Scan(&inv)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("billing: latest pending renewal invoice of %s: %w", subscriptionID, err)
	}
	return inv, nil
}

// CountStuckActivations counts paid checkouts whose activation exhausted its
// retries. Non-zero needs an operator (paying user without entitlement).
func (s *Store) CountStuckActivations(ctx context.Context) (int64, error) {
	const q = `
SELECT count(*) FROM candidate_checkouts
WHERE status = 'paid' AND activated_at IS NULL AND activation_attempts >= $1`
	var n int64
	if err := s.db.QueryRowContext(ctx, q, MaxActivationAttempts).Scan(&n); err != nil {
		return 0, fmt.Errorf("billing: count stuck activations: %w", err)
	}
	return n, nil
}

// ListByCandidate returns recent checkouts for history (newest first).
// keys are every id the candidate's ledger rows may carry: the product
// candidate id and, for rows written before checkout keyed on it, the
// profile id.
func (s *Store) ListByCandidate(ctx context.Context, keys []string, limit int) ([]Checkout, error) {
	if limit <= 0 {
		limit = 50
	}
	const q = `
SELECT ` + checkoutColumns + `
FROM candidate_checkouts
WHERE candidate_id = ANY($1::text[])
ORDER BY created_at DESC
LIMIT $2
`
	rows, err := s.db.QueryContext(ctx, q, pq.Array(keys), limit)
	if err != nil {
		return nil, fmt.Errorf("billing: list by candidate: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]Checkout, 0, 16)
	for rows.Next() {
		c, scanErr := scanRow(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("billing: list by candidate rows: %w", err)
	}
	return out, nil
}

// ListPending returns pending checkouts, oldest first, up to limit. Drives
// the reconciler sweep.
func (s *Store) ListPending(ctx context.Context, limit int) ([]Checkout, error) {
	const q = `
SELECT ` + checkoutColumns + `
FROM candidate_checkouts
WHERE status = 'pending'
ORDER BY created_at ASC
LIMIT $1
`
	rows, err := s.db.QueryContext(ctx, q, limit)
	if err != nil {
		return nil, fmt.Errorf("billing: list pending: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]Checkout, 0, 16)
	for rows.Next() {
		c, scanErr := scanRow(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("billing: list pending rows: %w", err)
	}
	return out, nil
}

// LatePaymentWindow is how long after creation a failed checkout is still
// re-polled: a hosted session can expire on our side while the provider
// settles the charge later, and a late charge is real money. The whole time a
// checkout may still be paid: a payment accepted in the last half hour of the
// card provider's 24-hour page is delivered too.
const LatePaymentWindow = SubscriptionPayableWindow

// ListRecentlyFailed returns failed checkouts created at or after since,
// least recently checked first, up to limit. The reconciler re-polls them
// so a payment that settles after the session expired is still granted.
func (s *Store) ListRecentlyFailed(ctx context.Context, since time.Time, limit int) ([]Checkout, error) {
	const q = `
SELECT ` + checkoutColumns + `
FROM candidate_checkouts
WHERE status = 'failed' AND created_at >= $1
ORDER BY updated_at ASC
LIMIT $2
`
	rows, err := s.db.QueryContext(ctx, q, since, limit)
	if err != nil {
		return nil, fmt.Errorf("billing: list recently failed: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]Checkout, 0, 16)
	for rows.Next() {
		c, scanErr := scanRow(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("billing: list recently failed rows: %w", err)
	}
	return out, nil
}

// TouchChecked bumps updated_at on a checkout the reconciler polled
// without a status change, so ListRecentlyFailed rotates through every
// failed checkout instead of re-polling the same oldest ones.
func (s *Store) TouchChecked(ctx context.Context, promptID string) error {
	if _, err := s.db.ExecContext(ctx,
		`UPDATE candidate_checkouts SET updated_at = now() WHERE prompt_id = $1`, promptID); err != nil {
		return fmt.Errorf("billing: touch checked: %w", err)
	}
	return nil
}

// ListPaidUnactivated returns paid checkouts whose activation never completed
// and is due for a retry (under the attempt limit, past its backoff, no live
// claim), most overdue first.
func (s *Store) ListPaidUnactivated(ctx context.Context, limit int) ([]Checkout, error) {
	const q = `
SELECT ` + checkoutColumns + `
FROM candidate_checkouts
WHERE status = 'paid' AND activated_at IS NULL
  AND activation_attempts < $2
  AND (next_activation_at IS NULL OR next_activation_at <= now())
  AND (activation_claimed_at IS NULL OR activation_claimed_at < now() - make_interval(secs => $3))
ORDER BY COALESCE(next_activation_at, created_at) ASC
LIMIT $1
`
	rows, err := s.db.QueryContext(ctx, q, limit, MaxActivationAttempts, ActivationLease.Seconds())
	if err != nil {
		return nil, fmt.Errorf("billing: list paid unactivated: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]Checkout, 0, 16)
	for rows.Next() {
		c, scanErr := scanRow(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("billing: list paid unactivated rows: %w", err)
	}
	return out, nil
}

type rowScanner interface{ Scan(dest ...any) error }

func (s *Store) scanOne(row rowScanner) (Checkout, error) {
	c, err := scanRow(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Checkout{}, ErrNotFound
	}
	if err != nil {
		return Checkout{}, fmt.Errorf("billing: scan checkout: %w", err)
	}
	return c, nil
}

// scanRow scans checkoutColumns, then any columns selected after them.
func scanRow(row rowScanner, extra ...any) (Checkout, error) {
	var c Checkout
	var status string
	err := row.Scan(append([]any{
		&c.PromptID, &c.CandidateID, &c.PlanID, &c.Route, &status, &c.SubscriptionID,
		&c.AmountCents, &c.Currency, &c.Country, &c.RedirectURL, &c.Error, &c.CreatedAt, &c.UpdatedAt,
		&c.ActivatedAt, &c.PaidAt, &c.Kind, &c.BillingSubscriptionID, &c.BillingInvoiceID,
		&c.RefundState, &c.RefundAppliedAt, &c.BillingSessionRef, &c.PaidPeriodEnd,
		&c.USDCents, &c.RateMicros, &c.RateID, &c.RateAt,
	}, extra...)...)
	c.Status = Status(status)
	return c, err
}

// RefundWatch is how long after payment a paid checkout is watched for a
// refund (the money-back guarantee is 14 days; refunds can be issued and
// reported later than the request).
const RefundWatch = 30 * 24 * time.Hour

// ListRefundWatch returns paid, activated checkouts of seeker plans (passes
// and subscriptions) paid at or after since whose refund is not applied,
// least recently checked first, up to limit. A subscription checkout
// already seen fully refunded is left out: billing's subscription.refunded
// event applies it.
func (s *Store) ListRefundWatch(ctx context.Context, since time.Time, limit int) ([]Checkout, error) {
	q := `
SELECT ` + checkoutColumns + `
FROM candidate_checkouts
WHERE status = 'paid' AND refund_applied_at IS NULL
  AND NOT (kind = 'subscription' AND refund_state = 'full')
  AND activated_at IS NOT NULL
  AND paid_at >= $1
  AND NOT (plan_id = ANY($3::text[]))
ORDER BY refund_checked_at ASC NULLS FIRST, paid_at
LIMIT $2
`
	rows, err := s.db.QueryContext(ctx, q, since, limit, pq.Array(oneTimeIDs()))
	if err != nil {
		return nil, fmt.Errorf("billing: list refund watch: %w", err)
	}
	return collectRows(rows, "refund watch")
}

// RecordRefundCheck stores the refund signal read for a paid checkout
// (state "" none, partial) and rotates it to the back of the watch. A full
// refund is applied with the candidate change (SubscriptionMirror.ApplyFullRefund).
func (s *Store) RecordRefundCheck(ctx context.Context, promptID, state, amount string) error {
	const q = `
UPDATE candidate_checkouts
SET refund_checked_at = now(),
    refund_state = CASE WHEN refund_state = 'full' OR $2 = '' THEN refund_state ELSE $2 END,
    refunded_amount = CASE WHEN refund_state = 'full' OR $3 = '' THEN refunded_amount ELSE $3 END
WHERE prompt_id = $1`
	if _, err := s.db.ExecContext(ctx, q, promptID, state, amount); err != nil {
		return fmt.Errorf("billing: record refund check: %w", err)
	}
	return nil
}

// ListRefundDeferred returns subscription checkouts whose full refund was
// recorded at or before before (refund_checked_at: the watch defers them
// to billing's subscription.refunded event) and is still not applied,
// oldest first, up to limit.
func (s *Store) ListRefundDeferred(ctx context.Context, before time.Time, limit int) ([]Checkout, error) {
	if limit <= 0 {
		limit = 100
	}
	const q = `
SELECT ` + checkoutColumns + `
FROM candidate_checkouts
WHERE status = 'paid' AND refund_state = 'full' AND refund_applied_at IS NULL
  AND (kind = 'subscription' OR billing_subscription_id <> '')
  AND refund_checked_at <= $1
ORDER BY refund_checked_at
LIMIT $2`
	rows, err := s.db.QueryContext(ctx, q, before, limit)
	if err != nil {
		return nil, fmt.Errorf("billing: list deferred refunds: %w", err)
	}
	return collectRows(rows, "deferred refunds")
}

// ListRefundCancelPending returns refunded subscription checkouts whose
// renewal has not been cancelled in billing yet.
func (s *Store) ListRefundCancelPending(ctx context.Context, limit int) ([]Checkout, error) {
	q := `
SELECT ` + checkoutColumns + `
FROM candidate_checkouts
WHERE refund_applied_at IS NOT NULL AND refund_cancelled_at IS NULL
  AND billing_subscription_id <> ''
ORDER BY refund_applied_at
LIMIT $1
`
	rows, err := s.db.QueryContext(ctx, q, limit)
	if err != nil {
		return nil, fmt.Errorf("billing: list refund cancel pending: %w", err)
	}
	return collectRows(rows, "refund cancel pending")
}

// MarkRefundCancelled records that the refunded subscription will not renew.
func (s *Store) MarkRefundCancelled(ctx context.Context, promptID string) error {
	if _, err := s.db.ExecContext(ctx,
		`UPDATE candidate_checkouts SET refund_cancelled_at = COALESCE(refund_cancelled_at, now()) WHERE prompt_id = $1`,
		promptID); err != nil {
		return fmt.Errorf("billing: mark refund cancelled: %w", err)
	}
	return nil
}

func oneTimeIDs() []string {
	out := make([]string, 0, len(oneTimeProducts))
	for _, p := range oneTimeProducts {
		out = append(out, string(p.ID))
	}
	return out
}

func collectRows(rows *sql.Rows, what string) ([]Checkout, error) {
	defer func() { _ = rows.Close() }()
	out := make([]Checkout, 0, 16)
	for rows.Next() {
		c, err := scanRow(rows)
		if err != nil {
			return nil, fmt.Errorf("billing: scan %s: %w", what, err)
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("billing: %s rows: %w", what, err)
	}
	return out, nil
}
