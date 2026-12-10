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

// PhoneChannels says which phone channels service-notification can deliver
// on for this deployment (a live WhatsApp route, an SMS provider). A channel
// that is not live is never chosen: its messages go to email instead.
type PhoneChannels struct {
	WhatsApp bool
	SMS      bool
}

// Any reports whether a phone can be reached at all.
func (l PhoneChannels) Any() bool { return l.WhatsApp || l.SMS }

// DecideRoute picks the channel for a seeker's message. live is which phone
// channels can deliver; templateChannels are the channels the template has
// text for (nil: unknown, any channel).
//
//   - No live phone channel: email, pinned to the email contact, for every
//     profile (seeker or not), since service-notification's default routing
//     would pick a phone contact first and the message would go nowhere.
//   - Never chose (or not a seeker): WhatsApp first when they opted in at
//     onboarding and it is live, otherwise service-notification's default
//     routing, so a seeker who only gave a phone number still gets messages
//     there. With only one phone channel live, that channel is named (the
//     default order would try the other one).
//   - Chose: WhatsApp if on and live, else SMS if on and live, else email.
//     A seeker sent email while a phone channel is off or not live is
//     pinned to their email contact, so the message never reaches the
//     phone instead.
func DecideRoute(p ChannelPrefs, live PhoneChannels, templateChannels []string) RouteDecision {
	has := func(ch string) bool { return templateChannels == nil || slices.Contains(templateChannels, ch) }
	if !live.Any() {
		if has(ChannelEmail) {
			return RouteDecision{Type: ChannelEmail, Pin: true}
		}
		return RouteDecision{Skip: true}
	}
	whatsApp := p.WhatsApp && live.WhatsApp
	sms := p.SMS && live.SMS
	if !p.Found || !p.Chosen {
		if p.Found && whatsApp && has(ChannelWhatsApp) {
			return RouteDecision{Type: ChannelWhatsApp}
		}
		if live.WhatsApp && live.SMS {
			return RouteDecision{}
		}
		// Only one phone channel is live: service-notification's default
		// order (WhatsApp, then SMS) would reach for the other one, so name
		// the live one, or email when the template has no text for it.
		only := ChannelWhatsApp
		if live.SMS {
			only = ChannelSMS
		}
		if has(only) {
			return RouteDecision{Type: only}
		}
		if has(ChannelEmail) {
			return RouteDecision{Type: ChannelEmail, Pin: true}
		}
		return RouteDecision{Skip: true}
	}
	switch {
	case whatsApp && has(ChannelWhatsApp):
		return RouteDecision{Type: ChannelWhatsApp}
	case sms && has(ChannelSMS):
		return RouteDecision{Type: ChannelSMS}
	case has(ChannelEmail):
		return RouteDecision{Type: ChannelEmail, Pin: !whatsApp || !sms}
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
// channel choice and the live phone channels (DecideRoute). Messages that name where they go (WhatsApp
// replies, intake replies) pass through untouched.
//
// A failed preference or profile lookup fails the send (the caller's retry
// applies, as for a notification outage): a message is never sent to a
// channel the seeker may have turned off. When every message in the request
// is skipped by the seeker's choice, Send returns ErrNoAllowedChannel.
func WithMessageChannels(cli notificationv1connect.NotificationServiceClient, live PhoneChannels, prefs ChannelPrefsFunc,
	profiles ProfileGetter, templateChannels func(string) []string) notificationv1connect.NotificationServiceClient {
	return &channelClient{NotificationServiceClient: cli, live: live, prefs: prefs, profiles: profiles, templateChannels: templateChannels}
}

type channelClient struct {
	notificationv1connect.NotificationServiceClient
	live             PhoneChannels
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
		n.GetType() != "" || n.GetRouteId() != "" {
		return n, nil
	}
	if c.prefs == nil && c.live.WhatsApp && c.live.SMS {
		return n, nil
	}
	profileID := rc.GetProfileId()
	log := util.Log(ctx).WithField("profile_id", profileID).WithField("template", n.GetTemplate())

	var p ChannelPrefs
	if c.prefs != nil && c.live.Any() {
		var err error
		if p, err = c.prefs(ctx, profileID); err != nil {
			return nil, fmt.Errorf("notify: message channel choice for %s: %w", profileID, err)
		}
	}
	var channels []string
	if c.templateChannels != nil {
		channels = c.templateChannels(n.GetTemplate())
	}
	d := DecideRoute(p, c.live, channels)
	if d.Skip {
		log.Info("notify: not sent: no channel this message has text for is allowed and live")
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
	if c.profiles == nil {
		// No profile client to find the email contact with: name email and
		// let service-notification pick the profile's email contact.
		log.Debug("notify: no profile service client; email not pinned to a contact")
		return routed, nil
	}
	contactID, err := c.emailContact(ctx, profileID)
	if err != nil {
		return nil, err
	}
	if contactID == "" {
		log.Info("notify: not sent: no live phone channel the recipient allows and no reachable email")
		return nil, nil
	}
	routed.Recipient = proto.CloneOf(rc)
	routed.Recipient.ContactId = contactID
	return routed, nil
}

// emailContact is the profile's reachable email contact (verified first),
// as service-notification orders contacts; "" when there is none.
func (c *channelClient) emailContact(ctx context.Context, profileID string) (string, error) {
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
