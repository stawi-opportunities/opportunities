package notify

import (
	"context"
	"errors"
	"fmt"
	"slices"

	commonv1 "buf.build/gen/go/antinvestor/common/protocolbuffers/go/common/v1"
	"buf.build/gen/go/antinvestor/notification/connectrpc/go/v2/notification/v1/notificationv1connect"
	notificationv1 "buf.build/gen/go/antinvestor/notification/protocolbuffers/go/notification/v1"
	profilev1 "buf.build/gen/go/antinvestor/profile/protocolbuffers/go/profile/v1"
	"connectrpc.com/connect/v2"
	"github.com/pitabwire/util"
	"google.golang.org/protobuf/proto"
)

// Delivery channels (service-notification route types / Notification.Type).
const (
	ChannelWhatsApp = "whatsapp"
	ChannelSMS      = "sms"
	ChannelEmail    = "email"
)

// ErrNoAllowedChannel means no channel the seeker allows can take the
// message: they turned the phone channels off and have no reachable email,
// or the message only exists for a phone. Nothing was sent, by their choice.
var ErrNoAllowedChannel = errors.New("notify: no channel the recipient allows can take this message")

// ChannelPrefs is a seeker's choice of channels for messages on their phone.
type ChannelPrefs struct {
	// Found is false when the profile is not a seeker (nothing to apply).
	Found bool
	// Chosen is true once the seeker set the phone channels in Settings;
	// until then WhatsApp is the onboarding opt-in and SMS is unset.
	Chosen   bool
	WhatsApp bool
	SMS      bool
}

// ChannelPrefsFunc returns the channel choice of the seeker with profileID.
type ChannelPrefsFunc func(ctx context.Context, profileID string) (ChannelPrefs, error)

// ProfileGetter reads a platform profile with its attached contacts.
type ProfileGetter interface {
	GetById(context.Context, *profilev1.GetByIdRequest) (*profilev1.GetByIdResponse, error)
}

// RouteDecision is how a profile-addressed message is sent.
type RouteDecision struct {
	// Type is the channel asked of service-notification; empty keeps its
	// default routing (the profile's contacts in order: a phone gets
	// WhatsApp, then SMS; an email address gets email).
	Type string
	// Pin sends to the profile's email contact only: service-notification
	// ignores a Type the profile has no contact for and falls back to its
	// default order, which would reach a phone channel the seeker turned off.
	Pin bool
	// Skip means no channel the seeker allows has text for the message.
	Skip bool
}

// DecideRoute picks the channel for a seeker's message. templateChannels
// are the channels the template has text for (nil: unknown, any channel).
//
//   - Never chose: WhatsApp first when they opted in at onboarding,
//     otherwise service-notification's default routing, so a seeker who
//     only gave a phone number still gets messages there.
//   - Chose: WhatsApp if on, else SMS if on, else email. A seeker who
//     turned a phone channel off and is sent email is pinned to their email
//     contact, so the message never reaches the phone instead.
func DecideRoute(p ChannelPrefs, templateChannels []string) RouteDecision {
	if !p.Found {
		return RouteDecision{}
	}
	has := func(ch string) bool { return templateChannels == nil || slices.Contains(templateChannels, ch) }
	if !p.Chosen {
		if p.WhatsApp && has(ChannelWhatsApp) {
			return RouteDecision{Type: ChannelWhatsApp}
		}
		return RouteDecision{}
	}
	switch {
	case p.WhatsApp && has(ChannelWhatsApp):
		return RouteDecision{Type: ChannelWhatsApp}
	case p.SMS && has(ChannelSMS):
		return RouteDecision{Type: ChannelSMS}
	case has(ChannelEmail):
		return RouteDecision{Type: ChannelEmail, Pin: !p.WhatsApp || !p.SMS}
	default:
		return RouteDecision{Skip: true}
	}
}

// TemplateChannels returns which channels each template in defs has text
// for, in preference order (WhatsApp, SMS, email): empty when it has none,
// nil for a template not in defs (unknown: any channel).
func TemplateChannels(defs []Definition) func(template string) []string {
	byName := make(map[string][]string, len(defs))
	for _, d := range defs {
		chs := []string{}
		if d.Data[ChannelWhatsApp] != "" {
			chs = append(chs, ChannelWhatsApp)
		}
		if d.Data[ChannelSMS] != "" {
			chs = append(chs, ChannelSMS)
		}
		if d.Data["html"] != "" || d.Data["text"] != "" {
			chs = append(chs, ChannelEmail)
		}
		byName[d.Name] = chs
	}
	return func(template string) []string { return byName[template] }
}

