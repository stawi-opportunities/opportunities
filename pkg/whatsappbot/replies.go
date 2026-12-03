package whatsappbot

import (
	"context"
	"errors"
	"fmt"
	"io"

	commonv1 "buf.build/gen/go/antinvestor/common/protocolbuffers/go/common/v1"
	"buf.build/gen/go/antinvestor/notification/connectrpc/go/v2/notification/v1/notificationv1connect"
	notificationv1 "buf.build/gen/go/antinvestor/notification/protocolbuffers/go/notification/v1"
	"google.golang.org/protobuf/types/known/structpb"
)

// ChannelWhatsApp is service-notification's WhatsApp channel (route type).
const ChannelWhatsApp = "whatsapp"

// PayloadInteractive carries an interactive message (buttons or a list)
// for service-notification's WhatsApp integration.
const PayloadInteractive = "whatsapp_interactive"

// ReplySender sends the assistant's replies.
type ReplySender interface {
	// Send delivers replies to the sender of inbound (a notification id),
	// in order. Each reply's id is derived from inbound, so resending the
	// same replies stores nothing new.
	Send(ctx context.Context, to Sender, inbound, lang string, replies []Reply) error
}

// NotificationReplies sends replies through service-notification, to the
// sender's contact id, as replies (parent_id = the inbound message):
// service-notification lets a reply through to a contact that opted out
// (the STOP confirmation) only inside WhatsApp's 24-hour window.
type NotificationReplies struct {
	Client notificationv1connect.NotificationServiceClient
}

// Send implements ReplySender.
func (n NotificationReplies) Send(ctx context.Context, to Sender, inbound, lang string, replies []Reply) error {
	if n.Client == nil {
		return errors.New("whatsappbot: notification client not configured")
	}
	if to.ContactID == "" {
		return errors.New("whatsappbot: reply needs a contact id")
	}
	batch := make([]*notificationv1.Notification, 0, len(replies))
	for i, r := range replies {
		if r.Text == "" {
			continue
		}
		msg := &notificationv1.Notification{
			Id:          DerivedID(inbound, "reply", i),
			ParentId:    inbound,
			Recipient:   &commonv1.ContactLink{ContactId: to.ContactID, ProfileId: to.ProfileID},
			Type:        ChannelWhatsApp,
			Data:        r.Text,
			Language:    lang,
			OutBound:    true,
			AutoRelease: true,
			Priority:    notificationv1.PRIORITY_HIGH,
		}
		if r.Interactive != nil {
			payload, err := structpb.NewStruct(map[string]any{PayloadInteractive: r.Interactive})
			if err != nil {
				return fmt.Errorf("whatsappbot: interactive payload: %w", err)
			}
			msg.Payload = payload
		}
		batch = append(batch, msg)
	}
	if len(batch) == 0 {
		return nil
	}
	stream, err := n.Client.Send(ctx, &notificationv1.SendRequest{Data: batch})
	if err != nil {
		return fmt.Errorf("whatsappbot: send replies: %w", err)
	}
	defer func() { _ = stream.Close() }()
	for {
		if _, err := stream.Receive(); err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return fmt.Errorf("whatsappbot: send replies: %w", err)
		}
	}
}
