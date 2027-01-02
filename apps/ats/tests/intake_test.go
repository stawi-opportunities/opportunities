package tests

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
	"text/template"
	"time"

	commonv1 "buf.build/gen/go/antinvestor/common/protocolbuffers/go/common/v1"
	notificationv1 "buf.build/gen/go/antinvestor/notification/protocolbuffers/go/notification/v1"
	"connectrpc.com/connect/v2"
	"github.com/pitabwire/frame/v3/datastore"
	"github.com/pitabwire/util"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	atsv1 "github.com/stawi-opportunities/opportunities/apps/ats/gen/ats/v1"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/business"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/handlers"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/models"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/repository"
	"github.com/stawi-opportunities/opportunities/pkg/notify"
)

const swahiliPost = "KAZI: Mpishi\nMJI: Nakuru\nMSHAHARA: 15,000 kwa mwezi\nKUANZA: sasa\nMAWASILIANO: whatsapp\n" +
	"MAELEZO: Kupika chakula cha mchana na jioni kwa familia ya watu watano."

// intakePayloads is the intake reply payloads queued for phone, oldest
// first, as the outbox worker reads them.
func (s *PostSuite) intakePayloads(ctx context.Context, deps *Deps, phone string) []map[string]any {
	t := s.T()
	pool := deps.Frame.DatastoreManager().GetPool(ctx, datastore.DefaultPoolName)
	var rows []models.OutboxMessage
	require.NoError(t, pool.DB(repository.SystemScope(ctx, "test"), true).
		Where("kind = ? AND payload_json LIKE ?", models.OutboxKindPostIntakeReply, "%"+phone+"%").
		Order("created_at, id").Find(&rows).Error)
	out := make([]map[string]any, 0, len(rows))
	for _, r := range rows {
		var payload map[string]any
		require.NoError(t, json.Unmarshal([]byte(r.PayloadJSON), &payload))
		out = append(out, payload)
	}
	return out
}

// intakeReplies is the intake replies queued for phone, oldest first.
func (s *PostSuite) intakeReplies(ctx context.Context, deps *Deps, phone string) []business.IntakeReply {
	t := s.T()
	payloads := s.intakePayloads(ctx, deps, phone)
	out := make([]business.IntakeReply, 0, len(payloads))
	for _, p := range payloads {
		raw, err := json.Marshal(p)
		require.NoError(t, err)
		var rep business.IntakeReply
		require.NoError(t, json.Unmarshal(raw, &rep))
		out = append(out, rep)
	}
	return out
}

// renderSyncedReply renders a queued intake reply payload with the template
// the setup Job saves for it (notify.SyncCatalog) in the reply's language,
// on both of its channels. Every variable a template uses must be in the
// payload (missingkey=error), so the template and the payload cannot drift.
func renderSyncedReply(t *testing.T, payload map[string]any) string {
	t.Helper()
	name := notify.DefaultTemplatePostIntakeLink
	switch payload["kind"] {
	case business.IntakeReplyHelp:
		name = notify.DefaultTemplatePostIntakeHelp
	case business.IntakeReplyPay:
		name = notify.DefaultTemplatePostIntakePay
	}
	lang, _ := payload["lang"].(string)
	lang = notify.ResolveLanguage(name, lang)
	var rendered []string
	for _, d := range notify.SyncCatalog(notify.Templates{}) {
		if d.Name != name || d.LanguageCode != lang {
			continue
		}
		for _, channel := range []string{"sms", "whatsapp"} {
			body, ok := d.Data[channel]
			require.True(t, ok, "%s/%s has no %s body", name, lang, channel)
			tpl, err := template.New(name).Option("missingkey=error").Parse(body)
			require.NoError(t, err)
			var out bytes.Buffer
			require.NoError(t, tpl.Execute(&out, payload), "%s/%s/%s", name, lang, channel)
			rendered = append(rendered, out.String())
		}
	}
	require.Len(t, rendered, 2, "the setup Job saves %s in %s", name, lang)
	require.Equal(t, rendered[0], rendered[1])
	return rendered[0]
}

