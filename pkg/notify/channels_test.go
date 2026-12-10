package notify_test

import (
	"context"
	"errors"
	"testing"

	commonv1 "buf.build/gen/go/antinvestor/common/protocolbuffers/go/common/v1"
	"buf.build/gen/go/antinvestor/notification/connectrpc/go/v2/notification/v1/notificationv1connect"
	notificationv1 "buf.build/gen/go/antinvestor/notification/protocolbuffers/go/notification/v1"
	profilev1 "buf.build/gen/go/antinvestor/profile/protocolbuffers/go/profile/v1"
	"connectrpc.com/connect/v2"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/notify"
)

var (
	allChannels   = []string{notify.ChannelWhatsApp, notify.ChannelSMS, notify.ChannelEmail}
	emailOnly     = []string{notify.ChannelEmail}
	emailWhatsApp = []string{notify.ChannelWhatsApp, notify.ChannelEmail}

	// livePhones: WhatsApp and SMS both deliver.
	livePhones = notify.PhoneChannels{WhatsApp: true, SMS: true}
)

func TestDecideRoute(t *testing.T) {
	cases := []struct {
		name     string
		prefs    notify.ChannelPrefs
		channels []string
		want     notify.RouteDecision
	}{
		{
			name:     "not a seeker: default routing",
			prefs:    notify.ChannelPrefs{},
			channels: allChannels,
			want:     notify.RouteDecision{},
		},
		{
			name:     "never chose, no onboarding opt-in: default routing",
			prefs:    notify.ChannelPrefs{Found: true},
			channels: allChannels,
			want:     notify.RouteDecision{},
		},
		{
			name:     "never chose, onboarding WhatsApp opt-in: WhatsApp first",
			prefs:    notify.ChannelPrefs{Found: true, WhatsApp: true},
			channels: allChannels,
			want:     notify.RouteDecision{Type: notify.ChannelWhatsApp},
		},
		{
			name:     "never chose, onboarding opt-in, email-only template: default routing",
			prefs:    notify.ChannelPrefs{Found: true, WhatsApp: true},
			channels: emailOnly,
			want:     notify.RouteDecision{},
		},
		{
			name:     "chose WhatsApp and SMS: WhatsApp",
			prefs:    notify.ChannelPrefs{Found: true, Chosen: true, WhatsApp: true, SMS: true},
			channels: allChannels,
			want:     notify.RouteDecision{Type: notify.ChannelWhatsApp},
		},
		{
			name:     "chose WhatsApp only: WhatsApp",
			prefs:    notify.ChannelPrefs{Found: true, Chosen: true, WhatsApp: true},
			channels: allChannels,
			want:     notify.RouteDecision{Type: notify.ChannelWhatsApp},
		},
		{
			name:     "chose SMS only: SMS",
			prefs:    notify.ChannelPrefs{Found: true, Chosen: true, SMS: true},
			channels: allChannels,
			want:     notify.RouteDecision{Type: notify.ChannelSMS},
		},
		{
			name:     "chose SMS only, template has no SMS text: email, pinned",
			prefs:    notify.ChannelPrefs{Found: true, Chosen: true, SMS: true},
			channels: emailWhatsApp,
			want:     notify.RouteDecision{Type: notify.ChannelEmail, Pin: true},
		},
		{
			name:     "turned both phone channels off: email, pinned",
			prefs:    notify.ChannelPrefs{Found: true, Chosen: true},
			channels: allChannels,
			want:     notify.RouteDecision{Type: notify.ChannelEmail, Pin: true},
		},
		{
			name:     "both phone channels on, email-only template: email, not pinned",
			prefs:    notify.ChannelPrefs{Found: true, Chosen: true, WhatsApp: true, SMS: true},
			channels: emailOnly,
			want:     notify.RouteDecision{Type: notify.ChannelEmail},
		},
		{
			name:     "both phone channels off, phone-only template: skip",
			prefs:    notify.ChannelPrefs{Found: true, Chosen: true},
			channels: []string{notify.ChannelWhatsApp, notify.ChannelSMS},
			want:     notify.RouteDecision{Skip: true},
		},
		{
			name:     "unknown template: any channel",
			prefs:    notify.ChannelPrefs{Found: true, Chosen: true, SMS: true},
			channels: nil,
			want:     notify.RouteDecision{Type: notify.ChannelSMS},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, notify.DecideRoute(tc.prefs, livePhones, tc.channels))
		})
	}
}

