package scamguarantee

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/pitabwire/util"
	"github.com/rs/xid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/stawi-opportunities/opportunities/pkg/billing"
)

const (
	// DefaultSweepLimit bounds one guarantee sweep pass.
	DefaultSweepLimit = 100
	// MaxSweepLimit is the largest bounded sweep pass.
	MaxSweepLimit = 500
	// DefaultLookback is how far back the sweep looks for recently confirmed
	// scam listings that may still need cases created.
	DefaultLookback = 90 * 24 * time.Hour
	// claimLease is how long a claim is honoured before another worker may
	// take over a crashed/hung case.
	claimLease = 2 * time.Minute
	// maxAttempts is the retry ceiling for transient billing errors before a
	// case is left for an operator (manual_required).
	maxAttempts = 10
	retryBase   = time.Minute
	retryCap    = 6 * time.Hour
)

var (
	// ErrUnavailable means the service has no database handle.
	ErrUnavailable = errors.New("scamguarantee: service unavailable")
	// ErrListingNotFound means no listing has the slug.
	ErrListingNotFound = errors.New("scamguarantee: listing not found")
)

// Service records and resolves scam-job guarantee cases. It uses conditional
// updates and unique idempotency keys, never database locks.
type Service struct {
	DB       func(ctx context.Context, readOnly bool) *gorm.DB
	Refunder billing.InvoiceRefunder
	Invoices billing.InvoiceHistory
	Now      func() time.Time
	NewID    func() string
}

// NewService builds the guarantee service. refunder and invoices may be nil
// (for example in the API process which records pending cases only).
func NewService(db func(ctx context.Context, readOnly bool) *gorm.DB, refunder billing.InvoiceRefunder, invoices billing.InvoiceHistory) *Service {
	return &Service{DB: db, Refunder: refunder, Invoices: invoices}
}

// Available reports whether a database function is wired.
func (s *Service) Available() bool { return s != nil && s.DB != nil }

func (s *Service) now() time.Time {
	if s != nil && s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

func (s *Service) newID() string {
	if s != nil && s.NewID != nil {
		return s.NewID()
	}
	return xid.New().String()
}

// SweepResult summarises one guarantee pass (or one listing process call).
type SweepResult struct {
	ListingsScanned int `json:"listings_scanned"`
	CasesCreated    int `json:"cases_created"`
	CasesProcessed  int `json:"cases_processed"`
	Refunded        int `json:"refunded"`
	Queued          int `json:"queued"`
	NoPayment       int `json:"no_payment"`
	Revoked         int `json:"revoked"`
	ManualRequired  int `json:"manual_required"`
	Failed          int `json:"failed"`
	Covered         int `json:"covered"`
	Failures        int `json:"failures"`
}

func (r *SweepResult) count(status string) {
	switch status {
	case StatusRefunded:
		r.Refunded++
	case StatusRefundQueued:
		r.Queued++
	case StatusNoPayment:
		r.NoPayment++
	case StatusRevoked:
		r.Revoked++
	case StatusManualRequired:
		r.ManualRequired++
	case StatusRefundFailed:
		r.Failed++
	case StatusCovered:
		r.Covered++
	}
}

// Metrics summarises recorded guarantee cases since the given time.
type Metrics struct {
	Since              time.Time      `json:"since"`
	Total              int            `json:"total"`
	Pending            int            `json:"pending"`
	RefundQueued       int            `json:"refund_queued"`
	Refunded           int            `json:"refunded"`
	NoPayment          int            `json:"no_payment"`
	Revoked            int            `json:"revoked"`
	ManualRequired     int            `json:"manual_required"`
	RefundFailed       int            `json:"refund_failed"`
	Covered            int            `json:"covered"`
	WithHandlingTime   int            `json:"with_handling_time"`
	AvgHandlingSeconds float64        `json:"avg_handling_seconds"`
	MaxHandlingSeconds int64          `json:"max_handling_seconds"`
	ByStatus           map[string]int `json:"by_status,omitempty"`
}

// CaseFilter narrows ListCases.
type CaseFilter struct {
	Status string
	Slug   string
	Limit  int
}

// ListingRecord is the listing fields the guarantee needs.
type ListingRecord struct {
	Slug         string
	CanonicalID  string
	Hidden       bool
	HiddenReason string
	Attributes   json.RawMessage
	UpdatedAt    time.Time
}

type removalMeta struct {
	Action          string `json:"action"`
	HandledAt       string `json:"handled_at"`
	FirstReportedAt string `json:"first_reported_at"`
	Reason          string `json:"reason"`
}

func loadListing(ctx context.Context, db *gorm.DB, slug string) (*ListingRecord, error) {
	var rows []ListingRecord
	err := db.WithContext(ctx).Raw(`SELECT slug, canonical_id, hidden,
			COALESCE(hidden_reason, '') AS hidden_reason,
			COALESCE(attributes, '{}'::jsonb) AS attributes, updated_at
		FROM opportunities WHERE slug = ? LIMIT 1`, slug).Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("scamguarantee: load listing %s: %w", slug, err)
	}
	if len(rows) == 0 {
		return nil, ErrListingNotFound
	}
	return &rows[0], nil
}

