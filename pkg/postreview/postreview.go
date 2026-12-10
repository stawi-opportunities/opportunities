// Package postreview tells people about the review of free job posts: a
// moderator when a post is held for review, so the queue at /admin/jobs
// ("Posts to review") never waits unseen, and the poster when a moderator
// releases or rejects it.
//
// Notices are rows of post_review_notices in the product database, written
// in the same transaction as the change they report (the catalog worker
// holding a post, the admin api releasing or rejecting it), so a notice
// exists exactly when its change committed. For a hold the worker writes
// one row with no recipient (a parent); the matching service turns it into
// one row per alert contact of the Stawi CV partition (set in the admin;
// POST_REVIEW_MODERATOR_CONTACT_IDS while there are none) when it drains (DrainHandler, fired by the Trustage
// workflow posts-review-notices). A release or rejection is one row
// addressed to the poster's profile, sent as is. Rows are delivered through
// service-notification; a row id is its notification id, so a retried
// send is a duplicate
// service-notification drops. Moderators are addressed by profile-service
// contact id, posters by profile id: this package never sends mail itself.
package postreview

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"buf.build/gen/go/antinvestor/notification/connectrpc/go/v2/notification/v1/notificationv1connect"
	notificationv1 "buf.build/gen/go/antinvestor/notification/protocolbuffers/go/notification/v1"
	"github.com/pitabwire/util"
	"github.com/rs/xid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/stawi-opportunities/opportunities/pkg/leasedoutbox"
	"github.com/stawi-opportunities/opportunities/pkg/notify"
)

// Notice kinds.
const (
	// KindHeld tells a moderator a post waits for review.
	KindHeld = "held"
	// KindReleased tells the poster a moderator put their post up.
	KindReleased = "released"
	// KindRejected tells the poster a moderator rejected their post, and why.
	KindRejected = "rejected"
)

// NoticeRecord is one queued notice (outbox row, delivered through
// pkg/leasedoutbox).
type NoticeRecord struct {
	ID    string `gorm:"primaryKey;type:varchar(20)"`
	Kind  string `gorm:"type:varchar(20);not null"`
	JobID string `gorm:"type:varchar(20);not null;index"`
	// DedupeKey makes an enqueue idempotent (HeldDedupeKey, ModeratorDedupeKey).
	DedupeKey string `gorm:"type:text;not null;uniqueIndex"`
	// ContactID is the moderator's profile-service contact. Empty on the
	// row the worker queues for a hold (a parent), which the drain fans
	// out to one row per configured moderator.
	ContactID string `gorm:"type:varchar(50);not null;default:''"`
	// ProfileID is the poster's profile (KindReleased, KindRejected).
	ProfileID string `gorm:"type:varchar(50);not null;default:''"`
	Title     string `gorm:"type:text;not null;default:''"`
	Slug      string `gorm:"type:text;not null;default:''"`
	// Reason is the listing's hidden_reason when the notice was queued.
	Reason        string `gorm:"type:text;not null;default:''"`
	Status        string `gorm:"type:varchar(20);not null;default:pending;index:post_review_notices_due_idx,priority:1"`
	Attempts      int    `gorm:"not null;default:0"`
	ClaimToken    string `gorm:"type:varchar(40);not null;default:''"`
	LeaseUntil    *time.Time
	NextAttemptAt *time.Time     `gorm:"index:post_review_notices_due_idx,priority:2"`
	CreatedAt     time.Time      `gorm:"not null;default:now()"`
	ModifiedAt    time.Time      `gorm:"not null;default:now()"`
	Version       int            `gorm:"not null;default:0"`
	DeletedAt     gorm.DeletedAt `gorm:"index"`
}

func (NoticeRecord) TableName() string { return "post_review_notices" }

const (
	deliverLease = 2 * time.Minute
	maxAttempts  = 10
	retryBase    = time.Minute
	retryCap     = 2 * time.Hour
	// awaitModeratorsCap bounds how long a hold waits between looks for a
	// moderator list, so one configured later is used within minutes.
	awaitModeratorsCap = 15 * time.Minute
	// sentKept and failedKept are how long settled notices stay: a failed
	// one much longer, as the record of who was never told.
	sentKept      = 30 * 24 * time.Hour
	failedKept    = 180 * 24 * time.Hour
	sweepBatch    = 500
	sweepBatches  = 20
	heldReasonPfx = "held:"
	// rejectedPfx starts the reason the admin "Reject" action stores.
	rejectedPfx = "rejected:"
)