func inbound(id, from, text string) []byte {
	raw, err := proto.Marshal(&notificationv1.Notification{
		Id: id, Type: "whatsapp", Data: text, Source: &commonv1.ContactLink{Detail: from},
	})
	if err != nil {
		panic(err)
	}
	return raw
}

func tokenOf(link string) string {
	_, tok, _ := strings.Cut(link, "?draft=")
	return tok
}

// A complete message becomes a draft and a confirm link; the sender signs
// in with the same number, opens it, and posts it.
func (s *PostSuite) TestIntake_MessageToDraftToPost() {
	t := s.T()
	ctx, deps, srv := s.start(t)
	phone := "+254711000001"
	h := handlers.IntakeHandler{Service: deps.Svc}
	msgID := "wamid-" + util.IDString()
	require.NoError(t, h.Handle(ctx, nil, inbound(msgID, phone, swahiliPost)))
	// A redelivered message makes no second draft or reply.
	require.NoError(t, h.Handle(ctx, nil, inbound(msgID, phone, swahiliPost)))
	replies := s.intakeReplies(ctx, deps, phone)
	require.Len(t, replies, 1)
	r := replies[0]
	require.Equal(t, business.IntakeReplyLink, r.Kind)
	require.Equal(t, "whatsapp", r.Channel)
	require.Equal(t, "sw", r.Lang, "answered in the language the message used")
	require.Equal(t, "Cook", r.Job)
	require.True(t, strings.HasPrefix(r.Link, "https://stawicv.test/post-job/?draft="))
	token := tokenOf(r.Link)
	text := renderSyncedReply(t, s.intakePayloads(ctx, deps, phone)[0])
	require.Contains(t, text, r.Link, "the synced template carries the confirm link")
	require.Contains(t, text, "tumepokea kazi yako ya Cook", "answered in Swahili with the job")

	poster, stranger := "poster-"+util.IDString(), "stranger-"+util.IDString()
	deps.Emails.VerifyPhone(poster, phone)
	deps.Emails.VerifyPhone(stranger, "+254700000009")

	_, err := srv.as(stranger, "").ClaimPostDraft(ctx, &atsv1.ClaimPostDraftRequest{Token: token})
	require.Equal(t, connect.CodePermissionDenied, code(err), "only the number the message came from")
	_, err = srv.as(poster, "").ClaimPostDraft(ctx, &atsv1.ClaimPostDraftRequest{Token: token + "x"})
	require.Equal(t, connect.CodeNotFound, code(err))

	claimed, err := srv.as(poster, "").ClaimPostDraft(ctx, &atsv1.ClaimPostDraftRequest{Token: token})
	require.NoError(t, err)
	p := claimed.GetPost()
	require.Equal(t, "Cook", p.GetOccupation())
	require.Equal(t, "Nakuru", p.GetTown())
	require.Equal(t, "KE", p.GetCountry())
	require.Equal(t, int64(15000), p.GetPay().GetMax())
	require.Equal(t, "month", p.GetPay().GetPeriod())
	raw, err := protojson.Marshal(p)
	require.NoError(t, err)
	require.NotContains(t, string(raw), "711000001", "the sender's number is not carried into the post")
	// Opening it again is fine for the same person.
	_, err = srv.as(poster, "").ClaimPostDraft(ctx, &atsv1.ClaimPostDraftRequest{Token: token})
	require.NoError(t, err)

	created, err := srv.as(poster, "").CreatePost(ctx, &atsv1.CreatePostRequest{Post: p})
	require.NoError(t, err)
	require.Equal(t, "Cook", created.GetPost().GetTitle())

	// Another person signed in with the same number cannot take it over.
	twin := "twin-" + util.IDString()
	deps.Emails.VerifyPhone(twin, phone)
	_, err = srv.as(twin, "").ClaimPostDraft(ctx, &atsv1.ClaimPostDraftRequest{Token: token})
	require.Equal(t, connect.CodeNotFound, code(err))
}