// IsConfirmedScamReason reports whether hidden_reason is one of the scam
// removal reasons used by moderation.
func IsConfirmedScamReason(reason string) bool {
	r := strings.ToLower(strings.TrimSpace(reason))
	return strings.HasPrefix(r, "moderation: scam") ||
		strings.HasPrefix(r, "flag_resolved_hide") ||
		r == "scam flag threshold"
}

func listingConfirmation(l *ListingRecord, now time.Time) (confirmed bool, handledAt time.Time, firstReported *time.Time) {
	if l == nil || !l.Hidden || !IsConfirmedScamReason(l.HiddenReason) {
		return false, time.Time{}, nil
	}
	var wrap struct {
		Moderation struct {
			Removal removalMeta `json:"removal"`
		} `json:"moderation"`
	}
	if len(l.Attributes) > 0 {
		_ = json.Unmarshal(l.Attributes, &wrap)
	}
	meta := wrap.Moderation.Removal
	reason := strings.ToLower(strings.TrimSpace(l.HiddenReason))
	// flag_resolved_hide is also used for hiding non-scam flags; only a
	// moderation-recorded removal (action "removed") is a scam confirmation.
	if strings.HasPrefix(reason, "flag_resolved_hide") && meta.Action != "removed" {
		return false, time.Time{}, nil
	}
	if t, err := time.Parse(time.RFC3339, strings.TrimSpace(meta.HandledAt)); err == nil {
		handledAt = t.UTC()
	}
	if t, err := time.Parse(time.RFC3339, strings.TrimSpace(meta.FirstReportedAt)); err == nil {
		v := t.UTC()
		firstReported = &v
	}
	if handledAt.IsZero() {
		handledAt = l.UpdatedAt.UTC()
	}
	if handledAt.IsZero() {
		handledAt = now
	}
	return true, handledAt, firstReported
}

type applicant struct {
	ApplicationID string
	CandidateID   string
}

func loadApplicants(ctx context.Context, db *gorm.DB, l *ListingRecord) ([]applicant, error) {
	if l == nil || strings.TrimSpace(l.CanonicalID) == "" {
		return nil, nil
	}
	var out []applicant
	err := db.WithContext(ctx).Raw(`SELECT application_id, candidate_id
		FROM applications
		WHERE opportunity_id IN (?, ?)
		  AND (source = 'stawi_hire' OR submission_confirmed_at IS NOT NULL OR submitted_at IS NOT NULL
		       OR status NOT IN ('new', 'applying'))
		ORDER BY created_at ASC, application_id ASC`,
		l.CanonicalID, l.Slug).Scan(&out).Error
	if err != nil {
		return nil, fmt.Errorf("scamguarantee: load applicants for %s: %w", l.CanonicalID, err)
	}
	return out, nil
}

func caseKey(canonicalID, slug, applicationID string) string {
	listing := strings.TrimSpace(canonicalID)
	if listing == "" {
		listing = strings.TrimSpace(slug)
	}
	return "scam_guarantee:case:" + listing + ":" + strings.TrimSpace(applicationID)
}

