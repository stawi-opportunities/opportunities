package moderation

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/pitabwire/util"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/crawlaccept"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
)

// Scam moderation action values and actors.
const (
	ScamActionUnchanged = "unchanged"
	ScamActionRemoved   = "removed"

	ScamHandledByClassifier    = "scam_classifier"
	ScamHandledByFlagThreshold = "scam_flag_threshold"
	ScamHandledByOperator      = "operator"

	ScamSweepDefaultLimit = 100
	ScamSweepMaxLimit     = 500
	// ScamRemovalSLA is the proposed 24-hour handling target for a confirmed
	// scam listing from its first report to removal. It is recorded with each
	// removal; live metric claims require live data (not fixtures).
	ScamRemovalSLA = 24 * time.Hour
)

var (
	// ErrScamListingNotFound means no listing has the slug.
	ErrScamListingNotFound = errors.New("moderation: scam listing not found")
	// ErrScamUnavailable means the service has no database handle.
	ErrScamUnavailable = errors.New("moderation: scam service unavailable")
)

// ScamEvaluation is the classifier's explainable view of one listing.
type ScamEvaluation struct {
	Slug            string                     `json:"slug"`
	CanonicalID     string                     `json:"canonical_id,omitempty"`
	SourceID        string                     `json:"source_id,omitempty"`
	FlagCount       int                        `json:"flag_count"`
	FirstReportedAt *time.Time                 `json:"first_reported_at,omitempty"`
	Assessment      crawlaccept.ScamAssessment `json:"assessment"`
}

// ScamActionResult is one removal decision (or unchanged) with its handling
// time recorded against the first report.
type ScamActionResult struct {
	Slug            string         `json:"slug"`
	Action          string         `json:"action"`
	HiddenReason    string         `json:"hidden_reason,omitempty"`
	HandledBy       string         `json:"handled_by,omitempty"`
	HandlingSeconds *int64         `json:"handling_seconds,omitempty"`
	Evaluation      ScamEvaluation `json:"evaluation"`
}

// ScamSweepResult is one bounded sweep pass.
type ScamSweepResult struct {
	Scanned   int `json:"scanned"`
	Removed   int `json:"removed"`
	Unchanged int `json:"unchanged"`
	Failures  int `json:"failures"`
	Within24h int `json:"within_24h"`
}

// ScamMetrics summarises recorded scam removals and their handling times.
type ScamMetrics struct {
	Since              time.Time      `json:"since"`
	Removed            int            `json:"removed"`
	WithHandlingTime   int            `json:"with_handling_time"`
	Within24h          int            `json:"within_24h"`
	MaxHandlingSeconds int64          `json:"max_handling_seconds"`
	AvgHandlingSeconds float64        `json:"avg_handling_seconds"`
	ByActor            map[string]int `json:"by_actor,omitempty"`
}

// ScamService applies the scam classifier to stored listings and records
// removals and handling times. All writes are conditional updates (no locks)
// so concurrent sweeps, flag reports and moderator actions converge.
type ScamService struct {
	DB  func(ctx context.Context, readOnly bool) *gorm.DB
	Now func() time.Time
	// OnScamConfirmed, when set, is called after a listing is confirmed
	// removed as a scam (classifier, flag threshold or operator). The call is
	// best-effort: a failure is logged and the moderation write stands; the
	// scam guarantee sweep retries from the recorded listing state.
	OnScamConfirmed func(ctx context.Context, slug string) error
}

func (s *ScamService) notifyConfirmed(ctx context.Context, slug string) {
	if s == nil || s.OnScamConfirmed == nil {
		return
	}
	if err := s.OnScamConfirmed(ctx, slug); err != nil {
		util.Log(ctx).WithError(err).WithField("slug", slug).
			Warn("moderation: scam confirmation downstream hook failed; guarantee sweep will retry")
	}
}

// NewScamService builds the service over the product database handle.
func NewScamService(db func(ctx context.Context, readOnly bool) *gorm.DB) *ScamService {
	return &ScamService{DB: db}
}

// Available reports whether the service has a database function wired.
func (s *ScamService) Available() bool { return s != nil && s.DB != nil }