var outbox = leasedoutbox.Table{Name: NoticeRecord{}.TableName(), MaxAttempts: maxAttempts}

// ContactIDs is ids trimmed, without blanks or repeats, in order.
func ContactIDs(ids []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	return out
}

// HeldDedupeKey is the key of the notice that job jobID was held at heldAt
// (opportunities.held_at, set by the database when the listing becomes
// held and kept while it stays held): one per hold, so a redelivered or
// retried hold queues nothing more, whatever its revision, and a post
// released and held again is a new notice. A listing without held_at (a
// database the held_at trigger has not reached) falls back to revision.
func HeldDedupeKey(jobID string, heldAt *time.Time, revision int64) string {
	if heldAt != nil && !heldAt.IsZero() {
		return KindHeld + "|" + jobID + "|" + strconv.FormatInt(heldAt.UnixMicro(), 10)
	}
	return KindHeld + "|" + jobID + "|r" + strconv.FormatInt(revision, 10)
}

// ModeratorDedupeKey is the key of the notice to moderator contactID fanned
// out of the hold notice keyed parentKey: one per hold and moderator.
func ModeratorDedupeKey(parentKey, contactID string) string {
	return parentKey + "|" + contactID
}

// Held is a post that has just been held for review.
type Held struct {
	JobID string
	// HeldAt is the listing's held_at; Revision keys the notice only when
	// it is nil (HeldDedupeKey).
	HeldAt   *time.Time
	Revision int64
	Slug     string
	Title    string
	Reason   string
}

// EnqueueHeld queues the notice of h (on db, the caller's transaction): one
// row, addressed to the moderators when it is drained. Queuing the same
// hold again is a no-op.
func EnqueueHeld(db *gorm.DB, h Held) error {
	row := NoticeRecord{
		ID: xid.New().String(), Kind: KindHeld, JobID: h.JobID, DedupeKey: HeldDedupeKey(h.JobID, h.HeldAt, h.Revision),
		Title: h.Title, Slug: h.Slug, Reason: h.Reason, Status: leasedoutbox.Pending,
	}
	if err := db.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "dedupe_key"}}, DoNothing: true}).
		Create(&row).Error; err != nil {
		return fmt.Errorf("postreview: enqueue held notice for %s: %w", h.JobID, err)
	}
	return nil
}

// Decision is a moderator's release or rejection of a held post.
type Decision struct {
	Kind      string // KindReleased or KindRejected
	JobID     string
	ProfileID string
	Slug      string
	Title     string
	Reason    string
}

// EnqueueDecision queues the poster's notice of d (on db, the caller's
// transaction). The caller queues it once per decision: only the request
// whose conditional update moved the post out of its hold does.
func EnqueueDecision(db *gorm.DB, d Decision) error {
	if d.Kind != KindReleased && d.Kind != KindRejected {
		return fmt.Errorf("postreview: unknown decision %q", d.Kind)
	}
	if strings.TrimSpace(d.ProfileID) == "" {
		return nil
	}
	id := xid.New().String()
	row := NoticeRecord{
		ID: id, Kind: d.Kind, JobID: d.JobID, DedupeKey: d.Kind + "|" + d.JobID + "|" + id,
		ProfileID: d.ProfileID, Title: d.Title, Slug: d.Slug, Reason: d.Reason, Status: leasedoutbox.Pending,
	}
	if err := db.Create(&row).Error; err != nil {
		return fmt.Errorf("postreview: enqueue %s notice for %s: %w", d.Kind, d.JobID, err)
	}
	return nil
}

// MaxReasonRunes bounds a moderator's rejection reason (the admin api
// stores at most this much, and a poster is sent at most this much).
const MaxReasonRunes = 200

// ClampReason is reason trimmed and cut to MaxReasonRunes characters.
func ClampReason(reason string) string {
	reason = strings.TrimSpace(reason)
	if r := []rune(reason); len(r) > MaxReasonRunes {
		reason = strings.TrimSpace(string(r[:MaxReasonRunes]))
	}
	return reason
}

