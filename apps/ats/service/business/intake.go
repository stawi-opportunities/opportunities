package business

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/pitabwire/frame/v3/security"

	"github.com/stawi-opportunities/opportunities/apps/ats/service/models"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/repository"
	"github.com/stawi-opportunities/opportunities/pkg/notify"
	"github.com/stawi-opportunities/opportunities/pkg/postintake"
)

// Intake limits and lifetimes.
const (
	DraftTTL               = 24 * time.Hour
	DefaultDraftsPerPhone  = 5
	DefaultDraftsDaily     = 1000
	helpRepliesPerPhoneDay = 3
	helpRepliesDaily       = 500
	// draftRetention: an expired draft is deleted this long after it
	// expired (it holds a phone number and the message).
	draftRetention = 7 * 24 * time.Hour
)

// Intake reply kinds (IntakeReply.Kind).
const (
	IntakeReplyLink = "link"
	IntakeReplyHelp = "help"
	// IntakeReplyPay carries the checkout link of a post that needs paying.
	IntakeReplyPay = "pay"
)

// InboundMessage is one message a poster sent the Stawi CV number.
type InboundMessage struct {
	// ID is the message's id at service-notification (idempotency).
	ID string
	// From is the sender's number, any format; Channel is whatsapp or sms.
	From, Channel, Text string
	// ContactID is the sender's profile-service contact, when
	// service-notification resolved the sender to one (it then sends no
	// number). It takes the place of From.
	ContactID string
}

// IntakeReply is what the poster is sent back (an outbox row payload).
type IntakeReply struct {
	Kind      string   `json:"kind"`
	Phone     string   `json:"phone,omitempty"`
	ContactID string   `json:"contact_id,omitempty"`
	Channel   string   `json:"channel"`
	Lang      string   `json:"lang"`
	Link      string   `json:"link,omitempty"`
	Job       string   `json:"job,omitempty"`
	Missing   []string `json:"missing,omitempty"`
	// PostURL is the site's post-a-job page, in the help reply
	// (template variable post_url).
	PostURL string `json:"post_url,omitempty"`
}

// HandleInbound turns a job post sent by message into a draft and queues
// the reply: the one-time confirm link when the message has every field,
// otherwise how to write it. It publishes nothing: the poster confirms on
// the site after signing in with the same number.
func (s *Service) HandleInbound(ctx context.Context, m InboundMessage) error {
	if s.Drafts == nil {
		return fmt.Errorf("%w: post intake is off", models.ErrPrecondition)
	}
	if strings.TrimSpace(m.ID) == "" {
		return fmt.Errorf("%w: message id required", models.ErrInvalid)
	}
	// A sender is a profile-service contact (WhatsApp), or a number in
	// international form ("+254712345678"; a bare national form is read as
	// Kenyan).
	contactID := strings.TrimSpace(m.ContactID)
	phone := ""
	if contactID == "" {
		var ok bool
		if phone, ok = NormalizePhone(m.From, "KE"); !ok {
			return fmt.Errorf("%w: sender is not a phone number", models.ErrInvalid)
		}
	}
	sender := phone
	if contactID != "" {
		sender = "c:" + contactID
	}
	channel := "sms"
	if strings.EqualFold(m.Channel, "whatsapp") {
		channel = "whatsapp"
	}
	now := time.Now().UTC()
	parsed := postintake.Parse(m.Text, now)
	if !parsed.Complete() {
		return s.replyHelp(ctx, m.ID, phone, contactID, sender, channel, parsed, now)
	}
	token, hash, err := newInviteToken()
	if err != nil {
		return err
	}
	raw, err := json.Marshal(parsed.Draft)
	if err != nil {
		return fmt.Errorf("ats: encode draft: %w", err)
	}
	reply := IntakeReply{
		Kind: IntakeReplyLink, Phone: phone, ContactID: contactID, Channel: channel, Lang: parsed.Draft.Lang,
		Link: DraftURL(s.SiteBaseURL, token), Job: parsed.Draft.Occupation,
	}
	msg, err := intakeOutbox(reply, "intake-link:"+m.ID)
	if err != nil {
		return err
	}
	d := &models.PostDraft{
		TokenHash: hash, SourceMessageID: m.ID, Phone: phone, ContactID: contactID, Channel: channel, Lang: parsed.Draft.Lang,
		DraftJSON: string(raw), ExpiresAt: now.Add(DraftTTL),
	}
	_, err = s.Drafts.Create(ctx, d, msg, repository.DraftLimits{
		PerPhonePerDay: orDefault(s.DraftLimits.PerPhonePerDay, DefaultDraftsPerPhone),
		GlobalPerDay:   orDefault(s.DraftLimits.GlobalPerDay, DefaultDraftsDaily),
	}, now)
	return err
}

// replyHelp queues how to write the message, only to a message that was
// meant as a post (it used a label) and at most a few a day per number and
// overall (each reply costs an SMS; a spoofed sender must not run it up).
// sender keys the per-sender limits: the number, or "c:<contact id>".
func (s *Service) replyHelp(ctx context.Context, msgID, phone, contactID, sender, channel string, parsed postintake.Result, now time.Time) error {
	if !parsed.Labelled {
		return nil
	}
	msg, err := intakeOutbox(IntakeReply{
		Kind: IntakeReplyHelp, Phone: phone, ContactID: contactID, Channel: channel, Lang: parsed.Draft.Lang, Missing: parsed.Missing,
		PostURL: PostJobURL(s.SiteBaseURL),
	}, repository.HelpReplyKeyPrefix(sender)+msgID)
	if err != nil {
		return err
	}
	_, err = s.Drafts.RecordHelpReply(ctx, msg, sender, helpRepliesPerPhoneDay, helpRepliesDaily, now)
	return err
}