// recordingClient records the notifications the decorator passes on.
type recordingClient struct {
	notificationv1connect.NotificationServiceClient
	sent []*notificationv1.Notification
}

func (r *recordingClient) Send(_ context.Context, req *notificationv1.SendRequest) (notificationv1connect.NotificationServiceSendClientStream, error) {
	r.sent = append(r.sent, req.GetData()...)
	return notificationv1connect.NotificationServiceSendClientStream{}, nil
}

type fakeProfiles struct {
	contacts []*profilev1.ContactObject
	err      error
	calls    int
}

func (f *fakeProfiles) GetById(_ context.Context, req *profilev1.GetByIdRequest) (*profilev1.GetByIdResponse, error) {
	f.calls++
	if f.err != nil {
		return nil, f.err
	}
	return &profilev1.GetByIdResponse{Data: &profilev1.ProfileObject{Id: req.GetId(), Contacts: f.contacts}}, nil
}

func prefsOf(p notify.ChannelPrefs, err error) notify.ChannelPrefsFunc {
	return func(context.Context, string) (notify.ChannelPrefs, error) { return p, err }
}

func templatesOf(channels []string) func(string) []string {
	return func(string) []string { return channels }
}

func profileNotification() *notificationv1.Notification {
	return &notificationv1.Notification{
		Template:  notify.DefaultTemplateMatchesReady,
		Recipient: &commonv1.ContactLink{ProfileType: "Profile", ProfileId: "prof_1"},
	}
}

func send(t *testing.T, cli notificationv1connect.NotificationServiceClient, n *notificationv1.Notification) error {
	t.Helper()
	_, err := cli.Send(t.Context(), &notificationv1.SendRequest{Data: []*notificationv1.Notification{n}})
	return err
}

func TestMessageChannels_SetsChannelFromChoice(t *testing.T) {
	next := &recordingClient{}
	cli := notify.WithMessageChannels(next, livePhones,
		prefsOf(notify.ChannelPrefs{Found: true, Chosen: true, SMS: true}, nil),
		&fakeProfiles{}, templatesOf(allChannels))

	n := profileNotification()
	require.NoError(t, send(t, cli, n))

	require.Len(t, next.sent, 1)
	require.Equal(t, notify.ChannelSMS, next.sent[0].GetType())
	require.Empty(t, next.sent[0].GetRecipient().GetContactId())
	require.Empty(t, n.GetType(), "the caller's notification is not changed")
}

func TestMessageChannels_PinsEmailWhenPhoneTurnedOff(t *testing.T) {
	next := &recordingClient{}
	profiles := &fakeProfiles{contacts: []*profilev1.ContactObject{
		{Id: "c_phone", Type: profilev1.ContactType_MSISDN, Verified: true},
		{Id: "c_mail_off", Type: profilev1.ContactType_EMAIL, CommunicationLevel: profilev1.CommunicationLevel_NO_CONTACT},
		{Id: "c_mail_unverified", Type: profilev1.ContactType_EMAIL},
		{Id: "c_mail", Type: profilev1.ContactType_EMAIL, Verified: true},
	}}
	cli := notify.WithMessageChannels(next, livePhones,
		prefsOf(notify.ChannelPrefs{Found: true, Chosen: true}, nil), profiles, templatesOf(allChannels))

	require.NoError(t, send(t, cli, profileNotification()))

	require.Len(t, next.sent, 1)
	require.Equal(t, notify.ChannelEmail, next.sent[0].GetType())
	require.Equal(t, "c_mail", next.sent[0].GetRecipient().GetContactId(), "verified email first")
	require.Equal(t, "prof_1", next.sent[0].GetRecipient().GetProfileId())
}

