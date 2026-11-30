package v1

import (
	"strings"

	"github.com/stawi-opportunities/opportunities/pkg/chatagentclient"
)

// Opportunity side-chat keeps one conversation across the listings a seeker
// browses. A listing they only look at must leave nothing behind, so the job
// in view travels as ephemeral turn context and the history records a job
// only when the seeker writes about it: a compact reference (id, title,
// company) on that user turn, never the listing body.
const (
	// oppChatMaxMessages is the transcript size at which the chat-agent
	// session is retired; the next turn opens a fresh one seeded with the
	// recent tail, so neither the stored session nor the prompt grows without
	// bound.
	oppChatMaxMessages = 40
	// oppChatSeedMessages and oppChatSeedRunes bound the tail carried into a
	// new session (about 1.5k tokens).
	oppChatSeedMessages = 12
	oppChatSeedRunes    = 6_000
	// oppChatListingRunes bounds the ephemeral listing document per turn.
	oppChatListingRunes = 6_000
	// oppChatClientMessages and oppChatClientRunes bound the transcript the
	// handler returns to the SPA.
	oppChatClientMessages = 40
	oppChatClientRunes    = 24_000
	// oppChatMaxJobRefs caps the distinct jobs listed for one conversation.
	oppChatMaxJobRefs = 10
	jobRefFieldRunes  = 120
	jobRefTagPrefix   = "[Re job "
)

// chatJobRef is the compact record of a job the seeker engaged with in chat.
type chatJobRef struct {
	ID      string `json:"id"`
	Slug    string `json:"slug,omitempty"`
	Title   string `json:"title"`
	Company string `json:"company,omitempty"`
}

// jobRefFromContext builds the compact reference for the job in view. A job
// needs a stable id (or slug) and a title to be referenced at all.
func jobRefFromContext(op *opportunityChatContext) (chatJobRef, bool) {
	if op == nil {
		return chatJobRef{}, false
	}
	ref := chatJobRef{
		ID:      cleanRefField(op.ID),
		Slug:    cleanRefField(op.Slug),
		Title:   cleanRefField(op.Title),
		Company: cleanRefField(op.Entity),
	}
	if ref.ID == "" {
		ref.ID = ref.Slug
	}
	if ref.ID == "" || ref.Title == "" {
		return chatJobRef{}, false
	}
	return ref, true
}

// sanitizeJobRef cleans a reference that came from the client (history).
func sanitizeJobRef(in *chatJobRef) *chatJobRef {
	if in == nil {
		return nil
	}
	ref := chatJobRef{
		ID:      cleanRefField(in.ID),
		Slug:    cleanRefField(in.Slug),
		Title:   cleanRefField(in.Title),
		Company: cleanRefField(in.Company),
	}
	if ref.ID == "" {
		ref.ID = ref.Slug
	}
	if ref.ID == "" || ref.Title == "" {
		return nil
	}
	return &ref
}

// cleanRefField keeps a reference field on one line, free of the tag
// delimiters, and short.
func cleanRefField(s string) string {
	s = strings.Map(func(r rune) rune {
		switch r {
		case '[', ']', '|', '\n', '\r', '\t':
			return ' '
		}
		return r
	}, s)
	return truncateRunes(strings.Join(strings.Fields(s), " "), jobRefFieldRunes)
}

// jobRefTag renders the reference recorded on a user turn in the chat-agent
// transcript, so later turns know which job an earlier question was about.
func jobRefTag(ref chatJobRef) string {
	var b strings.Builder
	b.WriteString(jobRefTagPrefix)
	b.WriteString(ref.ID)
	b.WriteString(" | ")
	b.WriteString(ref.Title)
	if ref.Company != "" {
		b.WriteString(" | ")
		b.WriteString(ref.Company)
	}
	b.WriteString("]")
	return b.String()
}

// tagWithJobRef prefixes a user message with its job reference.
func tagWithJobRef(ref chatJobRef, msg string) string {
	return jobRefTag(ref) + " " + msg
}

// parseJobRefTag splits a leading job reference off a user message.
func parseJobRefTag(content string) (*chatJobRef, string) {
	s := strings.TrimSpace(content)
	if !strings.HasPrefix(s, jobRefTagPrefix) {
		return nil, s
	}
	end := strings.IndexByte(s, ']')
	if end < 0 {
		return nil, s
	}
	parts := strings.Split(s[len(jobRefTagPrefix):end], " | ")
	rest := strings.TrimSpace(s[end+1:])
	if len(parts) < 2 {
		return nil, rest
	}
	ref := chatJobRef{ID: strings.TrimSpace(parts[0]), Title: strings.TrimSpace(parts[1])}
	if len(parts) > 2 {
		ref.Company = strings.TrimSpace(strings.Join(parts[2:], " "))
	}
	if ref.ID == "" || ref.Title == "" {
		return nil, rest
	}
	return &ref, rest
}

