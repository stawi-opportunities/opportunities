// Package postreview tells people about the review of free job posts: a
// moderator when a post is held for review, so the queue at /admin/jobs
// ("Posts to review") never waits unseen, and the poster when a moderator
// releases or rejects it.
//
// Notices are rows of post_review_notices in the product database, written
// in the same transaction as the change they report (the catalog worker
// holding a post, the admin api releasing or rejecting it), so a notice
// exists exactly when its change committed. The
// matching service delivers them through service-notification
// (DrainHandler, fired by the Trustage workflow posts-review-notices); the
// row id is the notification id, so a retried send is a duplicate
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
	// DedupeKey makes an enqueue idempotent (HeldDedupeKey).
	DedupeKey string `gorm:"type:text;not null;uniqueIndex"`
	// ContactID is the moderator's profile-service contact (KindHeld).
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
	deliverLease  = 2 * time.Minute
	maxAttempts   = 10
	retryBase     = time.Minute
	retryCap      = 2 * time.Hour
	settledKept   = 30 * 24 * time.Hour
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

// HeldDedupeKey is the key of the notice to moderator contactID that job
// jobID became held at revision: one per hold and moderator, so a redelivered
// or retried hold queues nothing more.
func HeldDedupeKey(jobID string, revision int64, contactID string) string {
	return KindHeld + "|" + jobID + "|" + strconv.FormatInt(revision, 10) + "|" + contactID
}

// Held is a post that has just been held for review.
type Held struct {
	JobID    string
	Revision int64
	Slug     string
	Title    string
	Reason   string
}

// EnqueueHeld queues a notice of h to each moderator contact (on db, the
// caller's transaction). Queuing the same hold again is a no-op.
func EnqueueHeld(db *gorm.DB, h Held, moderators []string) error {
	moderators = ContactIDs(moderators)
	if len(moderators) == 0 {
		return nil
	}
	rows := make([]NoticeRecord, 0, len(moderators))
	for _, c := range moderators {
		rows = append(rows, NoticeRecord{
			ID: xid.New().String(), Kind: KindHeld, JobID: h.JobID, DedupeKey: HeldDedupeKey(h.JobID, h.Revision, c),
			ContactID: c, Title: h.Title, Slug: h.Slug, Reason: h.Reason, Status: leasedoutbox.Pending,
		})
	}
	if err := db.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "dedupe_key"}}, DoNothing: true}).
		Create(&rows).Error; err != nil {
		return fmt.Errorf("postreview: enqueue held notices for %s: %w", h.JobID, err)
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

// PublicReason is the part of a moderator's hidden reason a poster is
// shown: the text after "rejected:", nothing for an internal code
// (operator_removed).
func PublicReason(reason string) string {
	reason = strings.TrimSpace(reason)
	if rest, ok := strings.CutPrefix(reason, rejectedPfx); ok {
		return strings.TrimSpace(rest)
	}
	if strings.HasPrefix(reason, "operator_") {
		return ""
	}
	return reason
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
}

// Drain sends up to limit due notices and returns how many were sent.
// Concurrent drains (replicas, overlapping fires) never take the same row;
// a failed send is retried with backoff under the same notification id.
func (s *Sender) Drain(ctx context.Context, limit int) (int, error) {
	if s.Notify == nil {
		return 0, ErrNotifyUnavailable
	}
	db := s.DB(ctx, false).WithContext(ctx)
	token := xid.New().String()
	var rows []NoticeRecord
	if err := outbox.Claim(db, token, deliverLease, limit, &rows); err != nil {
		return 0, fmt.Errorf("postreview: %w", err)
	}
	sent := 0
	for _, row := range rows {
		if ctx.Err() != nil {
			return sent, ctx.Err()
		}
		if err := outbox.Renew(db, row.ID, token, deliverLease); err != nil {
			continue // another drain reclaimed it
		}
		log := util.Log(ctx).WithField("notice_id", row.ID).WithField("kind", row.Kind).WithField("job_id", row.JobID)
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
			sent++
		}
	}
	return sent, nil
}

// Sweep deletes notices settled (sent or failed) more than 30 days ago.
func (s *Sender) Sweep(ctx context.Context) error {
	if err := s.DB(ctx, false).WithContext(ctx).Unscoped().
		Where("status IN ? AND modified_at < ?", []string{leasedoutbox.Sent, leasedoutbox.Failed}, time.Now().Add(-settledKept)).
		Delete(&NoticeRecord{}).Error; err != nil {
		return fmt.Errorf("postreview: retention sweep: %w", err)
	}
	return nil
}

// drainBatch and drainBatches bound one drain request.
const (
	drainBatch   = 50
	drainBatches = 20
)

// DrainHandler serves POST /_admin/posts/review-notices/drain (Trustage,
// definitions/trustage/posts-review-notices.json): one synchronous pass
// that sends the due notices and drops settled ones past retention.
func DrainHandler(s *Sender) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		log := util.Log(ctx)
		body := map[string]any{}
		total := 0
		for range drainBatches {
			n, err := s.Drain(ctx, drainBatch)
			total += n
			if errors.Is(err, ErrNotifyUnavailable) {
				log.Warn("postreview: NOTIFICATION_SERVICE_URI unset; review notices stay queued")
				body["skipped"] = "notification not configured"
				break
			}
			if err != nil {
				log.WithError(err).Error("postreview: drain failed")
				http.Error(w, "drain failed", http.StatusInternalServerError)
				return
			}
			if n < drainBatch {
				break
			}
		}
		if err := s.Sweep(ctx); err != nil {
			log.WithError(err).Warn("postreview: retention sweep failed")
		}
		body["sent"] = total
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(body)
	})
}