// An unreadable message gets how to write it, a few times a day at most;
// drafts are limited per number.
func (s *PostSuite) TestIntake_HelpAndLimits() {
	t := s.T()
	ctx, deps, _ := s.start(t)
	phone := "+256772" + "123456"
	h := handlers.IntakeHandler{Service: deps.Svc}
	// A message that is not meant as a post gets no reply at all.
	require.NoError(t, h.Handle(ctx, nil, inbound("m-"+util.IDString(), phone, "Hello, I need a watchman")))
	require.Empty(t, s.intakeReplies(ctx, deps, phone))
	for range 5 {
		require.NoError(t, h.Handle(ctx, nil, inbound("m-"+util.IDString(), phone, "JOB: Watchman")))
	}
	replies := s.intakeReplies(ctx, deps, phone)
	require.Len(t, replies, 3, "at most 3 how-to replies a day")
	require.Equal(t, business.IntakeReplyHelp, replies[0].Kind)
	require.Equal(t, "en", replies[0].Lang)
	require.Equal(t, []string{"town", "details"}, replies[0].Missing)
	require.Equal(t, "https://stawicv.test/post-job/", replies[0].PostURL)
	help := renderSyncedReply(t, s.intakePayloads(ctx, deps, phone)[0])
	require.Contains(t, help, "JOB: House help")
	require.Contains(t, help, "Or post at https://stawicv.test/post-job/")

	// A message tagged with another partition (misrouted queue) is dropped.
	guarded := handlers.IntakeHandler{Service: deps.Svc, Partition: "stawicv-partition"}
	other := "+254799000001"
	require.NoError(t, guarded.Handle(ctx, map[string]string{"X-PARTITION_ID": "someone-else"},
		inbound("p-"+util.IDString(), other, "JOB: Cook\nTOWN: Meru\nDETAILS: Cook for a family of four, lunch and supper.")))
	require.Empty(t, s.intakeReplies(ctx, deps, other))
	require.NoError(t, guarded.Handle(ctx, map[string]string{"X-PARTITION_ID": "stawicv-partition"},
		inbound("p-"+util.IDString(), other, "JOB: Cook\nTOWN: Meru\nDETAILS: Cook for a family of four, lunch and supper.")))
	require.Len(t, s.intakeReplies(ctx, deps, other), 1)

	english := "JOB: Watchman\nTOWN: Kampala\nDETAILS: Night shift guard for a shop, 6 nights a week."
	for range 5 {
		require.NoError(t, deps.Svc.HandleInbound(ctx, business.InboundMessage{ID: util.IDString(), From: phone, Channel: "sms", Text: english}))
	}
	err := deps.Svc.HandleInbound(ctx, business.InboundMessage{ID: util.IDString(), From: phone, Channel: "sms", Text: english})
	require.ErrorIs(t, err, models.ErrRateLimited, "5 drafts a day per number")
	// The queue handler acknowledges it (nothing to retry).
	require.NoError(t, h.Handle(ctx, nil, inbound(util.IDString(), phone, english)))

	links := 0
	for _, r := range s.intakeReplies(ctx, deps, phone) {
		if r.Kind == business.IntakeReplyLink {
			links++
			require.Equal(t, "sms", r.Channel)
			require.Equal(t, "Security guard", r.Job)
		}
	}
	require.Equal(t, 5, links)

	// Outbound, sender-less and undecodable messages are dropped.
	require.NoError(t, h.Handle(ctx, nil, []byte("not a proto")))
	out, err := proto.Marshal(&notificationv1.Notification{Id: "o", OutBound: true, Data: english})
	require.NoError(t, err)
	require.NoError(t, h.Handle(ctx, nil, out))
	require.NoError(t, h.Handle(ctx, nil, inbound("x-"+util.IDString(), "not a number", english)))
}

