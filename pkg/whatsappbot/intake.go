package whatsappbot

import (
	"context"
	"errors"
	"fmt"
	"strings"

	commonv1 "buf.build/gen/go/antinvestor/common/protocolbuffers/go/common/v1"
	notificationv1 "buf.build/gen/go/antinvestor/notification/protocolbuffers/go/notification/v1"
	"google.golang.org/protobuf/proto"
)

// PartitionHeader is how service-notification tags a routed message with
// its partition; the ATS post intake checks it.
const PartitionHeader = "x-partition_id"

// Publisher publishes one message to the ATS post intake queue.
type Publisher func(ctx context.Context, payload []byte, headers map[string]string) error

// QueueIntake hands a finished draft to the ATS post intake. The draft is
// written as the labelled message the intake reads (pkg/postintake), from
// the sender's contact, so the intake runs exactly as for a message typed
// in that form: it stores the draft and replies on WhatsApp with the
// one-time link to confirm the post on the site, signed in with this
// number. Nothing is published to the board from here.
type QueueIntake struct {
	Publish Publisher
	// Partition is the Stawi CV partition (the intake drops others).
	Partition string
}

// Labels in the language the poster used (postintake reads both).
var postLabels = map[string][5]string{
	LangEN: {"JOB", "TOWN", "PAY", "START", "DETAILS"},
	LangSW: {"KAZI", "MJI", "MSHAHARA", "KUANZA", "MAELEZO"},
}

// LabelledText is the draft as the intake's labelled message.
func LabelledText(lang string, d PostDraft) string {
	labels, ok := postLabels[lang]
	if !ok {
		labels = postLabels[LangEN]
	}
	var b strings.Builder
	line := func(label, value string) {
		if v := strings.TrimSpace(value); v != "" {
			fmt.Fprintf(&b, "%s: %s\n", label, strings.ReplaceAll(v, "\n", " "))
		}
	}
	line(labels[0], d.Job)
	line(labels[1], d.Town)
	line(labels[2], d.Pay)
	line(labels[3], d.Start)
	// Details last: the intake reads a details line to the end.
	if v := strings.TrimSpace(d.Details); v != "" {
		fmt.Fprintf(&b, "%s: %s\n", labels[4], v)
	}
	return strings.TrimSpace(b.String())
}

// Submit implements PostIntake. messageID is the confirming message: a
// redelivery publishes the same id and the intake makes one draft.
func (q QueueIntake) Submit(ctx context.Context, messageID string, s Sender, lang string, d PostDraft) error {
	if q.Publish == nil {
		return errors.New("whatsappbot: post intake queue not configured")
	}
	if s.ContactID == "" {
		return errors.New("whatsappbot: post intake needs the sender's contact")
	}
	n := &notificationv1.Notification{
		Id:       DerivedID(messageID, "post", 0),
		ParentId: messageID,
		Source:   &commonv1.ContactLink{ContactId: s.ContactID, ProfileId: s.ProfileID},
		Type:     ChannelWhatsApp,
		Language: lang,
		Data:     LabelledText(lang, d),
	}
	raw, err := proto.Marshal(n)
	if err != nil {
		return fmt.Errorf("whatsappbot: encode post draft: %w", err)
	}
	headers := map[string]string{}
	if q.Partition != "" {
		headers[PartitionHeader] = q.Partition
	}
	if err := q.Publish(ctx, raw, headers); err != nil {
		return fmt.Errorf("whatsappbot: publish post draft: %w", err)
	}
	return nil
}
