// Package chatfix removes what older opportunity side-chat code left in
// candidate data. That code sent the listing in view as a stored chat-agent
// document, and the agent folded the longest document into the seeker's CV
// field, so a job description could replace the CV in the onboarding draft
// and in the placement profile built from it. Older drafts also kept the
// "You're viewing …" turns the side-chat added on every listing view.
//
// Run is an idempotent data fixture. The matching setup Job runs it after
// the schema migration; a second run changes nothing.
package chatfix

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/chatagentclient"
	"github.com/stawi-opportunities/opportunities/pkg/placement"
)

// batchSize bounds each read and update transaction on the live tables.
const batchSize = 200

// maxDraftMessages matches the intake transcript cap the chat handlers keep.
const maxDraftMessages = 80

const (
	qualificationsHeader = "## Qualifications"
	noCVPlaceholder      = "(CV not yet provided)"
)

// ReembedReason marks the placement rebuilds this fixture queues.
const ReembedReason = "chatfix-listing-qualifications"

// Report counts the rows each repair changed.
type Report struct {
	Drafts     int `json:"drafts"`
	Placements int `json:"placements"`
}

// Run applies every repair.
func Run(ctx context.Context, db *gorm.DB) (Report, error) {
	db = db.WithContext(ctx)
	var rep Report
	var err error
	if rep.Drafts, err = fixDrafts(db); err != nil {
		return rep, fmt.Errorf("chatfix: drafts: %w", err)
	}
	if rep.Placements, err = fixPlacements(db); err != nil {
		return rep, fmt.Errorf("chatfix: placements: %w", err)
	}
	return rep, nil
}

type draftRow struct {
	ID              string
	OnboardingDraft string
}

// fixDrafts drops a listing stored as extra_info and the side-chat turns
// from onboarding drafts.
func fixDrafts(db *gorm.DB) (int, error) {
	changed := 0
	after := ""
	for {
		var rows []draftRow
		err := db.Raw(`SELECT id, onboarding_draft::text AS onboarding_draft FROM candidate_profiles
			WHERE id > ? AND (
				onboarding_draft->'fields'->>'extra_info' LIKE ? OR
				onboarding_draft::text LIKE ? OR
				onboarding_draft::text LIKE ?)
			ORDER BY id LIMIT ?`,
			after, chatagentclient.ListingDocMarker+"%",
			`%You're viewing %`, `%[Viewing opportunity:%`, batchSize).
			Scan(&rows).Error
		if err != nil {
			return changed, err
		}
		if len(rows) == 0 {
			return changed, nil
		}
		for _, r := range rows {
			after = r.ID
			next, ok, cerr := CleanDraft([]byte(r.OnboardingDraft))
			if cerr != nil || !ok {
				continue
			}
			// Only if the draft is unchanged since the read: a seeker's turn on
			// a running pod wins, and the next setup run retries the row.
			res := db.Exec(`UPDATE candidate_profiles SET onboarding_draft = ?::jsonb, updated_at = NOW()
				WHERE id = ? AND onboarding_draft = ?::jsonb`,
				string(next), r.ID, r.OnboardingDraft)
			if res.Error != nil {
				return changed, res.Error
			}
			changed += int(res.RowsAffected)
		}
	}
}

// CleanDraft returns the draft without side-chat residue and whether it
// changed. Unknown keys are kept as they are.
func CleanDraft(raw []byte) ([]byte, bool, error) {
	var env map[string]json.RawMessage
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, false, err
	}
	changed := false

	if f, ok := env["fields"]; ok {
		var fields map[string]json.RawMessage
		if json.Unmarshal(f, &fields) == nil {
			var extra string
			if json.Unmarshal(fields["extra_info"], &extra) == nil && chatagentclient.IsListingText(extra) {
				delete(fields, "extra_info")
				b, err := json.Marshal(fields)
				if err != nil {
					return nil, false, err
				}
				env["fields"] = b
				changed = true
			}
		}
	}

	if m, ok := env["messages"]; ok {
		var msgs []map[string]json.RawMessage
		if json.Unmarshal(m, &msgs) == nil {
			kept := make([]map[string]json.RawMessage, 0, len(msgs))
			touched := false
			for _, msg := range msgs {
				var role, content string
				_ = json.Unmarshal(msg["role"], &role)
				_ = json.Unmarshal(msg["content"], &content)
				c := strings.TrimSpace(content)
				switch {
				case strings.EqualFold(strings.TrimSpace(role), "assistant") && strings.HasPrefix(c, "You're viewing "):
					touched = true
					continue
				case strings.HasPrefix(c, viewingPrefix):
					// Keep the seeker's question, without the chrome.
					touched = true
					q := stripViewingPrefix(c)
					if q == "" {
						continue
					}
					b, err := json.Marshal(q)
					if err != nil {
						return nil, false, err
					}
					msg["content"] = b
				}
				kept = append(kept, msg)
			}
			// Only a draft this fixture changed is brought within the cap.
			if touched && len(kept) > maxDraftMessages {
				kept = kept[len(kept)-maxDraftMessages:]
			}
			if touched {
				b, err := json.Marshal(kept)
				if err != nil {
					return nil, false, err
				}
				env["messages"] = b
				changed = true
			}
		}
	}

	if !changed {
		return raw, false, nil
	}
	out, err := json.Marshal(env)
	return out, true, err
}