func TestMessageChannels_SkipsWhenNoAllowedContact(t *testing.T) {
	cases := []struct {
		name     string
		profiles *fakeProfiles
		channels []string
	}{
		{
			name: "phone-only profile turned both phone channels off",
			profiles: &fakeProfiles{contacts: []*profilev1.ContactObject{
				{Id: "c_phone", Type: profilev1.ContactType_MSISDN, Verified: true},
			}},
			channels: allChannels,
		},
		{
			name: "email contact inactive",
			profiles: &fakeProfiles{contacts: []*profilev1.ContactObject{
				{Id: "c_mail", Type: profilev1.ContactType_EMAIL, State: commonv1.STATE_INACTIVE},
			}},
			channels: allChannels,
		},
		{
			name:     "profile not found",
			profiles: &fakeProfiles{err: connect.NewError(connect.CodeNotFound, "no profile")},
			channels: allChannels,
		},
		{
			name:     "template can only go to a phone",
			profiles: &fakeProfiles{},
			channels: []string{notify.ChannelWhatsApp},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			next := &recordingClient{}
			cli := notify.WithMessageChannels(next, livePhones,
				prefsOf(notify.ChannelPrefs{Found: true, Chosen: true}, nil), tc.profiles, templatesOf(tc.channels))

			err := send(t, cli, profileNotification())

			require.ErrorIs(t, err, notify.ErrNoAllowedChannel)
			require.Empty(t, next.sent, "nothing goes to a phone the seeker turned off")
		})
	}
}

func TestMessageChannels_FailsClosedOnLookupErrors(t *testing.T) {
	cases := []struct {
		name     string
		prefs    notify.ChannelPrefsFunc
		profiles *fakeProfiles
	}{
		{
			name:     "preference lookup fails",
			prefs:    prefsOf(notify.ChannelPrefs{}, errors.New("db down")),
			profiles: &fakeProfiles{},
		},
		{
			name:     "profile lookup unavailable while pinning email",
			prefs:    prefsOf(notify.ChannelPrefs{Found: true, Chosen: true}, nil),
			profiles: &fakeProfiles{err: connect.NewError(connect.CodeUnavailable, "down")},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			next := &recordingClient{}
			cli := notify.WithMessageChannels(next, livePhones, tc.prefs, tc.profiles, templatesOf(allChannels))

			err := send(t, cli, profileNotification())

			require.Error(t, err)
			require.NotErrorIs(t, err, notify.ErrNoAllowedChannel, "a lookup failure is retryable, not an opt-out")
			require.Empty(t, next.sent)
		})
	}
}

func TestMessageChannels_PassesAddressedMessagesThrough(t *testing.T) {
	cases := []struct {
		name string
		n    *notificationv1.Notification
	}{
		{name: "channel named (WhatsApp reply)", n: &notificationv1.Notification{
			Type: notify.ChannelWhatsApp, Recipient: &commonv1.ContactLink{ProfileId: "prof_1"}}},
		{name: "contact named", n: &notificationv1.Notification{
			Recipient: &commonv1.ContactLink{ProfileId: "prof_1", ContactId: "c_1"}}},
		{name: "address given", n: &notificationv1.Notification{
			Recipient: &commonv1.ContactLink{Detail: "+254700000000"}}},
		{name: "route named", n: &notificationv1.Notification{
			RouteId: "r_1", Recipient: &commonv1.ContactLink{ProfileId: "prof_1"}}},
		{name: "no recipient", n: &notificationv1.Notification{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			next := &recordingClient{}
			lookups := 0
			prefs := func(context.Context, string) (notify.ChannelPrefs, error) {
				lookups++
				return notify.ChannelPrefs{Found: true, Chosen: true}, nil
			}
			cli := notify.WithMessageChannels(next, livePhones, prefs, &fakeProfiles{}, templatesOf(allChannels))

			require.NoError(t, send(t, cli, tc.n))

			require.Len(t, next.sent, 1)
			require.Equal(t, tc.n.GetType(), next.sent[0].GetType())
			require.Equal(t, tc.n.GetRecipient().GetContactId(), next.sent[0].GetRecipient().GetContactId())
			require.Zero(t, lookups, "no preference lookup for an addressed message")
		})
	}
}

func TestMessageChannels_NoPreferenceStoreIsDefaultRouting(t *testing.T) {
	next := &recordingClient{}
	cli := notify.WithMessageChannels(next, livePhones,
		prefsOf(notify.ChannelPrefs{Found: false}, nil), &fakeProfiles{}, templatesOf(allChannels))

	require.NoError(t, send(t, cli, profileNotification()))

	require.Len(t, next.sent, 1)
	require.Empty(t, next.sent[0].GetType())
}