func (s *Service) ensureCases(ctx context.Context, db *gorm.DB, l *ListingRecord, confirmedAt time.Time, firstReported *time.Time) (int, error) {
	apps, err := loadApplicants(ctx, db, l)
	if err != nil {
		return 0, err
	}
	created := 0
	for _, a := range apps {
		if strings.TrimSpace(a.ApplicationID) == "" || strings.TrimSpace(a.CandidateID) == "" {
			continue
		}
		row := Case{
			IdempotencyKey:     caseKey(l.CanonicalID, l.Slug, a.ApplicationID),
			ListingSlug:        l.Slug,
			ListingCanonicalID: l.CanonicalID,
			ApplicationID:      a.ApplicationID,
			SeekerID:           a.CandidateID,
			Reason:             l.HiddenReason,
			Status:             StatusPending,
			ConfirmedAt:        confirmedAt,
			FirstReportedAt:    firstReported,
		}
		row.ID = s.newID()
		row.CreatedAt = s.now()
		row.UpdatedAt = row.CreatedAt
		res := db.WithContext(ctx).Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "idempotency_key"}},
			DoNothing: true,
		}).Create(&row)
		if res.Error != nil {
			return created, fmt.Errorf("scamguarantee: create case for %s/%s: %w", l.Slug, a.ApplicationID, res.Error)
		}
		if res.RowsAffected > 0 {
			created++
		}
	}
	return created, nil
}

// RecordConfirmed records pending cases for a confirmed scam listing without
// issuing refunds. The API process uses it when a moderator confirms a scam;
// matching's sweep processes the cases.
func (s *Service) RecordConfirmed(ctx context.Context, slug string) (SweepResult, error) {
	var res SweepResult
	if !s.Available() {
		return res, ErrUnavailable
	}
	db := s.DB(ctx, false)
	if db == nil {
		return res, ErrUnavailable
	}
	now := s.now()
	l, err := loadListing(ctx, db, slug)
	if err != nil {
		return res, err
	}
	confirmed, handledAt, first := listingConfirmation(l, now)
	if !confirmed {
		return res, nil
	}
	res.ListingsScanned = 1
	created, err := s.ensureCases(ctx, db, l, handledAt, first)
	if err != nil {
		return res, err
	}
	res.CasesCreated = created
	return res, nil
}

// ProcessListing records and processes guarantee cases for one listing. When
// the listing is no longer confirmed as a scam its pending cases are revoked
// and no refund is issued.
func (s *Service) ProcessListing(ctx context.Context, slug string) (SweepResult, error) {
	var res SweepResult
	if !s.Available() {
		return res, ErrUnavailable
	}
	db := s.DB(ctx, false)
	if db == nil {
		return res, ErrUnavailable
	}
	return s.processListing(ctx, db, slug, &res)
}

func (s *Service) processListing(ctx context.Context, db *gorm.DB, slug string, res *SweepResult) (SweepResult, error) {
	now := s.now()
	l, err := loadListing(ctx, db, slug)
	if errors.Is(err, ErrListingNotFound) {
		n, revErr := s.revokePendingForListing(ctx, db, slug, now)
		res.Revoked += int(n)
		if revErr != nil {
			return *res, revErr
		}
		return *res, nil
	}
	if err != nil {
		return *res, err
	}
	res.ListingsScanned++
	confirmed, handledAt, first := listingConfirmation(l, now)
	if !confirmed {
		n, revErr := s.revokePendingForListing(ctx, db, slug, now)
		res.Revoked += int(n)
		if revErr != nil {
			return *res, revErr
		}
		return *res, nil
	}
	created, err := s.ensureCases(ctx, db, l, handledAt, first)
	if err != nil {
		return *res, err
	}
	res.CasesCreated += created

	var cases []Case
	err = db.WithContext(ctx).
		Where("listing_slug = ? AND status = ?", slug, StatusPending).
		Where("(next_attempt_at IS NULL OR next_attempt_at <= ?)", now).
		Where("(claim_token = '' OR lease_until IS NULL OR lease_until <= ?)", now).
		Order("created_at ASC, id ASC").Find(&cases).Error
	if err != nil {
		return *res, fmt.Errorf("scamguarantee: list pending cases for %s: %w", slug, err)
	}
	for _, c := range cases {
		if err := ctx.Err(); err != nil {
			return *res, err
		}
		claimed, ok, cerr := s.claimCase(ctx, db, c.ID, now)
		if cerr != nil {
			res.Failures++
			util.Log(ctx).WithError(cerr).WithField("case_id", c.ID).Warn("scamguarantee: claim case failed")
			continue
		}
		if !ok {
			continue
		}
		status, perr := s.processClaimed(ctx, db, claimed, now)
		if perr != nil {
			res.Failures++
			util.Log(ctx).WithError(perr).WithField("case_id", c.ID).Warn("scamguarantee: process case failed")
			continue
		}
		res.CasesProcessed++
		res.count(status)
	}
	return *res, nil
}