func (s *ScamService) now() time.Time {
	if s != nil && s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

type scamListing struct {
	CanonicalID   string
	Slug          string
	Kind          string
	SourceID      string
	Title         string
	Description   string
	IssuingEntity string
	Hidden        bool
	HiddenReason  string
	Attributes    json.RawMessage
	UpdatedAt     time.Time
}

type removalMeta struct {
	Action          string `json:"action"`
	HandledBy       string `json:"handled_by"`
	Operator        string `json:"operator,omitempty"`
	Reason          string `json:"reason"`
	HandledAt       string `json:"handled_at"`
	FirstReportedAt string `json:"first_reported_at,omitempty"`
	HandlingSeconds *int64 `json:"handling_seconds,omitempty"`
	FlagCount       int    `json:"flag_count"`
}

func loadScamListing(ctx context.Context, db *gorm.DB, slug string) (*scamListing, error) {
	if db == nil {
		return nil, ErrScamUnavailable
	}
	var rows []scamListing
	err := db.WithContext(ctx).Raw(`SELECT canonical_id, slug, COALESCE(kind, '') AS kind,
			COALESCE(source_id, '') AS source_id, COALESCE(title, '') AS title,
			COALESCE(description, '') AS description, COALESCE(issuing_entity, '') AS issuing_entity,
			hidden, COALESCE(hidden_reason, '') AS hidden_reason,
			COALESCE(attributes, '{}'::jsonb) AS attributes, updated_at
		FROM opportunities WHERE slug = ? LIMIT 1`, slug).Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("moderation: load scam listing %s: %w", slug, err)
	}
	if len(rows) == 0 {
		return nil, ErrScamListingNotFound
	}
	return &rows[0], nil
}

func loadScamFlags(ctx context.Context, db *gorm.DB, slug string, unresolvedOnly bool) (int, *time.Time, error) {
	if db == nil {
		return 0, nil, ErrScamUnavailable
	}
	q := `SELECT COUNT(*) AS flag_count, MIN(created_at) AS first_reported_at
		FROM opportunity_flags WHERE opportunity_slug = ? AND reason = ? AND deleted_at IS NULL`
	args := []any{slug, string(domain.FlagScam)}
	if unresolvedOnly {
		q += ` AND resolved_at IS NULL`
	}
	var row struct {
		FlagCount       int
		FirstReportedAt sql.NullTime
	}
	if err := db.WithContext(ctx).Raw(q, args...).Scan(&row).Error; err != nil {
		return 0, nil, fmt.Errorf("moderation: load scam flags for %s: %w", slug, err)
	}
	var first *time.Time
	if row.FirstReportedAt.Valid {
		t := row.FirstReportedAt.Time.UTC()
		first = &t
	}
	return row.FlagCount, first, nil
}

func loadSourceScamHistory(ctx context.Context, db *gorm.DB, sourceID, excludeSlug string) (flagged, removed int, err error) {
	if db == nil || sourceID == "" {
		return 0, 0, nil
	}
	var row struct {
		Flagged int
		Removed int
	}
	err = db.WithContext(ctx).Raw(`SELECT
			(SELECT COUNT(DISTINCT o.slug) FROM opportunity_flags f
			   JOIN opportunities o ON o.slug = f.opportunity_slug
			  WHERE o.source_id = ? AND o.slug <> ?
			    AND f.reason = ? AND f.resolved_at IS NULL AND f.deleted_at IS NULL) AS flagged,
			(SELECT COUNT(DISTINCT o.slug) FROM opportunities o
			  WHERE o.source_id = ? AND o.slug <> ? AND o.hidden = true
			    AND (COALESCE(o.hidden_reason, '') LIKE 'moderation: scam%'
			         OR COALESCE(o.hidden_reason, '') LIKE 'flag_resolved_hide%')) AS removed`,
		sourceID, excludeSlug, string(domain.FlagScam), sourceID, excludeSlug).Scan(&row).Error
	if err != nil {
		return 0, 0, fmt.Errorf("moderation: source scam history for %s: %w", sourceID, err)
	}
	return row.Flagged, row.Removed, nil
}

func storedScamAssessment(attrs json.RawMessage) *crawlaccept.ScamAssessment {
	if len(attrs) == 0 {
		return nil
	}
	var wrap struct {
		Moderation struct {
			Assessment *crawlaccept.ScamAssessment `json:"assessment"`
		} `json:"moderation"`
	}
	if err := json.Unmarshal(attrs, &wrap); err != nil {
		return nil
	}
	return wrap.Moderation.Assessment
}