// notify.Send reports an opt-out (nothing the seeker allows can take the
// message) as done, not as a failure to retry.
func TestSend_OptedOutIsNotAnError(t *testing.T) {
	next := &recordingClient{}
	cli := notify.WithMessageChannels(next, livePhones,
		prefsOf(notify.ChannelPrefs{Found: true, Chosen: true}, nil), &fakeProfiles{}, templatesOf(allChannels))

	err := notify.Send(t.Context(), cli, notify.Message{Template: notify.DefaultTemplateMatchesReady, ProfileID: "prof_1"})

	require.NoError(t, err)
	require.Empty(t, next.sent)
}

// The catalog says which channels a template has text for.
func TestTemplateChannels(t *testing.T) {
	channels := notify.TemplateChannels(notify.Catalog(notify.Templates{}))

	require.Equal(t, []string{notify.ChannelWhatsApp, notify.ChannelSMS, notify.ChannelEmail},
		channels(notify.DefaultTemplateMatchesReady))
	require.Equal(t, []string{notify.ChannelEmail}, channels(notify.DefaultTemplatePassEnded))
	require.Nil(t, channels("template.unknown"))
}

// A template in the catalog with no channel text is not "any channel".
func TestTemplateChannels_NoTextIsNoChannel(t *testing.T) {
	channels := notify.TemplateChannels([]notify.Definition{{Name: "t.empty", Data: map[string]string{"subject": "s"}}})

	got := channels("t.empty")
	require.NotNil(t, got)
	require.Empty(t, got)
	require.Equal(t, notify.RouteDecision{Skip: true},
		notify.DecideRoute(notify.ChannelPrefs{Found: true, Chosen: true, WhatsApp: true, SMS: true}, livePhones, got))
}

// In a batch, skipped messages are dropped and the rest are sent.
func TestMessageChannels_MixedBatch(t *testing.T) {
	next := &recordingClient{}
	cli := notify.WithMessageChannels(next, livePhones,
		prefsOf(notify.ChannelPrefs{Found: true, Chosen: true}, nil), &fakeProfiles{}, templatesOf(allChannels))
	reply := &notificationv1.Notification{Type: notify.ChannelWhatsApp, Recipient: &commonv1.ContactLink{ProfileId: "prof_1"}}

	_, err := cli.Send(t.Context(), &notificationv1.SendRequest{Data: []*notificationv1.Notification{profileNotification(), reply}})

	require.NoError(t, err)
	require.Len(t, next.sent, 1)
	require.Equal(t, notify.ChannelWhatsApp, next.sent[0].GetType())
}