// PublicReason is the part of a moderator's hidden reason a poster is
// shown: the text after "rejected:" (what the admin "Reject" action
// stores), clamped (ClampReason). Any other reason is an internal code
// (operator_removed, a hold) and shows nothing.
func PublicReason(reason string) string {
	rest, ok := strings.CutPrefix(strings.TrimSpace(reason), rejectedPfx)
	if !ok {
		return ""
	}
	return ClampReason(rest)
}

// JobURL is the public page of the listing with slug on site.
func JobURL(site, slug string) string {
	site = strings.TrimRight(site, "/")
	if slug == "" {
		return site + "/jobs/"
	}
	return site + "/jobs/" + url.PathEscape(slug) + "/"
}

// ReviewURL is the moderators' "Posts to review" queue on site.
func ReviewURL(site string) string {
	return strings.TrimRight(site, "/") + "/admin/jobs?review=posts"
}

// Message is the notification row sends; false when there is nothing to
// deliver (no recipient, unknown kind).
//
// A held notice asks for the SMS channel. service-notification honours a
// channel only where the contact can take it: an email contact gets the
// email, a phone contact gets an SMS and never a free-form WhatsApp
// message, which Meta rejects outside the 24-hour window. Moderator
// contacts are meant to be email contacts; a phone one still hears.
func Message(row NoticeRecord, site string) (notify.Message, bool) {
	switch row.Kind {
	case KindHeld:
		if row.ContactID == "" {
			return notify.Message{}, false
		}
		return notify.Message{
			ID:        row.ID,
			Template:  notify.DefaultTemplatePostReviewHeld,
			ContactID: row.ContactID,
			Channel:   notify.ChannelSMS,
			Variables: map[string]any{
				"job_title":  row.Title,
				"reason":     strings.TrimSpace(strings.TrimPrefix(row.Reason, heldReasonPfx)),
				"review_url": ReviewURL(site),
			},
			Priority:    notificationv1.PRIORITY_HIGH,
			PrioritySet: true,
		}, true
	case KindReleased, KindRejected:
		if row.ProfileID == "" {
			return notify.Message{}, false
		}
		vars := map[string]any{"job_title": row.Title}
		template := notify.DefaultTemplatePostReviewReleased
		if row.Kind == KindReleased {
			vars["job_url"] = JobURL(site, row.Slug)
		} else {
			template = notify.DefaultTemplatePostReviewRejected
			vars["reason"] = PublicReason(row.Reason)
		}
		// No channel is named: the poster's own channel choice applies.
		return notify.Message{
			ID: row.ID, Template: template, ProfileID: row.ProfileID, Variables: vars,
			Priority: notificationv1.PRIORITY_HIGH, PrioritySet: true,
		}, true
	default:
		return notify.Message{}, false
	}
}

// ErrNotifyUnavailable means no notification client is configured; notices
// stay pending for a deploy that has one.
var ErrNotifyUnavailable = errors.New("postreview: notification client not configured")

// Sender delivers queued notices.
type Sender struct {
	DB      func(ctx context.Context, readOnly bool) *gorm.DB
	Notify  notificationv1connect.NotificationServiceClient
	SiteURL string
	// AlertContacts reads the Stawi CV partition's alert contacts, managed
	// in the admin (pkg/moderation). When it returns any, a hold is sent to
	// them.
	AlertContacts func(ctx context.Context) ([]string, error)
	// Moderators are the profile-service contact ids a hold is sent to when
	// there are no alert contacts (POST_REVIEW_MODERATOR_CONTACT_IDS; kept
	// for one release). None leaves the holds pending.
	Moderators []string
}

// envFallbackWarned makes the env-list fallback warn once per process.
var envFallbackWarned sync.Once

// moderators is who a hold goes to: the alert contacts, else the env list.
func (s *Sender) moderators(ctx context.Context) []string {
	if s.AlertContacts != nil {
		ids, err := s.AlertContacts(ctx)
		if err != nil {
			util.Log(ctx).WithError(err).Warn("postreview: alert contacts unreadable; using POST_REVIEW_MODERATOR_CONTACT_IDS")
		} else if ids = ContactIDs(ids); len(ids) > 0 {
			return ids
		}
	}
	env := ContactIDs(s.Moderators)
	if len(env) > 0 {
		envFallbackWarned.Do(func() {
			util.Log(ctx).Warn("postreview: no alert contacts set in the admin; held posts go to " +
				"POST_REVIEW_MODERATOR_CONTACT_IDS, which is deprecated: add alert contacts under Users & settings")
		})
	}
	return env
}