// A draft's link works for 24 hours.
func (s *PostSuite) TestIntake_DraftExpires() {
	t := s.T()
	ctx, deps, srv := s.start(t)
	phone := "+255712345678"
	require.NoError(t, deps.Svc.HandleInbound(ctx, business.InboundMessage{
		ID: util.IDString(), From: phone, Channel: "whatsapp",
		Text: "JOB: Mason\nTOWN: Arusha\nDETAILS: Build a perimeter wall, about two weeks of work.",
	}))
	replies := s.intakeReplies(ctx, deps, phone)
	require.Len(t, replies, 1)
	pool := deps.Frame.DatastoreManager().GetPool(ctx, datastore.DefaultPoolName)
	require.NoError(t, pool.DB(repository.SystemScope(ctx, "test"), false).
		Exec("UPDATE ats_post_drafts SET expires_at = ? WHERE phone = ?", time.Now().Add(-time.Minute), phone).Error)
	poster := "poster-" + util.IDString()
	deps.Emails.VerifyPhone(poster, phone)
	_, err := srv.as(poster, "").ClaimPostDraft(ctx, &atsv1.ClaimPostDraftRequest{Token: tokenOf(replies[0].Link)})
	require.Equal(t, connect.CodeNotFound, code(err))
	require.Equal(t, "TZ", business.CountryOfPhone(phone))

	// A week after it expired, the draft (number and text) is deleted.
	n, err := deps.Svc.PurgeDrafts(ctx)
	require.NoError(t, err)
	require.Zero(t, n, "kept for a week after expiry")
	require.NoError(t, pool.DB(repository.SystemScope(ctx, "test"), false).
		Exec("UPDATE ats_post_drafts SET expires_at = ? WHERE phone = ?", time.Now().AddDate(0, 0, -8), phone).Error)
	n, err = deps.Svc.PurgeDrafts(ctx)
	require.NoError(t, err)
	require.Equal(t, int64(1), n)
}

// The reply goes to the sender's profile-service contact (looked up, or
// created, by their number with the ATS's service credentials) on the
// channel their message came in on, never to the bare number
// service-notification ignores. Once it is delivered the stored outbox row
// no longer holds the link (a credential).
func (s *PostSuite) TestIntake_ReplySentToTheSendersContactAndLinkRedacted() {
	t := s.T()
	fake, cli := newFakeNotification(t)
	ctx, deps := s.CreateServiceWithNotify(t, cli)
	profile := &FakeProfile{}
	phone := "+250788123456"
	require.NoError(t, deps.Svc.HandleInbound(ctx, business.InboundMessage{
		ID: util.IDString(), From: phone, Channel: "whatsapp",
		Text: "JOB: Shop attendant\nTOWN: Kigali\nDETAILS: Serve customers in a small shop, 8am to 6pm.",
	}))
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	worker := &business.OutboxWorker{
		Outbox: deps.Outbox, Notify: cli, RetryBase: time.Millisecond,
		Contacts: business.ProfileContacts{Client: profile.Client(t, ATSServiceToken())},
	}
	go runOutboxLoop(runCtx, worker, 5*time.Millisecond)
	pool := deps.Frame.DatastoreManager().GetPool(ctx, datastore.DefaultPoolName)
	var row models.OutboxMessage
	require.Eventually(t, func() bool {
		return pool.DB(repository.SystemScope(ctx, "test"), true).
			Where("kind = ? AND payload_json LIKE ?", models.OutboxKindPostIntakeReply, "%"+phone+"%").
			First(&row).Error == nil && row.Status == models.OutboxSent
	}, 10*time.Second, 20*time.Millisecond)
	require.NotContains(t, row.PayloadJSON, "draft=")
	require.NotContains(t, row.PayloadJSON, `"link":`)

	contactID := profile.ContactID(phone)
	require.NotEmpty(t, contactID, "the sender's contact was looked up or created")
	fake.mu.Lock()
	defer fake.mu.Unlock()
	var delivered bool
	for _, n := range fake.got {
		link, _ := n.GetPayload().AsMap()["link"].(string)
		if n.GetRecipient().GetContactId() != contactID || !strings.Contains(link, "/post-job/?draft=") {
			continue
		}
		delivered = true
		require.Equal(t, "whatsapp", n.GetType(), "on the channel the message came in on")
		require.Empty(t, n.GetRecipient().GetDetail(), "never to the bare number")
		require.Empty(t, n.GetRecipient().GetProfileId(), "no profile is created for the sender")
	}
	require.True(t, delivered, "the reply carried the link to the sender's contact")
	for _, tok := range profile.Tokens() {
		require.Equal(t, "Bearer "+ATSServiceToken(), tok)
	}
}