// PurgeDrafts deletes message drafts a week after they expired.
func (s *Service) PurgeDrafts(ctx context.Context) (int64, error) {
	if s.Drafts == nil {
		return 0, nil
	}
	return s.Drafts.PurgeExpired(ctx, time.Now().UTC().Add(-draftRetention))
}

func intakeOutbox(r IntakeReply, key string) (*models.OutboxMessage, error) {
	raw, err := json.Marshal(r)
	if err != nil {
		return nil, fmt.Errorf("ats: encode intake reply: %w", err)
	}
	return &models.OutboxMessage{
		Kind: models.OutboxKindPostIntakeReply, PayloadJSON: string(raw),
		Status: models.OutboxPending, IdempotencyKey: key,
	}, nil
}

// PostJobURL is the site's post-a-job page.
func PostJobURL(siteBaseURL string) string {
	return strings.TrimRight(siteBaseURL, "/") + "/post-job/"
}

// DraftURL is the confirm page for a message draft's token.
func DraftURL(siteBaseURL, token string) string {
	return PostJobURL(siteBaseURL) + "?draft=" + token
}

// ClaimPostDraft opens a message draft for the signed-in caller: it must be
// the number the message came from (one of the caller's verified phones).
// The draft prefills the post form; nothing is posted until CreatePost.
func (s *Service) ClaimPostDraft(ctx context.Context, token string) (PostInput, time.Time, error) {
	profileID, err := s.posting(ctx)
	if err != nil {
		return PostInput{}, time.Time{}, err
	}
	if s.Drafts == nil {
		return PostInput{}, time.Time{}, fmt.Errorf("%w: post intake is off", models.ErrPrecondition)
	}
	token = strings.TrimSpace(token)
	notFound := fmt.Errorf("%w: this link has expired or was already used; send the message again", models.ErrNotFound)
	if len(token) < 40 || len(token) > 64 {
		return PostInput{}, time.Time{}, notFound
	}
	now := time.Now().UTC()
	d, err := s.Drafts.Open(ctx, hashToken(token), now)
	if err != nil {
		return PostInput{}, time.Time{}, err
	}
	if d == nil {
		return PostInput{}, time.Time{}, notFound
	}
	country, err := s.draftOwner(ctx, profileID, d)
	if err != nil {
		return PostInput{}, time.Time{}, err
	}
	if err := s.Drafts.Claim(ctx, d.ID, profileID, now); err != nil {
		if errors.Is(err, models.ErrNotFound) {
			return PostInput{}, time.Time{}, notFound
		}
		return PostInput{}, time.Time{}, err
	}
	var draft postintake.Draft
	if err := json.Unmarshal([]byte(d.DraftJSON), &draft); err != nil {
		return PostInput{}, time.Time{}, fmt.Errorf("ats: read draft: %w", err)
	}
	return PostInput{
		Occupation: draft.Occupation, Description: draft.Description, Town: draft.Town, Country: country,
		PayMin: draft.PayMin, PayMax: draft.PayMax, PayPeriod: draft.PayPeriod,
		StartDate: draft.StartDate,
	}, d.ExpiresAt, nil
}

// draftOwner checks the caller may open d and returns the post's country.
// A draft from a number needs that number among the caller's verified
// phones; one from a contact needs the caller signed in with that contact
// (the token's contact_id: the number they proved with a code at sign-in).
func (s *Service) draftOwner(ctx context.Context, profileID string, d *models.PostDraft) (string, error) {
	denied := fmt.Errorf("%w: sign in with the phone number you sent the message from", models.ErrForbidden)
	if d.ContactID == "" {
		phones, err := s.verifiedPhones(ctx, profileID, CountryOfPhone(d.Phone))
		if err != nil {
			return "", err
		}
		if !slices.Contains(phones, d.Phone) {
			return "", denied
		}
		return CountryOfPhone(d.Phone), nil
	}
	claims := security.ClaimsFromContext(ctx)
	if claims == nil || strings.TrimSpace(claims.GetContactID()) != d.ContactID {
		return "", denied
	}
	country := "KE"
	if phones, err := s.verifiedPhones(ctx, profileID, ""); err == nil && len(phones) > 0 {
		country = CountryOfPhone(phones[0])
	}
	return country, nil
}

// CountryOfPhone is the country of an E.164 number among the countries
// posters are in (longest calling code first), "KE" when none matches.
func CountryOfPhone(phone string) string {
	digits := strings.TrimPrefix(phone, "+")
	best, bestLen := "KE", 0
	for country, code := range countryDialing {
		if strings.HasPrefix(digits, code) && len(code) > bestLen {
			best, bestLen = country, len(code)
		}
	}
	return best
}

// intakeReplyMessage is the reply to a message post, on the channel the
// message came in on, in the language it was written in.
func intakeReplyMessage(linkTemplate, helpTemplate, payTemplate, id string, payload map[string]any) notify.Message {
	phone, _ := payload["phone"].(string)
	contactID, _ := payload["contact_id"].(string)
	channel, _ := payload["channel"].(string)
	lang, _ := payload["lang"].(string)
	kind, _ := payload["kind"].(string)
	template := notify.OrDefault(linkTemplate, notify.DefaultTemplatePostIntakeLink)
	switch kind {
	case IntakeReplyHelp:
		template = notify.OrDefault(helpTemplate, notify.DefaultTemplatePostIntakeHelp)
	case IntakeReplyPay:
		template = notify.OrDefault(payTemplate, notify.DefaultTemplatePostIntakePay)
	}
	// The link is a credential for 24 hours: in the variables, never logged.
	return notify.Message{
		ID: id, Template: template, Phone: phone, ContactID: contactID, Channel: channel, Language: lang, Variables: payload,
	}
}