// stripJobRefTag removes a reference the seeker typed themselves, so only the
// server records which job a turn is about.
func stripJobRefTag(msg string) string {
	_, rest := parseJobRefTag(msg)
	return rest
}

// opportunityTranscript maps the chat-agent transcript to the SPA shape:
// user turns lose their reference tag and carry it as Job instead, and the
// distinct jobs discussed are returned once each, most recent last.
func opportunityTranscript(msgs []chatagentclient.ChatMessage) ([]onboardingChatMessage, []chatJobRef) {
	out := make([]onboardingChatMessage, 0, len(msgs))
	for _, m := range msgs {
		role := strings.ToLower(strings.TrimSpace(m.Role))
		if role != "user" && role != "assistant" {
			continue
		}
		msg := onboardingChatMessage{Role: role, Content: strings.TrimSpace(m.Content)}
		if role == "user" {
			msg.Job, msg.Content = parseJobRefTag(stripViewingChrome(msg.Content))
		}
		if isOpportunityThreadNoise(msg) {
			continue
		}
		msg.Content = truncateRunes(msg.Content, 12_000)
		out = append(out, msg)
	}
	out = boundHistory(out, oppChatClientMessages, oppChatClientRunes)
	return out, distinctJobRefs(out)
}

// distinctJobRefs lists each referenced job once, keeping its latest
// position, capped to the most recent oppChatMaxJobRefs.
func distinctJobRefs(msgs []onboardingChatMessage) []chatJobRef {
	var refs []chatJobRef
	for _, m := range msgs {
		if m.Job == nil {
			continue
		}
		for i, r := range refs {
			if r.ID == m.Job.ID {
				refs = append(refs[:i], refs[i+1:]...)
				break
			}
		}
		refs = append(refs, *m.Job)
	}
	if len(refs) > oppChatMaxJobRefs {
		refs = refs[len(refs)-oppChatMaxJobRefs:]
	}
	return refs
}

// opportunitySeedFromClient turns the SPA's job-thread history into seed
// messages for a new chat-agent session: noise dropped, references re-tagged
// only where the job changes, and the tail bounded. It also returns the job
// the seeded transcript ends on.
func opportunitySeedFromClient(history []onboardingChatMessage) ([]chatagentclient.ChatMessage, string) {
	clean := make([]onboardingChatMessage, 0, len(history))
	for _, m := range history {
		role := strings.ToLower(strings.TrimSpace(m.Role))
		if role != "user" && role != "assistant" {
			continue
		}
		msg := onboardingChatMessage{Role: role, Content: strings.TrimSpace(m.Content)}
		if role == "user" {
			msg.Content = stripJobRefTag(stripViewingChrome(msg.Content))
			msg.Job = sanitizeJobRef(m.Job)
		}
		if isOpportunityThreadNoise(msg) {
			continue
		}
		clean = append(clean, msg)
	}
	clean = boundHistory(clean, oppChatSeedMessages, oppChatSeedRunes)
	out := make([]chatagentclient.ChatMessage, 0, len(clean))
	lastJob := ""
	for _, m := range clean {
		content := m.Content
		if m.Job != nil && m.Job.ID != lastJob {
			content = tagWithJobRef(*m.Job, content)
			lastJob = m.Job.ID
		}
		out = append(out, chatagentclient.ChatMessage{Role: m.Role, Content: content})
	}
	return out, lastJob
}

// boundHistory keeps the newest messages that fit both the message and the
// rune budget. The newest message is always kept, truncated if it alone is
// over budget.
func boundHistory(msgs []onboardingChatMessage, maxMsgs, maxRunes int) []onboardingChatMessage {
	if len(msgs) == 0 {
		return nil
	}
	start := len(msgs)
	used := 0
	for i := len(msgs) - 1; i >= 0; i-- {
		if maxMsgs > 0 && len(msgs)-i > maxMsgs {
			break
		}
		n := len([]rune(msgs[i].Content))
		if maxRunes > 0 && used+n > maxRunes && start < len(msgs) {
			break
		}
		used += n
		start = i
	}
	out := append([]onboardingChatMessage(nil), msgs[start:]...)
	if maxRunes > 0 && len(out) == 1 {
		out[0].Content = truncateRunes(out[0].Content, maxRunes)
	}
	return out
}