// Sweep processes due guarantee cases and catches recently confirmed scam
// listings whose cases were not created yet. One bounded pass; called by
// Trustage. Safe to run concurrently and repeatedly.
func (s *Service) Sweep(ctx context.Context, limit int) (SweepResult, error) {
	var res SweepResult
	if !s.Available() {
		return res, ErrUnavailable
	}
	if limit <= 0 {
		limit = DefaultSweepLimit
	}
	if limit > MaxSweepLimit {
		limit = MaxSweepLimit
	}
	db := s.DB(ctx, false)
	if db == nil {
		return res, ErrUnavailable
	}
	now := s.now()

	var due []Case
	err := db.WithContext(ctx).
		Where("status IN ?", []string{StatusPending, StatusRefundQueued}).
		Where("(claim_token = '' OR lease_until IS NULL OR lease_until <= ?)", now).
		Where("(next_attempt_at IS NULL OR next_attempt_at <= ?)", now).
		Order("COALESCE(next_attempt_at, created_at) ASC, created_at ASC, id ASC").
		Limit(limit).Find(&due).Error
	if err != nil {
		return res, fmt.Errorf("scamguarantee: list due cases: %w", err)
	}
	for _, c := range due {
		if err := ctx.Err(); err != nil {
			return res, err
		}
		claimed, ok, cerr := s.claimCase(ctx, db, c.ID, now)
		if cerr != nil {
			res.Failures++
			util.Log(ctx).WithError(cerr).WithField("case_id", c.ID).Warn("scamguarantee: claim due case failed")
			continue
		}
		if !ok {
			continue
		}
		status, perr := s.processClaimed(ctx, db, claimed, now)
		if perr != nil {
			res.Failures++
			util.Log(ctx).WithError(perr).WithField("case_id", c.ID).Warn("scamguarantee: process due case failed")
			continue
		}
		res.CasesProcessed++
		res.count(status)
	}

	remaining := limit - len(due)
	if remaining < 1 {
		remaining = 1
	}
	since := now.Add(-DefaultLookback)
	var slugs []string
	err = db.WithContext(ctx).Raw(`SELECT slug FROM opportunities
		WHERE hidden = true AND updated_at >= ?
		  AND (COALESCE(hidden_reason, '') LIKE 'moderation: scam%'
		       OR COALESCE(hidden_reason, '') LIKE 'flag_resolved_hide%'
		       OR COALESCE(hidden_reason, '') = 'scam flag threshold')
		ORDER BY updated_at DESC, slug ASC LIMIT ?`, since, remaining).Scan(&slugs).Error
	if err != nil {
		return res, fmt.Errorf("scamguarantee: list confirmed scam listings: %w", err)
	}
	for _, slug := range slugs {
		if err := ctx.Err(); err != nil {
			return res, err
		}
		if _, lerr := s.processListing(ctx, db, slug, &res); lerr != nil {
			res.Failures++
			util.Log(ctx).WithError(lerr).WithField("slug", slug).Warn("scamguarantee: sweep listing failed")
		}
	}
	return res, nil
}

func (s *Service) revokePendingForListing(ctx context.Context, db *gorm.DB, slug string, now time.Time) (int64, error) {
	reason := "scam decision retracted or listing no longer confirmed as a scam"
	res := db.WithContext(ctx).Exec(`UPDATE scam_guarantee_cases
		SET status = ?, last_error = ?, completed_at = ?, handling_seconds = GREATEST(0, EXTRACT(EPOCH FROM (? - confirmed_at))::bigint),
		    claim_token = '', lease_until = NULL, next_attempt_at = NULL, updated_at = ?
		WHERE listing_slug = ? AND status = ? AND (claim_token = '' OR lease_until IS NULL OR lease_until <= ?)`,
		StatusRevoked, reason, now, now, now, slug, StatusPending, now)
	if res.Error != nil {
		return res.RowsAffected, fmt.Errorf("scamguarantee: revoke pending cases for %s: %w", slug, res.Error)
	}
	return res.RowsAffected, nil
}

