package whatsappbot

import (
	"context"
	"fmt"
	"strings"

	notificationv1 "buf.build/gen/go/antinvestor/notification/protocolbuffers/go/notification/v1"
	"github.com/pitabwire/util"
	"google.golang.org/protobuf/proto"
)

// Payload keys service-notification's WhatsApp integration sets on an
// inbound message.
const (
	payloadReply       = "reply_payload"
	payloadMessageType = "message_type"
)

// Handler consumes the WhatsApp rx route's queue: each message is a
// binary notificationv1.Notification from service-notification.
//
// A message that cannot be answered (undecodable, outbound, another
// channel or partition, no sender contact) is logged and acknowledged; a
// failure to store or reply is returned so the queue redelivers it.
type Handler struct {
	Processor *Processor
	// Partition, when set, is the Stawi CV partition; messages tagged with
	// another one are dropped.
	Partition string
}

// Handle implements frame's queue.SubscribeWorker.
func (h Handler) Handle(ctx context.Context, metadata map[string]string, payload []byte) error {
	for k, v := range metadata {
		if strings.EqualFold(k, PartitionHeader) && h.Partition != "" && v != "" && v != h.Partition {
			util.Log(ctx).WithField("partition_id", v).Warn("whatsappbot: message from another partition dropped")
			return nil
		}
	}
	var n notificationv1.Notification
	if err := proto.Unmarshal(payload, &n); err != nil {
		util.Log(ctx).WithError(err).Error("whatsappbot: undecodable message dropped")
		return nil
	}
	log := util.Log(ctx).WithField("message_id", n.GetId())
	switch {
	case n.GetOutBound():
		log.Debug("whatsappbot: outbound notification on the inbound queue ignored")
		return nil
	case !strings.EqualFold(n.GetType(), ChannelWhatsApp):
		log.WithField("channel", n.GetType()).Debug("whatsappbot: non-WhatsApp message ignored")
		return nil
	case n.GetSource().GetContactId() == "":
		log.Warn("whatsappbot: message without a sender contact dropped")
		return nil
	case n.GetId() == "":
		log.Warn("whatsappbot: message without an id dropped")
		return nil
	}
	in := inputOf(&n)
	sender := Sender{ContactID: n.GetSource().GetContactId(), ProfileID: n.GetSource().GetProfileId()}
	if _, err := h.Processor.Process(ctx, sender, in); err != nil {
		return fmt.Errorf("whatsappbot: message %s: %w", n.GetId(), err)
	}
	return nil
}

func inputOf(n *notificationv1.Notification) Input {
	vars := n.GetPayload().AsMap()
	str := func(k string) string {
		v, _ := vars[k].(string)
		return v
	}
	in := Input{MessageID: n.GetId(), Text: n.GetData(), ReplyID: str(payloadReply)}
	switch str(payloadMessageType) {
	case "", "text", "interactive", "button":
	default:
		in.Media = strings.TrimSpace(in.Text) == ""
	}
	return in
}
