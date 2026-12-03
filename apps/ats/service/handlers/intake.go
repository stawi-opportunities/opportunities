package handlers

import (
	"context"
	"errors"
	"fmt"
	"strings"

	notificationv1 "buf.build/gen/go/antinvestor/notification/protocolbuffers/go/notification/v1"
	"github.com/pitabwire/util"
	"google.golang.org/protobuf/proto"

	"github.com/stawi-opportunities/opportunities/apps/ats/service/business"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/models"
)

// IntakeQueue is the subscriber name of inbound job-post messages.
const IntakeQueue = "ats.post.intake.inbound"

// IntakeHandler consumes the messages people send the Stawi CV WhatsApp or
// SMS number. service-notification receives them (it terminates Meta's
// webhook and the SMS gateway's) and publishes each to the queue of the rx
// route this service owns, as a binary notificationv1.Notification.
//
// A message that cannot be a post (outbound, no sender, rate limited) is
// logged and acknowledged; a storage failure is returned so the queue
// redelivers it (a redelivery makes no second draft or reply).
type IntakeHandler struct {
	Service *business.Service
	// Partition, when set, is the partition the Stawi CV number's route
	// belongs to (POSTS_INTAKE_PARTITION_ID). A message service-notification
	// tags with another partition (a shared or misrouted queue) is dropped.
	Partition string
}

// partitionHeader is how service-notification tags a routed message.
const partitionHeader = "x-partition_id"

func (h IntakeHandler) Handle(ctx context.Context, metadata map[string]string, payload []byte) error {
	for k, v := range metadata {
		if strings.EqualFold(k, partitionHeader) && h.Partition != "" && v != "" && v != h.Partition {
			util.Log(ctx).WithField("partition_id", v).Warn("ats: inbound message from another partition dropped")
			return nil
		}
	}
	var n notificationv1.Notification
	if err := proto.Unmarshal(payload, &n); err != nil {
		util.Log(ctx).WithError(err).Error("ats: undecodable inbound message dropped")
		return nil
	}
	log := util.Log(ctx).WithField("message_id", n.GetId()).WithField("channel", n.GetType())
	if n.GetOutBound() {
		log.Debug("ats: outbound notification on the intake queue ignored")
		return nil
	}
	err := h.Service.HandleInbound(ctx, business.InboundMessage{
		ID: n.GetId(), From: n.GetSource().GetDetail(), ContactID: n.GetSource().GetContactId(), Channel: n.GetType(), Text: n.GetData(),
	})
	switch {
	case err == nil:
		return nil
	case errors.Is(err, models.ErrUnavailable):
		// A configuration fault (no posting partition): redelivery cannot
		// fix it.
		log.WithError(err).Error("ats: inbound message dropped: post intake misconfigured")
		return nil
	case errors.Is(err, models.ErrInvalid), errors.Is(err, models.ErrRateLimited), errors.Is(err, models.ErrPrecondition):
		// The sender's number is logged by service-notification already;
		// never the message text here (it may hold personal details).
		log.WithError(err).Info("ats: inbound message not taken as a post")
		return nil
	default:
		return fmt.Errorf("ats: inbound message: %w", err)
	}
}