const viewingPrefix = "[Viewing opportunity:"

// stripViewingPrefix removes the "[Viewing opportunity: …]" chrome older
// side-chat put in front of a seeker's message.
func stripViewingPrefix(s string) string {
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, viewingPrefix) {
		return s
	}
	if i := strings.Index(s, "]"); i >= 0 {
		return strings.TrimSpace(s[i+1:])
	}
	return ""
}

// PlacementText is the generated text of one placement profile.
type PlacementText struct {
	CandidateID        string
	QualificationsText string
	SummaryText        string
	ConversationDigest string
}

// fixPlacements repairs placement profiles: qualifications that hold a
// listing become the no-CV placeholder, side-chat lines leave the
// conversation digest, the summary that embeds both follows, and a rebuild
// of the match vector built from the old text is queued.
func fixPlacements(db *gorm.DB) (int, error) {
	changed := 0
	after := ""
	for {
		var rows []PlacementText
		err := db.Raw(`SELECT candidate_id, qualifications_text, summary_text, conversation_digest
			FROM candidate_placement_profiles
			WHERE candidate_id > ? AND (qualifications_text LIKE ? OR conversation_digest LIKE ?
				OR conversation_digest LIKE ? OR conversation_digest LIKE ?)
			ORDER BY candidate_id LIMIT ?`,
			after, qualificationsHeader+"\n"+chatagentclient.ListingDocMarker+"%",
			"%[Viewing opportunity:%", "%You're viewing %", "%"+chatagentclient.ListingDocMarker+"%", batchSize).
			Scan(&rows).Error
		if err != nil {
			return changed, err
		}
		if len(rows) == 0 {
			return changed, nil
		}
		for _, r := range rows {
			after = r.CandidateID
			next, ok := CleanPlacement(r)
			if !ok {
				continue
			}
			// Write the text (only if unchanged since the read) and queue a
			// rebuild of the match vector, in one transaction.
			reset := false
			err := db.Transaction(func(tx *gorm.DB) error {
				res := tx.Exec(`UPDATE candidate_placement_profiles
					SET qualifications_text = ?, summary_text = ?, conversation_digest = ?, updated_at = NOW()
					WHERE candidate_id = ? AND qualifications_text = ? AND summary_text = ? AND conversation_digest = ?`,
					next.QualificationsText, next.SummaryText, next.ConversationDigest,
					r.CandidateID, r.QualificationsText, r.SummaryText, r.ConversationDigest)
				if res.Error != nil {
					return res.Error
				}
				if res.RowsAffected == 0 {
					return nil
				}
				reset = true
				return placement.EnqueueReembed(tx, r.CandidateID, ReembedReason)
			})
			if err != nil {
				return changed, err
			}
			if reset {
				changed++
			}
		}
	}
}

// CleanPlacement returns p without side-chat residue and whether it
// changed: qualifications holding a listing become the no-CV placeholder
// (keeping a LinkedIn line), side-chat lines leave the digest, and the
// summary that embeds both is updated to match.
func CleanPlacement(p PlacementText) (PlacementText, bool) {
	out := p
	body := strings.TrimSpace(strings.TrimPrefix(p.QualificationsText, qualificationsHeader))
	if chatagentclient.IsListingText(body) {
		clean := qualificationsHeader + "\n" + noCVPlaceholder
		for _, line := range strings.Split(body, "\n") {
			if strings.HasPrefix(line, "LinkedIn: ") {
				clean += "\n" + line
			}
		}
		out.QualificationsText = clean
		switch {
		case strings.Contains(out.SummaryText, p.QualificationsText):
			out.SummaryText = strings.Replace(out.SummaryText, p.QualificationsText, clean, 1)
		default:
			// The summary was truncated inside the listing: cut from the
			// qualifications section to the next section, or the end.
			start := strings.Index(out.SummaryText, qualificationsHeader+"\n"+chatagentclient.ListingDocMarker)
			if start >= 0 {
				rest := out.SummaryText[start:]
				end := len(rest)
				if i := strings.Index(rest, "\n\n## Still needed"); i >= 0 {
					end = i
				}
				out.SummaryText = out.SummaryText[:start] + clean + rest[end:]
			}
		}
	}
	if digest := cleanDigest(p.ConversationDigest); digest != p.ConversationDigest {
		out.ConversationDigest = digest
		if p.ConversationDigest != "" && strings.Contains(out.SummaryText, p.ConversationDigest) {
			if digest == "" {
				out.SummaryText = strings.Replace(out.SummaryText,
					"## Intent (conversation-grounded)\n"+p.ConversationDigest+"\n\n", "", 1)
			}
			out.SummaryText = strings.Replace(out.SummaryText, p.ConversationDigest, digest, 1)
		}
	}
	return out, out != p
}

// cleanDigest drops side-chat lines from a conversation digest and strips
// the viewing prefix from a line that carries a real question.
func cleanDigest(d string) string {
	if d == "" {
		return d
	}
	var kept []string
	for _, line := range strings.Split(d, "\n") {
		t := strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(t, "You're viewing "), strings.Contains(t, chatagentclient.ListingDocMarker):
			continue
		case strings.HasPrefix(t, viewingPrefix):
			if t = stripViewingPrefix(t); t == "" {
				continue
			}
			line = t
		}
		kept = append(kept, line)
	}
	return strings.Join(kept, "\n")
}