// DrainResult is what one Drain did.
type DrainResult struct {
	// Claimed is the rows the drain took (a full batch means more may be due).
	Claimed int
	// Sent is the notices delivered.
	Sent int
	// FannedOut is the moderator notices created from holds; they are due
	// at once.
	FannedOut int
}

// Drain sends up to limit due notices. Concurrent drains (replicas,
// overlapping fires) never take the same row; a failed send is retried
// with backoff under the same notification id.
//
// A hold (a row with no contact) becomes one notice per moderator, created
// with the hold marked sent in one transaction; with no moderator
// configured it waits, its attempt given back, and the pending-age gauge
// shows it.
//
// A drain whose ctx ends mid-batch stops before the next send. The rows it
// claimed but did not settle stay leased until their lease runs out (the
// database cannot be written once ctx has ended, and the drain must not
// outlive its caller), then the next drain retries them under the same
// notification id; such an interruption costs a row one attempt.
func (s *Sender) Drain(ctx context.Context, limit int) (DrainResult, error) {
	var res DrainResult
	if s.Notify == nil {
		return res, ErrNotifyUnavailable
	}
	db := s.DB(ctx, false).WithContext(ctx)
	token := xid.New().String()
	var rows []NoticeRecord
	if err := outbox.Claim(db, token, deliverLease, limit, &rows); err != nil {
		return res, fmt.Errorf("postreview: %w", err)
	}
	res.Claimed = len(rows)
	// Read once per drain, and only when a hold needs addressing.
	var moderators []string
	resolved := false
	for _, row := range rows {
		if err := ctx.Err(); err != nil {
			return res, err
		}
		if err := outbox.Renew(db, row.ID, token, deliverLease); err != nil {
			continue // another drain reclaimed it
		}
		log := util.Log(ctx).WithField("notice_id", row.ID).WithField("kind", row.Kind).WithField("job_id", row.JobID)
		if row.Kind == KindHeld && row.ContactID == "" {
			if !resolved {
				moderators, resolved = s.moderators(ctx), true
			}
			n, err := fanOut(ctx, db, row, token, moderators)
			if err != nil {
				log.WithError(err).Warn("postreview: hold not addressed to the moderators")
			}
			res.FannedOut += n
			continue
		}
		msg, ok := Message(row, s.SiteURL)
		if ok {
			if err := notify.Send(ctx, s.Notify, msg); err != nil {
				log.WithError(err).Warn("postreview: send failed; will retry")
				if mErr := outbox.MarkFailed(db, row.ID, token, leasedoutbox.Backoff(retryBase, retryCap, row.Attempts), nil); mErr != nil {
					log.WithError(mErr).Warn("postreview: mark failed")
				}
				continue
			}
		} else {
			log.Warn("postreview: notice has nothing to deliver; settled")
		}
		if err := outbox.MarkSent(db, row.ID, token, nil); err != nil {
			log.WithError(err).Warn("postreview: mark sent failed")
			continue
		}
		if ok {
			res.Sent++
		}
	}
	return res, nil
}

// fanOut turns the hold parent (held by token) into one notice per
// moderator and marks it sent, in one transaction; a repeat creates nothing
// more (ModeratorDedupeKey). With no moderators it defers parent and
// creates nothing.
func fanOut(ctx context.Context, db *gorm.DB, parent NoticeRecord, token string, moderators []string) (int, error) {
	if len(moderators) == 0 {
		util.Log(ctx).WithField("notice_id", parent.ID).WithField("job_id", parent.JobID).
			Warn("postreview: no alert contacts and POST_REVIEW_MODERATOR_CONTACT_IDS unset; a held post waits with no moderator told")
		wait := min(max(time.Since(parent.CreatedAt)/4, retryBase), awaitModeratorsCap)
		if err := outbox.Defer(db, parent.ID, token, wait); err != nil {
			return 0, fmt.Errorf("defer: %w", err)
		}
		return 0, nil
	}
	created := 0
	err := db.Transaction(func(tx *gorm.DB) error {
		children := make([]NoticeRecord, 0, len(moderators))
		for _, c := range moderators {
			children = append(children, NoticeRecord{
				ID: xid.New().String(), Kind: parent.Kind, JobID: parent.JobID,
				DedupeKey: ModeratorDedupeKey(parent.DedupeKey, c), ContactID: c,
				Title: parent.Title, Slug: parent.Slug, Reason: parent.Reason, Status: leasedoutbox.Pending,
			})
		}
		ins := tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "dedupe_key"}}, DoNothing: true}).Create(&children)
		if ins.Error != nil {
			return fmt.Errorf("create moderator notices: %w", ins.Error)
		}
		created = int(ins.RowsAffected)
		return outbox.MarkSent(tx, parent.ID, token, nil)
	})
	if err != nil {
		return 0, err
	}
	return created, nil
}