func (s *Service) claimCase(ctx context.Context, db *gorm.DB, caseID string, now time.Time) (*Case, bool, error) {
	token := s.newID()
	lease := now.Add(claimLease)
	res := db.WithContext(ctx).Exec(`UPDATE scam_guarantee_cases
		SET claim_token = ?, lease_until = ?, updated_at = ?
		WHERE id = ? AND status IN (?, ?)
		  AND (claim_token = '' OR lease_until IS NULL OR lease_until <= ?)
		  AND (next_attempt_at IS NULL OR next_attempt_at <= ?)`,
		token, lease, now, caseID, StatusPending, StatusRefundQueued, now, now)
	if res.Error != nil {
		return nil, false, fmt.Errorf("scamguarantee: claim case %s: %w", caseID, res.Error)
	}
	if res.RowsAffected == 0 {
		return nil, false, nil
	}
	var c Case
	if err := db.WithContext(ctx).Where("id = ?", caseID).First(&c).Error; err != nil {
		return nil, false, fmt.Errorf("scamguarantee: reload claimed case %s: %w", caseID, err)
	}
	return &c, true, nil
}

func backoff(attempts int) time.Duration {
	if attempts < 1 {
		attempts = 1
	}
	d := retryBase
	for i := 1; i < attempts; i++ {
		d *= 2
		if d >= retryCap {
			return retryCap
		}
	}
	return d
}

func secondsBetween(from, to time.Time) *int64 {
	if from.IsZero() {
		return nil
	}
	secs := int64(to.Sub(from) / time.Second)
	if secs < 0 {
		secs = 0
	}
	return &secs
}

// finishCase updates a claimed case to a terminal/next state, fenced on the
// claim token so a stale worker cannot overwrite a newer claim.
func (s *Service) finishCase(ctx context.Context, db *gorm.DB, c *Case, updates map[string]any, now time.Time) error {
	updates["claim_token"] = ""
	updates["lease_until"] = nil
	updates["updated_at"] = now
	res := db.WithContext(ctx).Model(&Case{}).
		Where("id = ? AND claim_token = ?", c.ID, c.ClaimToken).
		Updates(updates)
	if res.Error != nil {
		return fmt.Errorf("scamguarantee: update case %s: %w", c.ID, res.Error)
	}
	return nil
}

func (s *Service) retryCase(ctx context.Context, db *gorm.DB, c *Case, cause error, now time.Time) (string, error) {
	attempts := c.Attempts + 1
	updates := map[string]any{
		"attempts":    attempts,
		"claim_token": "",
		"lease_until": nil,
		"last_error":  truncateError(cause),
		"updated_at":  now,
	}
	if attempts >= maxAttempts {
		updates["status"] = StatusManualRequired
		updates["completed_at"] = now
		updates["handling_seconds"] = secondsBetween(c.ConfirmedAt, now)
		updates["next_attempt_at"] = nil
		if err := s.finishCase(ctx, db, c, updates, now); err != nil {
			return "", err
		}
		return StatusManualRequired, nil
	}
	next := now.Add(backoff(attempts))
	updates["next_attempt_at"] = next
	// status stays pending or refund_queued
	if err := s.finishCase(ctx, db, c, updates, now); err != nil {
		return "", err
	}
	return c.Status, nil
}

func truncateError(err error) string {
	if err == nil {
		return ""
	}
	msg := err.Error()
	if len(msg) > 2000 {
		msg = msg[:2000]
	}
	return msg
}

func permanentRefundError(err error) bool {
	switch connect.CodeOf(err) {
	case connect.CodeInvalidArgument, connect.CodeFailedPrecondition, connect.CodeNotFound,
		connect.CodePermissionDenied, connect.CodeUnimplemented, connect.CodeAlreadyExists:
		return true
	}
	return false
}

func refundReference(candidateID, invoiceID string) string {
	raw := strings.TrimSpace(candidateID) + "|" + strings.TrimSpace(invoiceID)
	sum := sha256.Sum256([]byte(raw))
	return "scam_guarantee:refund:" + hex.EncodeToString(sum[:16])
}