func readRemovalMeta(attrs json.RawMessage) *removalMeta {
	if len(attrs) == 0 {
		return nil
	}
	var wrap struct {
		Moderation struct {
			Removal *removalMeta `json:"removal"`
		} `json:"moderation"`
	}
	if err := json.Unmarshal(attrs, &wrap); err != nil {
		return nil
	}
	return wrap.Moderation.Removal
}

func (s *ScamService) evaluateWithDB(ctx context.Context, db *gorm.DB, slug string, unresolvedOnly bool) (*scamListing, ScamEvaluation, error) {
	listing, err := loadScamListing(ctx, db, slug)
	if err != nil {
		return nil, ScamEvaluation{}, err
	}
	flagCount, firstReported, err := loadScamFlags(ctx, db, slug, unresolvedOnly)
	if err != nil {
		return nil, ScamEvaluation{}, err
	}
	rep := crawlaccept.SourceReputation{SourceID: listing.SourceID}
	if stored := storedScamAssessment(listing.Attributes); stored != nil && stored.SourceReputation != nil {
		rep = *stored.SourceReputation
		if listing.SourceID != "" {
			rep.SourceID = listing.SourceID
		}
	}
	if listing.SourceID != "" {
		flagged, removed, herr := loadSourceScamHistory(ctx, db, listing.SourceID, slug)
		if herr != nil {
			return nil, ScamEvaluation{}, herr
		}
		rep.FlaggedListings = flagged
		rep.RemovedListings = removed
	}
	assessment := crawlaccept.ClassifyScam(crawlaccept.ScamInput{
		Kind:                listing.Kind,
		Title:               listing.Title,
		Description:         listing.Description,
		Company:             listing.IssuingEntity,
		Reputation:          rep,
		UnresolvedScamFlags: flagCount,
	})
	assessment.AssessedAt = s.now().Format(time.RFC3339)
	return listing, ScamEvaluation{
		Slug: listing.Slug, CanonicalID: listing.CanonicalID, SourceID: listing.SourceID,
		FlagCount: flagCount, FirstReportedAt: firstReported, Assessment: assessment,
	}, nil
}

// Evaluate returns the current classifier assessment for a listing without
// changing it.
func (s *ScamService) Evaluate(ctx context.Context, slug string) (ScamEvaluation, error) {
	if !s.Available() {
		return ScamEvaluation{}, ErrScamUnavailable
	}
	db := s.DB(ctx, true)
	if db == nil {
		return ScamEvaluation{}, ErrScamUnavailable
	}
	_, ev, err := s.evaluateWithDB(ctx, db, slug, true)
	return ev, err
}

func withModerationRemoval(existing json.RawMessage, ev ScamEvaluation, reason, handledBy, operator string, now time.Time) ([]byte, error) {
	attrs := map[string]any{}
	if len(existing) > 0 && string(existing) != "null" {
		if err := json.Unmarshal(existing, &attrs); err != nil {
			return nil, fmt.Errorf("moderation: parse listing attributes: %w", err)
		}
	}
	mod := map[string]any{}
	if current, ok := attrs[crawlaccept.ModerationAttr].(map[string]any); ok && current != nil {
		for k, v := range current {
			mod[k] = v
		}
	}
	mod["assessment"] = ev.Assessment
	meta := removalMeta{
		Action: "removed", HandledBy: handledBy, Operator: operator, Reason: reason,
		HandledAt: now.UTC().Format(time.RFC3339), FlagCount: ev.FlagCount,
	}
	if ev.FirstReportedAt != nil {
		first := ev.FirstReportedAt.UTC()
		meta.FirstReportedAt = first.Format(time.RFC3339)
		seconds := int64(now.UTC().Sub(first).Seconds())
		if seconds < 0 {
			seconds = 0
		}
		meta.HandlingSeconds = &seconds
	}
	mod["removal"] = meta
	attrs[crawlaccept.ModerationAttr] = mod
	return json.Marshal(attrs)
}

func (s *ScamService) hideScamListing(ctx context.Context, db *gorm.DB, listing *scamListing, ev ScamEvaluation,
	reason, handledBy, operator string, now time.Time,
) (ScamActionResult, error) {
	attrs, err := withModerationRemoval(listing.Attributes, ev, reason, handledBy, operator, now)
	if err != nil {
		return ScamActionResult{}, err
	}
	res := db.WithContext(ctx).Exec(`UPDATE opportunities
		SET hidden = true, hidden_reason = ?, attributes = ?::jsonb, updated_at = ?
		WHERE slug = ? AND hidden = false`, reason, string(attrs), now, ev.Slug)
	if res.Error != nil {
		return ScamActionResult{}, fmt.Errorf("moderation: remove scam listing %s: %w", ev.Slug, res.Error)
	}
	if res.RowsAffected == 0 {
		return ScamActionResult{Slug: ev.Slug, Action: ScamActionUnchanged, Evaluation: ev}, nil
	}
	s.notifyConfirmed(ctx, ev.Slug)
	return actionResult(ev, reason, handledBy, now), nil
}