func inboundFromContact(id, contactID, text string) []byte {
	raw, err := proto.Marshal(&notificationv1.Notification{
		Id: id, Type: "whatsapp", Data: text, Source: &commonv1.ContactLink{ContactId: contactID},
	})
	if err != nil {
		panic(err)
	}
	return raw
}

// A sender service-notification resolved to a profile-service contact (no
// number) gets a draft keyed by the contact; the reply goes to the contact
// and only a poster signed in with that contact may open the draft.
func (s *PostSuite) TestIntake_FromContact() {
	t := s.T()
	ctx, deps, srv := s.start(t)
	contact := "contact" + util.IDString()
	h := handlers.IntakeHandler{Service: deps.Svc}
	msgID := "wamid-" + util.IDString()
	require.NoError(t, h.Handle(ctx, nil, inboundFromContact(msgID, contact, swahiliPost)))
	require.NoError(t, h.Handle(ctx, nil, inboundFromContact(msgID, contact, swahiliPost)), "a redelivery is a no-op")
	replies := s.intakeReplies(ctx, deps, contact)
	require.Len(t, replies, 1)
	r := replies[0]
	require.Equal(t, business.IntakeReplyLink, r.Kind)
	require.Equal(t, contact, r.ContactID)
	require.Empty(t, r.Phone, "no number is stored for a contact sender")
	token := tokenOf(r.Link)

	poster := "poster-" + util.IDString()
	deps.Emails.VerifyPhone(poster, "+255754000111")
	_, err := srv.asContact(poster, "", "other-contact").ClaimPostDraft(ctx, &atsv1.ClaimPostDraftRequest{Token: token})
	require.Equal(t, connect.CodePermissionDenied, code(err), "signed in with another contact")
	_, err = srv.as(poster, "").ClaimPostDraft(ctx, &atsv1.ClaimPostDraftRequest{Token: token})
	require.Equal(t, connect.CodePermissionDenied, code(err), "a token without the sign-in contact")
	claimed, err := srv.asContact(poster, "", contact).ClaimPostDraft(ctx, &atsv1.ClaimPostDraftRequest{Token: token})
	require.NoError(t, err)
	require.Equal(t, "Cook", claimed.GetPost().GetOccupation())
	require.Equal(t, "TZ", claimed.GetPost().GetCountry(), "the country of the poster's verified number")
	// The post is created through the same API as on the site: in the
	// poster's personal Hire workspace, taking applications, no contact.
	created, err := srv.asContact(poster, "", contact).CreatePost(ctx, &atsv1.CreatePostRequest{Post: claimed.GetPost()})
	require.NoError(t, err)
	require.Equal(t, "Cook", created.GetPost().GetTitle())
	require.NotEmpty(t, created.GetPost().GetWorkspaceId(), "posts live in the poster's personal workspace")
	raw, err := protojson.Marshal(created.GetPost())
	require.NoError(t, err)
	require.NotContains(t, string(raw), contact, "no contact is carried into the post")

	// Help replies and limits count per contact.
	other := "contact" + util.IDString()
	for i := 0; i < 5; i++ {
		require.NoError(t, h.Handle(ctx, nil, inboundFromContact("wamid-"+util.IDString(), other, "KAZI: Mlinzi")))
	}
	helps := s.intakeReplies(ctx, deps, other)
	require.Len(t, helps, 3, "at most three how-to replies a day to one contact")
	for _, hr := range helps {
		require.Equal(t, business.IntakeReplyHelp, hr.Kind)
		require.Equal(t, other, hr.ContactID)
	}
}