// processClaimed handles one claimed case. On success it returns the final
// status stored, or the unchanged status for a retryable failure.
func (s *Service) processClaimed(ctx context.Context, db *gorm.DB, c *Case, now time.Time) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	// A pending case is only refundable while the listing is still a
	// confirmed scam. A queued refund was already requested; it is rechecked
	// against billing without reversing it.
	if c.Status == StatusPending {
		l, err := loadListing(ctx, db, c.ListingSlug)
		if errors.Is(err, ErrListingNotFound) {
			return s.resolveTerminal(ctx, db, c, StatusRevoked, "listing not found", now)
		}
		if err != nil {
			return s.retryCase(ctx, db, c, err, now)
		}
		confirmed, handledAt, first := listingConfirmation(l, now)
		if !confirmed {
			return s.resolveTerminal(ctx, db, c, StatusRevoked, "scam decision retracted or listing no longer confirmed as a scam", now)
		}
		// Keep the original confirmation timestamp; only fill gaps.
		if c.ConfirmedAt.IsZero() {
			c.ConfirmedAt = handledAt
		}
		if c.FirstReportedAt == nil && first != nil {
			c.FirstReportedAt = first
		}
	}

	if c.Status == StatusRefundQueued {
		if strings.TrimSpace(c.BillingInvoiceID) == "" || strings.TrimSpace(c.RefundReference) == "" {
			return s.resolveTerminal(ctx, db, c, StatusManualRequired,
				"queued refund has no invoice or idempotency reference; manual check required", now)
		}
		if s.Refunder == nil {
			updates := map[string]any{
				"last_error":      "billing refund client is not configured on this process; queued refund not rechecked",
				"next_attempt_at": now.Add(time.Hour),
			}
			if err := s.finishCase(ctx, db, c, updates, now); err != nil {
				return "", err
			}
			return StatusRefundQueued, nil
		}
		refund, rerr := s.Refunder.RefundInvoice(ctx, billing.InvoiceRefundRequest{
			InvoiceID:   c.BillingInvoiceID,
			Reference:   c.RefundReference,
			Description: "Scam-job guarantee refund for confirmed scam listing " + c.ListingSlug,
		})
		if rerr != nil {
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			if permanentRefundError(rerr) {
				return s.resolveTerminal(ctx, db, c, StatusManualRequired,
					"billing refund requires manual handling: "+truncateError(rerr), now)
			}
			return s.retryCase(ctx, db, c, rerr, now)
		}
		return s.applyRefundResult(ctx, db, c, refund, now)
	}

	lookup, lerr := s.lookupPayment(ctx, db, c, now)
	if lerr != nil {
		return s.retryCase(ctx, db, c, lerr, now)
	}
	if !lookup.Found {
		status := StatusNoPayment
		reason := lookup.Reason
		if lookup.Manual {
			status = StatusManualRequired
			if reason == "" {
				reason = "manual refund required"
			}
		} else if reason == "" {
			reason = "no qualifying paid plan month"
		}
		return s.resolveTerminal(ctx, db, c, status, reason, now)
	}

	ref := refundReference(c.SeekerID, lookup.InvoiceID)
	c.PaymentRef = lookup.PaymentRef
	c.BillingInvoiceID = lookup.InvoiceID
	c.CandidateProfileID = lookup.CandidateProfileID
	c.AmountMinor = lookup.AmountMinor
	c.Currency = lookup.Currency
	c.RefundReference = ref

	// If another case already requested/refunded the same seeker payment,
	// this application is covered by it; do not call billing again.
	if other, oerr := s.otherCaseForInvoice(ctx, db, c, lookup.InvoiceID); oerr != nil {
		return s.retryCase(ctx, db, c, oerr, now)
	} else if other != nil {
		return s.resolveCovered(ctx, db, c, other, now)
	}

	if s.Refunder == nil {
		// Record the located payment for operators, leave the case pending
		// and do not fabricate a refund. It will be processed when matching
		// runs with billing configured.
		updates := map[string]any{
			"payment_ref":          c.PaymentRef,
			"billing_invoice_id":   c.BillingInvoiceID,
			"candidate_profile_id": c.CandidateProfileID,
			"amount_minor":         c.AmountMinor,
			"currency":             c.Currency,
			"refund_reference":     c.RefundReference,
			"last_error":           "billing refund client is not configured on this process; pending operator/billing deployment",
			"next_attempt_at":      now.Add(time.Hour),
			"claim_token":          "",
			"lease_until":          nil,
			"updated_at":           now,
		}
		if err := s.finishCase(ctx, db, c, updates, now); err != nil {
			return "", err
		}
		return StatusPending, nil
	}

	refund, rerr := s.Refunder.RefundInvoice(ctx, billing.InvoiceRefundRequest{
		InvoiceID:   lookup.InvoiceID,
		Reference:   ref,
		Description: "Scam-job guarantee refund for confirmed scam listing " + c.ListingSlug,
	})
	if rerr != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if permanentRefundError(rerr) {
			return s.resolveTerminal(ctx, db, c, StatusManualRequired,
				"billing refund requires manual handling: "+truncateError(rerr), now)
		}
		return s.retryCase(ctx, db, c, rerr, now)
	}
	return s.applyRefundResult(ctx, db, c, refund, now)
}