// Sweep deletes sent notices settled more than 30 days ago and failed ones
// more than 180 days ago, a bounded batch at a time.
func (s *Sender) Sweep(ctx context.Context) error {
	db := s.DB(ctx, false).WithContext(ctx)
	now := time.Now()
	for _, kept := range []struct {
		status string
		age    time.Duration
	}{{leasedoutbox.Sent, sentKept}, {leasedoutbox.Failed, failedKept}} {
		for range sweepBatches {
			var ids []string
			if err := db.Unscoped().Model(&NoticeRecord{}).
				Where("status = ? AND modified_at < ?", kept.status, now.Add(-kept.age)).
				Order("modified_at").Limit(sweepBatch).Pluck("id", &ids).Error; err != nil {
				return fmt.Errorf("postreview: retention sweep: %w", err)
			}
			if len(ids) == 0 {
				break
			}
			if err := db.Unscoped().Where("id IN ?", ids).Delete(&NoticeRecord{}).Error; err != nil {
				return fmt.Errorf("postreview: retention sweep: %w", err)
			}
			if len(ids) < sweepBatch {
				break
			}
		}
	}
	return nil
}

// Stats is the review notice outbox as the gauges report it.
type Stats struct {
	// Pending is notices not yet delivered (waiting or being sent),
	// including holds waiting for a moderator list.
	Pending int64
	// Failed is notices that used up their attempts (kept 180 days).
	Failed int64
	// OldestPending is when the oldest pending notice was queued (zero when
	// none is).
	OldestPending time.Time
}

// ReadStats reads the outbox counts.
func ReadStats(ctx context.Context, db *gorm.DB) (Stats, error) {
	var row struct {
		Pending int64
		Failed  int64
		Oldest  *time.Time
	}
	open := []string{leasedoutbox.Pending, leasedoutbox.Sending}
	if err := db.WithContext(ctx).Model(&NoticeRecord{}).
		Select(`count(*) FILTER (WHERE status IN ?) AS pending, count(*) FILTER (WHERE status = ?) AS failed,
			min(created_at) FILTER (WHERE status IN ?) AS oldest`, open, leasedoutbox.Failed, open).
		Where("status IN ?", append(open, leasedoutbox.Failed)).Scan(&row).Error; err != nil {
		return Stats{}, fmt.Errorf("postreview: notice stats: %w", err)
	}
	st := Stats{Pending: row.Pending, Failed: row.Failed}
	if row.Oldest != nil {
		st.OldestPending = row.Oldest.UTC()
	}
	return st, nil
}

// drainBatch and drainBatches bound one drain request.
const (
	drainBatch   = 50
	drainBatches = 20
)

// DrainHandler serves POST /_admin/posts/review-notices/drain (Trustage,
// definitions/trustage/posts-review-notices.json): one synchronous pass
// that sends the due notices and drops settled ones past retention. It
// answers 503 when no notification client is configured, so the run is
// recorded as failed rather than as a pass that sent nothing.
func DrainHandler(s *Sender) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		log := util.Log(ctx)
		total := 0
		for range drainBatches {
			res, err := s.Drain(ctx, drainBatch)
			total += res.Sent
			if errors.Is(err, ErrNotifyUnavailable) {
				log.Error("postreview: NOTIFICATION_SERVICE_URI unset; review notices stay queued")
				http.Error(w, "notification not configured", http.StatusServiceUnavailable)
				return
			}
			if err != nil {
				log.WithError(err).Error("postreview: drain failed")
				http.Error(w, "drain failed", http.StatusInternalServerError)
				return
			}
			// More may be due: a full batch, or moderator notices just
			// created from holds.
			if res.Claimed < drainBatch && res.FannedOut == 0 {
				break
			}
		}
		if err := s.Sweep(ctx); err != nil {
			log.WithError(err).Warn("postreview: retention sweep failed")
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"sent": total})
	})
}
