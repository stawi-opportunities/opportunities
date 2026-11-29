package business

import (
	"context"
	"encoding/json"
	"time"

	"buf.build/gen/go/antinvestor/notification/connectrpc/go/v2/notification/v1/notificationv1connect"
	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/apps/ats/service/models"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/repository"
	"github.com/stawi-opportunities/opportunities/pkg/leasedoutbox"
	"github.com/stawi-opportunities/opportunities/pkg/notify"
)

// OutboxWorker drains pending notification intents to service-notification.
type OutboxWorker struct {
	Outbox   repository.OutboxRepository
	Notify   notificationv1connect.NotificationServiceClient
	Template string
	// Interval between drain cycles.
	Interval time.Duration
	// Batch size per cycle.
	Batch int
	// Lease is how long a claimed row is held; zero uses OutboxLease.
	Lease time.Duration
	// RetryBase is the first retry delay after a failed delivery; it
	// doubles per attempt up to outboxRetryCap. Zero uses outboxRetryBase.
	RetryBase time.Duration
}

const (
	outboxBatch     = 10
	outboxRetryBase = 15 * time.Second
	outboxRetryCap  = 30 * time.Minute
)

// Run loops until ctx is cancelled. Safe to start once per process.
func (w *OutboxWorker) Run(ctx context.Context) {
	if w.Outbox == nil {
		return
	}
	interval := w.Interval
	if interval <= 0 {
		interval = 15 * time.Second
	}
	batch := w.Batch
	if batch <= 0 {
		batch = outboxBatch
	}
	// The outbox holds every tenant's rows; the drain runs without claims.
	ctx = repository.SystemScope(ctx, "notification outbox drain")
	log := util.Log(ctx)
	log.Info("ats: outbox worker started")
	t := time.NewTicker(interval)
	defer t.Stop()
	// Drain once immediately so book→email is fast without waiting a full tick.
	w.drain(ctx, batch)
	for {
		select {
		case <-ctx.Done():
			log.Info("ats: outbox worker stopped")
			return
		case <-t.C:
			w.drain(ctx, batch)
		}
	}
}

func (w *OutboxWorker) drain(ctx context.Context, batch int) {
	lease := w.Lease
	if lease <= 0 {
		lease = OutboxLease
	}
	rows, err := w.Outbox.Claim(ctx, batch, lease)
	if err != nil {
		util.Log(ctx).WithError(err).Warn("ats: outbox claim")
		return
	}
	for _, msg := range rows {
		log := util.Log(ctx).WithField("outbox_id", msg.ID).WithField("attempts", msg.Attempts)
		// The claim covers the batch, delivery is per row: renew this row's
		// lease right before sending it. If it lapsed and another drain
		// reclaimed the row, that drain sends it, not this one.
		if err := w.Outbox.Renew(ctx, msg.ID, msg.ClaimToken, lease); err != nil {
			log.WithError(err).Debug("ats: outbox row reclaimed by another sender; skipped")
			continue
		}
		if err := w.deliver(ctx, msg); err != nil {
			log.WithError(err).Warn("ats: outbox deliver failed")
			retry := retryDelay(w.RetryBase, msg.Attempts)
			if markErr := w.Outbox.MarkFailed(ctx, msg.ID, msg.ClaimToken, retry); markErr != nil {
				log.WithError(markErr).Warn("ats: outbox mark failed")
			}
			continue
		}
		if err := w.Outbox.MarkSent(ctx, msg.ID, msg.ClaimToken); err != nil {
			log.WithError(err).Warn("ats: outbox mark sent")
		}
	}
}

// retryDelay is the backoff before the next attempt of a failed delivery.
func retryDelay(base time.Duration, attempts int) time.Duration {
	if base <= 0 {
		base = outboxRetryBase
	}
	return leasedoutbox.Backoff(base, outboxRetryCap, attempts)
}

func (w *OutboxWorker) deliver(ctx context.Context, msg *models.OutboxMessage) error {
	if msg == nil {
		return nil
	}
	if w.Notify == nil {
		// No client configured: leave pending so a future deploy can drain.
		// Returning nil would mark sent and drop the intent.
		return errNotifyUnavailable
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(msg.PayloadJSON), &payload); err != nil {
		return err
	}
	msgOut := interviewMessage(w.Template, msg.ID, payload)
	if msgOut.ProfileID == "" {
		// Nothing to deliver; treat as done.
		return nil
	}
	return notify.Send(ctx, w.Notify, msgOut)
}

type notifyUnavailableError struct{}

func (notifyUnavailableError) Error() string { return "ats: notification client not configured" }

var errNotifyUnavailable = notifyUnavailableError{}