func (s *Service) applyRefundResult(ctx context.Context, db *gorm.DB, c *Case, refund billing.InvoiceRefund, now time.Time) (string, error) {
	if c.RequestedAt == nil {
		reqAt := now
		c.RequestedAt = &reqAt
	}
	updates := map[string]any{
		"payment_ref":          c.PaymentRef,
		"billing_invoice_id":   c.BillingInvoiceID,
		"candidate_profile_id": c.CandidateProfileID,
		"amount_minor":         c.AmountMinor,
		"currency":             c.Currency,
		"refund_reference":     c.RefundReference,
		"requested_at":         c.RequestedAt,
		"refund_id":            refund.RefundID,
		"credit_note_id":       refund.CreditNoteID,
		"credit_note_number":   refund.CreditNoteNumber,
		"claim_token":          "",
		"lease_until":          nil,
		"updated_at":           now,
	}
	if refund.AmountMinor > 0 {
		updates["amount_minor"] = refund.AmountMinor
	}
	if refund.Currency != "" {
		updates["currency"] = refund.Currency
	}
	switch refund.Status {
	case "successful":
		updates["status"] = StatusRefunded
		updates["completed_at"] = now
		updates["handling_seconds"] = secondsBetween(c.ConfirmedAt, now)
		updates["next_attempt_at"] = nil
		updates["last_error"] = ""
		if err := s.finishCase(ctx, db, c, updates, now); err != nil {
			return "", err
		}
		return StatusRefunded, nil
	case "failed":
		updates["status"] = StatusRefundFailed
		updates["completed_at"] = now
		updates["handling_seconds"] = secondsBetween(c.ConfirmedAt, now)
		updates["next_attempt_at"] = nil
		updates["last_error"] = "billing reported refund failed"
		if err := s.finishCase(ctx, db, c, updates, now); err != nil {
			return "", err
		}
		return StatusRefundFailed, nil
	case "queued", "in_process", "unknown":
		if refund.RefundID == "" && refund.Status == "unknown" {
			return s.retryCase(ctx, db, c, errors.New("billing returned no refund id or status"), now)
		}
		updates["status"] = StatusRefundQueued
		updates["handling_seconds"] = secondsBetween(c.ConfirmedAt, now)
		updates["last_error"] = ""
		updates["next_attempt_at"] = now.Add(15 * time.Minute)
		if err := s.finishCase(ctx, db, c, updates, now); err != nil {
			return "", err
		}
		return StatusRefundQueued, nil
	default:
		return s.retryCase(ctx, db, c, fmt.Errorf("billing returned unknown refund status %q", refund.Status), now)
	}
}

func (s *Service) resolveTerminal(ctx context.Context, db *gorm.DB, c *Case, status, reason string, now time.Time) (string, error) {
	updates := map[string]any{
		"status":               status,
		"last_error":           truncateError(errors.New(reason)),
		"completed_at":         now,
		"handling_seconds":     secondsBetween(c.ConfirmedAt, now),
		"next_attempt_at":      nil,
		"payment_ref":          c.PaymentRef,
		"billing_invoice_id":   c.BillingInvoiceID,
		"candidate_profile_id": c.CandidateProfileID,
		"amount_minor":         c.AmountMinor,
		"currency":             c.Currency,
		"refund_reference":     c.RefundReference,
		"requested_at":         c.RequestedAt,
		"refund_id":            c.RefundID,
		"credit_note_id":       c.CreditNoteID,
		"credit_note_number":   c.CreditNoteNumber,
	}
	if err := s.finishCase(ctx, db, c, updates, now); err != nil {
		return "", err
	}
	return status, nil
}