func actionResult(ev ScamEvaluation, reason, handledBy string, now time.Time) ScamActionResult {
	out := ScamActionResult{
		Slug: ev.Slug, Action: ScamActionRemoved, HiddenReason: reason,
		HandledBy: handledBy, Evaluation: ev,
	}
	if ev.FirstReportedAt != nil {
		seconds := int64(now.UTC().Sub(ev.FirstReportedAt.UTC()).Seconds())
		if seconds < 0 {
			seconds = 0
		}
		out.HandlingSeconds = &seconds
	}
	return out
}

// EvaluateAndAct classifies a listing and removes it when the classifier
// verdict is remove, or when the legacy distinct-scam-flag threshold is met.
// Concurrent callers only change the row once (conditional update on
// hidden=false); the loser sees unchanged.
func (s *ScamService) EvaluateAndAct(ctx context.Context, slug string) (ScamActionResult, error) {
	if !s.Available() {
		return ScamActionResult{}, ErrScamUnavailable
	}
	db := s.DB(ctx, false)
	if db == nil {
		return ScamActionResult{}, ErrScamUnavailable
	}
	listing, ev, err := s.evaluateWithDB(ctx, db, slug, true)
	if err != nil {
		return ScamActionResult{}, err
	}
	if listing.Hidden {
		return ScamActionResult{
			Slug: slug, Action: ScamActionUnchanged, HiddenReason: listing.HiddenReason, Evaluation: ev,
		}, nil
	}
	reason, handledBy := "", ""
	switch {
	case ev.Assessment.Verdict == crawlaccept.ScamVerdictRemove:
		reason, handledBy = crawlaccept.ScamRemovalReason(ev.Assessment), ScamHandledByClassifier
	case ev.FlagCount >= domain.FlagAutoActionThreshold:
		reason, handledBy = crawlaccept.ScamFlagThresholdReason(ev.Assessment, ev.FlagCount), ScamHandledByFlagThreshold
	default:
		return ScamActionResult{Slug: slug, Action: ScamActionUnchanged, Evaluation: ev}, nil
	}
	return s.hideScamListing(ctx, db, listing, ev, reason, handledBy, "", s.now())
}

// RecordOperatorRemoval attaches the moderator's confirmed removal (the
// caller already hid the listing, or this hides it if still visible) and
// records handling time from the first scam report. A removal already
// recorded by the classifier keeps its earlier handling time.
func (s *ScamService) RecordOperatorRemoval(ctx context.Context, slug, reason, actor string) (ScamActionResult, error) {
	if !s.Available() {
		return ScamActionResult{}, ErrScamUnavailable
	}
	db := s.DB(ctx, false)
	if db == nil {
		return ScamActionResult{}, ErrScamUnavailable
	}
	listing, ev, err := s.evaluateWithDB(ctx, db, slug, false)
	if err != nil {
		return ScamActionResult{}, err
	}
	now := s.now()
	if existing := readRemovalMeta(listing.Attributes); existing != nil {
		out := ScamActionResult{
			Slug: slug, Action: ScamActionRemoved, HiddenReason: listing.HiddenReason,
			HandledBy: existing.HandledBy, HandlingSeconds: existing.HandlingSeconds, Evaluation: ev,
		}
		s.notifyConfirmed(ctx, slug)
		return out, nil
	}
	if listing.Hidden {
		attrs, err := withModerationRemoval(listing.Attributes, ev, reason, ScamHandledByOperator, actor, now)
		if err != nil {
			return ScamActionResult{}, err
		}
		res := db.WithContext(ctx).Exec(`UPDATE opportunities
			SET attributes = ?::jsonb, updated_at = ?
			WHERE slug = ? AND hidden = true`, string(attrs), now, slug)
		if res.Error != nil {
			return ScamActionResult{}, fmt.Errorf("moderation: record operator removal %s: %w", slug, res.Error)
		}
		s.notifyConfirmed(ctx, slug)
		return actionResult(ev, listing.HiddenReason, ScamHandledByOperator, now), nil
	}
	return s.hideScamListing(ctx, db, listing, ev, reason, ScamHandledByOperator, actor, now)
}