// WithMessageChannels wraps cli so a message addressed only to a profile
// (no channel, contact, address or route named) follows the seeker's
// channel choice (DecideRoute). Messages that name where they go (WhatsApp
// replies, ATS messages) pass through untouched.
//
// A failed preference or profile lookup fails the send (the caller's retry
// applies, as for a notification outage): a message is never sent to a
// channel the seeker may have turned off. When every message in the request
// is skipped by the seeker's choice, Send returns ErrNoAllowedChannel.
func WithMessageChannels(cli notificationv1connect.NotificationServiceClient, prefs ChannelPrefsFunc,
	profiles ProfileGetter, templateChannels func(string) []string) notificationv1connect.NotificationServiceClient {
	return &channelClient{NotificationServiceClient: cli, prefs: prefs, profiles: profiles, templateChannels: templateChannels}
}

type channelClient struct {
	notificationv1connect.NotificationServiceClient
	prefs            ChannelPrefsFunc
	profiles         ProfileGetter
	templateChannels func(string) []string
}

func (c *channelClient) Send(ctx context.Context, req *notificationv1.SendRequest) (notificationv1connect.NotificationServiceSendClientStream, error) {
	out := make([]*notificationv1.Notification, 0, len(req.GetData()))
	for _, n := range req.GetData() {
		routed, err := c.route(ctx, n)
		if err != nil {
			return notificationv1connect.NotificationServiceSendClientStream{}, err
		}
		if routed != nil {
			out = append(out, routed)
		}
	}
	if len(out) == 0 && len(req.GetData()) > 0 {
		return notificationv1connect.NotificationServiceSendClientStream{}, ErrNoAllowedChannel
	}
	next := proto.CloneOf(req)
	next.Data = out
	return c.NotificationServiceClient.Send(ctx, next)
}

// route returns n as it should be sent, or nil to skip it.
func (c *channelClient) route(ctx context.Context, n *notificationv1.Notification) (*notificationv1.Notification, error) {
	rc := n.GetRecipient()
	if rc.GetProfileId() == "" || rc.GetContactId() != "" || rc.GetDetail() != "" ||
		n.GetType() != "" || n.GetRouteId() != "" || c.prefs == nil {
		return n, nil
	}
	profileID := rc.GetProfileId()
	log := util.Log(ctx).WithField("profile_id", profileID).WithField("template", n.GetTemplate())

	p, err := c.prefs(ctx, profileID)
	if err != nil {
		return nil, fmt.Errorf("notify: message channel choice for %s: %w", profileID, err)
	}
	var channels []string
	if c.templateChannels != nil {
		channels = c.templateChannels(n.GetTemplate())
	}
	d := DecideRoute(p, channels)
	if d.Skip {
		log.Info("notify: not sent: the seeker turned off every channel this message has text for")
		return nil, nil
	}
	if d.Type == "" {
		return n, nil
	}
	routed := proto.CloneOf(n)
	routed.Type = d.Type
	if !d.Pin {
		return routed, nil
	}
	contactID, err := c.emailContact(ctx, profileID)
	if err != nil {
		return nil, err
	}
	if contactID == "" {
		log.Info("notify: not sent: the seeker turned off phone messages and has no reachable email")
		return nil, nil
	}
	routed.Recipient = proto.CloneOf(rc)
	routed.Recipient.ContactId = contactID
	return routed, nil
}

// emailContact is the profile's reachable email contact (verified first),
// as service-notification orders contacts; "" when there is none.
func (c *channelClient) emailContact(ctx context.Context, profileID string) (string, error) {
	if c.profiles == nil {
		util.Log(ctx).WithField("profile_id", profileID).
			Warn("notify: no profile service client; cannot find the email of a seeker who turned phone messages off")
		return "", nil
	}
	resp, err := c.profiles.GetById(ctx, &profilev1.GetByIdRequest{Id: profileID})
	if err != nil {
		if connect.CodeOf(err) == connect.CodeNotFound {
			return "", nil
		}
		return "", fmt.Errorf("notify: contacts of %s: %w", profileID, err)
	}
	var unverified string
	for _, ct := range resp.GetData().GetContacts() {
		if ct.GetId() == "" || ct.GetType() != profilev1.ContactType_EMAIL ||
			ct.GetCommunicationLevel() == profilev1.CommunicationLevel_NO_CONTACT ||
			ct.GetState() == commonv1.STATE_INACTIVE || ct.GetState() == commonv1.STATE_DELETED {
			continue
		}
		if ct.GetVerified() {
			return ct.GetId(), nil
		}
		if unverified == "" {
			unverified = ct.GetId()
		}
	}
	return unverified, nil
}