func (s *Service) resolveCovered(ctx context.Context, db *gorm.DB, c, other *Case, now time.Time) (string, error) {
	updates := map[string]any{
		"status":               StatusCovered,
		"last_error":           "this seeker's plan payment is already covered by guarantee case " + other.ID,
		"completed_at":         now,
		"handling_seconds":     secondsBetween(c.ConfirmedAt, now),
		"next_attempt_at":      nil,
		"payment_ref":          c.PaymentRef,
		"billing_invoice_id":   c.BillingInvoiceID,
		"candidate_profile_id": c.CandidateProfileID,
		"refund_reference":     other.RefundReference,
		"refund_id":            other.RefundID,
		"credit_note_id":       other.CreditNoteID,
		"credit_note_number":   other.CreditNoteNumber,
		"amount_minor":         c.AmountMinor,
		"currency":             c.Currency,
	}
	if err := s.finishCase(ctx, db, c, updates, now); err != nil {
		return "", err
	}
	return StatusCovered, nil
}

func (s *Service) otherCaseForInvoice(ctx context.Context, db *gorm.DB, c *Case, invoiceID string) (*Case, error) {
	var rows []Case
	err := db.WithContext(ctx).
		Where("id <> ? AND seeker_id = ? AND billing_invoice_id = ? AND status IN ?",
			c.ID, c.SeekerID, invoiceID, []string{StatusRefundQueued, StatusRefunded}).
		Order("created_at ASC").Limit(1).Find(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("scamguarantee: check existing refund for invoice %s: %w", invoiceID, err)
	}
	if len(rows) == 0 {
		return nil, nil
	}
	return &rows[0], nil
}

// Metrics summarises recorded guarantee cases since the given time (zero:
// last 30 days). It reports only recorded values, never estimates.
func (s *Service) Metrics(ctx context.Context, since time.Time) (Metrics, error) {
	out := Metrics{ByStatus: map[string]int{}}
	if !s.Available() {
		return out, ErrUnavailable
	}
	db := s.DB(ctx, true)
	if db == nil {
		return out, ErrUnavailable
	}
	if since.IsZero() {
		since = s.now().Add(-30 * 24 * time.Hour)
	}
	since = since.UTC()
	out.Since = since
	var rows []Case
	if err := db.WithContext(ctx).Where("created_at >= ?", since).Find(&rows).Error; err != nil {
		return out, fmt.Errorf("scamguarantee: metrics cases: %w", err)
	}
	var total int64
	for _, c := range rows {
		out.Total++
		out.ByStatus[c.Status]++
		switch c.Status {
		case StatusPending:
			out.Pending++
		case StatusRefundQueued:
			out.RefundQueued++
		case StatusRefunded:
			out.Refunded++
		case StatusNoPayment:
			out.NoPayment++
		case StatusRevoked:
			out.Revoked++
		case StatusManualRequired:
			out.ManualRequired++
		case StatusRefundFailed:
			out.RefundFailed++
		case StatusCovered:
			out.Covered++
		}
		if c.HandlingSeconds != nil {
			out.WithHandlingTime++
			total += *c.HandlingSeconds
			if *c.HandlingSeconds > out.MaxHandlingSeconds {
				out.MaxHandlingSeconds = *c.HandlingSeconds
			}
		}
	}
	if out.WithHandlingTime > 0 {
		out.AvgHandlingSeconds = float64(total) / float64(out.WithHandlingTime)
	}
	if len(out.ByStatus) == 0 {
		out.ByStatus = nil
	}
	return out, nil
}

// ListCases returns guarantee cases newest first for admin visibility.
func (s *Service) ListCases(ctx context.Context, f CaseFilter) ([]Case, error) {
	if !s.Available() {
		return nil, ErrUnavailable
	}
	db := s.DB(ctx, true)
	if db == nil {
		return nil, ErrUnavailable
	}
	limit := f.Limit
	if limit <= 0 {
		limit = 100
	}
	if limit > MaxSweepLimit {
		limit = MaxSweepLimit
	}
	q := db.WithContext(ctx).Model(&Case{})
	if st := strings.TrimSpace(f.Status); st != "" {
		q = q.Where("status = ?", st)
	}
	if slug := strings.TrimSpace(f.Slug); slug != "" {
		q = q.Where("listing_slug = ?", slug)
	}
	var out []Case
	if err := q.Order("created_at DESC, id DESC").Limit(limit).Find(&out).Error; err != nil {
		return nil, fmt.Errorf("scamguarantee: list cases: %w", err)
	}
	return out, nil
}