// Sweep evaluates up to limit live listings with unresolved scam flags,
// oldest report first, and removes the ones the classifier or the flag
// threshold confirms. One bounded pass: no goroutines or tickers. Trustage
// schedules it; calling it twice is idempotent.
func (s *ScamService) Sweep(ctx context.Context, limit int) (ScamSweepResult, error) {
	var result ScamSweepResult
	if !s.Available() {
		return result, ErrScamUnavailable
	}
	if limit <= 0 {
		limit = ScamSweepDefaultLimit
	}
	if limit > ScamSweepMaxLimit {
		limit = ScamSweepMaxLimit
	}
	db := s.DB(ctx, true)
	if db == nil {
		return result, ErrScamUnavailable
	}
	var candidates []struct{ Slug string }
	err := db.WithContext(ctx).Raw(`SELECT o.slug
		FROM opportunities o
		JOIN opportunity_flags f ON f.opportunity_slug = o.slug
		WHERE o.hidden = false AND o.status = 'active'
		  AND f.reason = ? AND f.resolved_at IS NULL AND f.deleted_at IS NULL
		GROUP BY o.slug
		ORDER BY MIN(f.created_at) ASC, o.slug ASC
		LIMIT ?`, string(domain.FlagScam), limit).Scan(&candidates).Error
	if err != nil {
		return result, fmt.Errorf("moderation: scam sweep candidates: %w", err)
	}
	for _, c := range candidates {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		action, aerr := s.EvaluateAndAct(ctx, c.Slug)
		if aerr != nil {
			util.Log(ctx).WithError(aerr).WithField("slug", c.Slug).Warn("moderation: scam sweep item failed")
			result.Failures++
			continue
		}
		result.Scanned++
		if action.Action != ScamActionRemoved {
			result.Unchanged++
			continue
		}
		result.Removed++
		if action.HandlingSeconds != nil && *action.HandlingSeconds <= int64(ScamRemovalSLA/time.Second) {
			result.Within24h++
		}
	}
	return result, nil
}

// Metrics summarises recorded scam removals since the given time (zero:
// the last 30 days) from the moderation metadata on hidden listings. It
// reports only recorded values, never estimates.
func (s *ScamService) Metrics(ctx context.Context, since time.Time) (ScamMetrics, error) {
	out := ScamMetrics{ByActor: map[string]int{}}
	if !s.Available() {
		return out, ErrScamUnavailable
	}
	if since.IsZero() {
		since = s.now().Add(-30 * 24 * time.Hour)
	}
	since = since.UTC()
	out.Since = since
	db := s.DB(ctx, true)
	if db == nil {
		return out, ErrScamUnavailable
	}
	var rows []struct {
		HiddenReason string
		Attributes   json.RawMessage
	}
	err := db.WithContext(ctx).Raw(`SELECT COALESCE(hidden_reason, '') AS hidden_reason,
			COALESCE(attributes, '{}'::jsonb) AS attributes
		FROM opportunities
		WHERE hidden = true AND updated_at >= ?
		  AND (COALESCE(hidden_reason, '') LIKE 'moderation: scam%'
		       OR COALESCE(hidden_reason, '') LIKE 'flag_resolved_hide%'
		       OR COALESCE(hidden_reason, '') = 'scam flag threshold')`, since).Scan(&rows).Error
	if err != nil {
		return out, fmt.Errorf("moderation: scam metrics: %w", err)
	}
	var total float64
	for _, row := range rows {
		out.Removed++
		meta := readRemovalMeta(row.Attributes)
		if meta == nil || meta.HandlingSeconds == nil {
			continue
		}
		seconds := *meta.HandlingSeconds
		out.WithHandlingTime++
		total += float64(seconds)
		if seconds > out.MaxHandlingSeconds {
			out.MaxHandlingSeconds = seconds
		}
		if seconds <= int64(ScamRemovalSLA/time.Second) {
			out.Within24h++
		}
		if meta.HandledBy != "" {
			out.ByActor[meta.HandledBy]++
		}
	}
	if out.WithHandlingTime > 0 {
		out.AvgHandlingSeconds = total / float64(out.WithHandlingTime)
	}
	if len(out.ByActor) == 0 {
		out.ByActor = nil
	}
	return out, nil
}