// A phone channel that cannot deliver is never chosen: the message goes to
// the email contact instead, whatever the seeker chose.
func TestDecideRoute_PhoneChannelsNotLive(t *testing.T) {
	none := notify.PhoneChannels{}
	whatsAppOnly := notify.PhoneChannels{WhatsApp: true}
	cases := []struct {
		name     string
		prefs    notify.ChannelPrefs
		live     notify.PhoneChannels
		channels []string
		want     notify.RouteDecision
	}{
		{
			name:     "none live, not a seeker: email, pinned",
			prefs:    notify.ChannelPrefs{},
			live:     none,
			channels: allChannels,
			want:     notify.RouteDecision{Type: notify.ChannelEmail, Pin: true},
		},
		{
			name:     "none live, never chose (defaults on): email, pinned",
			prefs:    notify.ChannelPrefs{Found: true},
			live:     none,
			channels: allChannels,
			want:     notify.RouteDecision{Type: notify.ChannelEmail, Pin: true},
		},
		{
			name:     "none live, onboarding WhatsApp opt-in: email, pinned",
			prefs:    notify.ChannelPrefs{Found: true, WhatsApp: true},
			live:     none,
			channels: allChannels,
			want:     notify.RouteDecision{Type: notify.ChannelEmail, Pin: true},
		},
		{
			name:     "none live, chose both phone channels: email, pinned",
			prefs:    notify.ChannelPrefs{Found: true, Chosen: true, WhatsApp: true, SMS: true},
			live:     none,
			channels: allChannels,
			want:     notify.RouteDecision{Type: notify.ChannelEmail, Pin: true},
		},
		{
			name:     "none live, unknown template: email, pinned",
			prefs:    notify.ChannelPrefs{Found: true, Chosen: true, SMS: true},
			live:     none,
			channels: nil,
			want:     notify.RouteDecision{Type: notify.ChannelEmail, Pin: true},
		},
		{
			name:     "none live, phone-only template: skip",
			prefs:    notify.ChannelPrefs{Found: true, Chosen: true, WhatsApp: true, SMS: true},
			live:     none,
			channels: []string{notify.ChannelWhatsApp, notify.ChannelSMS},
			want:     notify.RouteDecision{Skip: true},
		},
		{
			name:     "WhatsApp live only, chose SMS only: email, pinned",
			prefs:    notify.ChannelPrefs{Found: true, Chosen: true, SMS: true},
			live:     whatsAppOnly,
			channels: allChannels,
			want:     notify.RouteDecision{Type: notify.ChannelEmail, Pin: true},
		},
		{
			name:     "WhatsApp live only, chose both: WhatsApp",
			prefs:    notify.ChannelPrefs{Found: true, Chosen: true, WhatsApp: true, SMS: true},
			live:     whatsAppOnly,
			channels: allChannels,
			want:     notify.RouteDecision{Type: notify.ChannelWhatsApp},
		},
		{
			name:     "WhatsApp live only, not a seeker: WhatsApp named",
			prefs:    notify.ChannelPrefs{},
			live:     whatsAppOnly,
			channels: allChannels,
			want:     notify.RouteDecision{Type: notify.ChannelWhatsApp},
		},
		{
			name:     "WhatsApp live only, never chose, no opt-in: WhatsApp named",
			prefs:    notify.ChannelPrefs{Found: true},
			live:     whatsAppOnly,
			channels: allChannels,
			want:     notify.RouteDecision{Type: notify.ChannelWhatsApp},
		},
		{
			name:     "WhatsApp live only, never chose, email-only template: email, pinned",
			prefs:    notify.ChannelPrefs{Found: true},
			live:     whatsAppOnly,
			channels: emailOnly,
			want:     notify.RouteDecision{Type: notify.ChannelEmail, Pin: true},
		},
		{
			name:     "SMS live only, never chose, WhatsApp opt-in: SMS named",
			prefs:    notify.ChannelPrefs{Found: true, WhatsApp: true},
			live:     notify.PhoneChannels{SMS: true},
			channels: allChannels,
			want:     notify.RouteDecision{Type: notify.ChannelSMS},
		},
		{
			name:     "SMS live only, chose WhatsApp only: email, pinned",
			prefs:    notify.ChannelPrefs{Found: true, Chosen: true, WhatsApp: true},
			live:     notify.PhoneChannels{SMS: true},
			channels: allChannels,
			want:     notify.RouteDecision{Type: notify.ChannelEmail, Pin: true},
		},
		{
			name:     "SMS live only, chose both: SMS",
			prefs:    notify.ChannelPrefs{Found: true, Chosen: true, WhatsApp: true, SMS: true},
			live:     notify.PhoneChannels{SMS: true},
			channels: allChannels,
			want:     notify.RouteDecision{Type: notify.ChannelSMS},
		},
		{
			name:     "WhatsApp live only, chose both, template has no WhatsApp text: email, pinned",
			prefs:    notify.ChannelPrefs{Found: true, Chosen: true, WhatsApp: true, SMS: true},
			live:     whatsAppOnly,
			channels: []string{notify.ChannelSMS, notify.ChannelEmail},
			want:     notify.RouteDecision{Type: notify.ChannelEmail, Pin: true},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, notify.DecideRoute(tc.prefs, tc.live, tc.channels))
		})
	}
}

// With no phone channel live, the paid alert and the free teaser reach the
// seeker's email even when they chose WhatsApp, and the seeker's choice is not
// even looked up.
func TestMessageChannels_NoLivePhoneChannelSendsAlertsToEmail(t *testing.T) {
	channels := notify.TemplateChannels(notify.Catalog(notify.Templates{}))
	for _, template := range []string{notify.DefaultTemplateMatchesReady, notify.DefaultTemplateMatchesFree} {
		t.Run(template, func(t *testing.T) {
			next := &recordingClient{}
			profiles := &fakeProfiles{contacts: []*profilev1.ContactObject{
				{Id: "c_phone", Type: profilev1.ContactType_MSISDN, Verified: true},
				{Id: "c_mail", Type: profilev1.ContactType_EMAIL, Verified: true},
			}}
			lookups := 0
			prefs := func(context.Context, string) (notify.ChannelPrefs, error) {
				lookups++
				return notify.ChannelPrefs{Found: true, Chosen: true, WhatsApp: true, SMS: true}, nil
			}
			cli := notify.WithMessageChannels(next, notify.PhoneChannels{}, prefs, profiles, channels)

			err := notify.Send(t.Context(), cli, notify.Message{Template: template, ProfileID: "prof_1"})

			require.NoError(t, err)
			require.Len(t, next.sent, 1)
			require.Equal(t, notify.ChannelEmail, next.sent[0].GetType())
			require.Equal(t, "c_mail", next.sent[0].GetRecipient().GetContactId())
			require.Zero(t, lookups)
		})
	}
}

// No preference store wired and no phone channel live: still email.
func TestMessageChannels_NoPreferenceStoreNoLivePhoneIsEmail(t *testing.T) {
	next := &recordingClient{}
	profiles := &fakeProfiles{contacts: []*profilev1.ContactObject{{Id: "c_mail", Type: profilev1.ContactType_EMAIL}}}
	cli := notify.WithMessageChannels(next, notify.PhoneChannels{}, nil, profiles, templatesOf(allChannels))

	require.NoError(t, send(t, cli, profileNotification()))

	require.Len(t, next.sent, 1)
	require.Equal(t, notify.ChannelEmail, next.sent[0].GetType())
	require.Equal(t, "c_mail", next.sent[0].GetRecipient().GetContactId())
}

// A phone-only seeker with no live phone channel is not sent anything, and
// that is not a failure to retry.
func TestMessageChannels_NoLivePhonePhoneOnlySeekerIsSkipped(t *testing.T) {
	next := &recordingClient{}
	profiles := &fakeProfiles{contacts: []*profilev1.ContactObject{{Id: "c_phone", Type: profilev1.ContactType_MSISDN, Verified: true}}}
	cli := notify.WithMessageChannels(next, notify.PhoneChannels{},
		prefsOf(notify.ChannelPrefs{Found: true}, nil), profiles, templatesOf(allChannels))

	require.ErrorIs(t, send(t, cli, profileNotification()), notify.ErrNoAllowedChannel)
	require.Empty(t, next.sent)
}

// No live phone channel and the email contact cannot be read: the send fails
// (retried), it is not dropped as an opt-out.
func TestMessageChannels_NoLivePhoneProfileLookupFailsClosed(t *testing.T) {
	next := &recordingClient{}
	cli := notify.WithMessageChannels(next, notify.PhoneChannels{}, nil,
		&fakeProfiles{err: connect.NewError(connect.CodeUnavailable, "down")}, templatesOf(allChannels))

	err := send(t, cli, profileNotification())

	require.Error(t, err)
	require.NotErrorIs(t, err, notify.ErrNoAllowedChannel)
	require.Empty(t, next.sent)
}

// No profile client: the message still goes, named email, for
// service-notification to pick the email contact.
func TestMessageChannels_NoLivePhoneNoProfileClientNamesEmail(t *testing.T) {
	next := &recordingClient{}
	cli := notify.WithMessageChannels(next, notify.PhoneChannels{}, nil, nil, templatesOf(allChannels))

	require.NoError(t, send(t, cli, profileNotification()))

	require.Len(t, next.sent, 1)
	require.Equal(t, notify.ChannelEmail, next.sent[0].GetType())
	require.Empty(t, next.sent[0].GetRecipient().GetContactId())
}

// No preference store and one live channel (the ATS): the live channel is
// named, never left to the default order.
func TestMessageChannels_NoPreferenceStoreOneLiveChannel(t *testing.T) {
	next := &recordingClient{}
	cli := notify.WithMessageChannels(next, notify.PhoneChannels{WhatsApp: true}, nil, nil, templatesOf(nil))

	require.NoError(t, send(t, cli, profileNotification()))

	require.Len(t, next.sent, 1)
	require.Equal(t, notify.ChannelWhatsApp, next.sent[0].GetType())
}
