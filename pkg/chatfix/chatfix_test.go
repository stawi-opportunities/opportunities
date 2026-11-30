package chatfix_test

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/chatagentclient"
	"github.com/stawi-opportunities/opportunities/pkg/chatfix"
)

const listing = chatagentclient.ListingDocMarker + "\nTitle: Data Analyst\nCompany/entity: Beta\n\nDescription:\nSQL and dbt."

func TestCleanDraft(t *testing.T) {
	t.Parallel()
	raw, _ := json.Marshal(map[string]any{
		"step":   2,
		"fields": map[string]any{"extra_info": listing, "plan": "pro", "target_job_title": "Analyst"},
		"messages": []map[string]any{
			{"role": "assistant", "content": "What role are you targeting?"},
			{"role": "user", "content": "Analyst"},
			{"role": "assistant", "content": "You're viewing Data Analyst at Beta. Ask anything."},
			{"role": "user", "content": "[Viewing opportunity: Data Analyst] is it remote?"},
			{"role": "user", "content": "You're viewing my mind"},
		},
	})
	out, changed, err := chatfix.CleanDraft(raw)
	require.NoError(t, err)
	require.True(t, changed)

	var got struct {
		Step     int                 `json:"step"`
		Fields   map[string]any      `json:"fields"`
		Messages []map[string]string `json:"messages"`
	}
	require.NoError(t, json.Unmarshal(out, &got))
	require.Equal(t, 2, got.Step)
	require.Equal(t, map[string]any{"plan": "pro", "target_job_title": "Analyst"}, got.Fields)
	require.Len(t, got.Messages, 4, "view-only turns removed; a viewing-prefixed question keeps its question")
	require.Equal(t, "is it remote?", got.Messages[2]["content"])

	again, changed, err := chatfix.CleanDraft(out)
	require.NoError(t, err)
	require.False(t, changed, "idempotent")
	require.Equal(t, out, again)
}

func TestCleanDraft_LeavesARealCV(t *testing.T) {
	t.Parallel()
	raw := []byte(`{"step":1,"fields":{"extra_info":"CURRICULUM VITAE\nJane"},"messages":[{"role":"user","content":"hi"}]}`)
	out, changed, err := chatfix.CleanDraft(raw)
	require.NoError(t, err)
	require.False(t, changed)
	require.Equal(t, raw, out)
}

func TestCleanPlacement(t *testing.T) {
	t.Parallel()
	qual := "## Qualifications\n" + listing + "\nLinkedIn: https://linkedin.com/in/jane"
	summary := "# Matching persona v1\n\n## Preferences (what they want)\nTarget role: Analyst\n\n" + qual +
		"\n\n## Still needed for quality matching\n- CV"
	got, changed := chatfix.CleanPlacement(chatfix.PlacementText{QualificationsText: qual, SummaryText: summary})
	require.True(t, changed)
	require.Equal(t, "## Qualifications\n(CV not yet provided)\nLinkedIn: https://linkedin.com/in/jane", got.QualificationsText)
	require.NotContains(t, got.SummaryText, "SQL and dbt")
	require.Contains(t, got.SummaryText, got.QualificationsText)
	require.Contains(t, got.SummaryText, "## Still needed for quality matching")

	// A summary truncated inside the listing.
	truncated := "# Matching persona v1\n\n## Qualifications\n" + chatagentclient.ListingDocMarker + "\nTitle: Data"
	got, _ = chatfix.CleanPlacement(chatfix.PlacementText{QualificationsText: qual, SummaryText: truncated})
	require.Equal(t, "# Matching persona v1\n\n"+got.QualificationsText, got.SummaryText)

	// A real CV is left alone.
	cv := chatfix.PlacementText{QualificationsText: "## Qualifications\nCURRICULUM VITAE\nJane", SummaryText: "x"}
	same, changed := chatfix.CleanPlacement(cv)
	require.False(t, changed)
	require.Equal(t, cv, same)
}

func TestCleanPlacement_Digest(t *testing.T) {
	t.Parallel()
	digest := "Analyst roles in Kenya\n[Viewing opportunity: Data Analyst] is it remote?\nYou're viewing Job 2 at B.\nSalary 90k"
	summary := "# Matching persona v1\n\n## Intent (conversation-grounded)\n" + digest + "\n\n## Preferences (what they want)\nx"
	got, changed := chatfix.CleanPlacement(chatfix.PlacementText{
		QualificationsText: "## Qualifications\nCURRICULUM VITAE\nJane", SummaryText: summary, ConversationDigest: digest,
	})
	require.True(t, changed)
	require.Equal(t, "Analyst roles in Kenya\nis it remote?\nSalary 90k", got.ConversationDigest)
	require.Contains(t, got.SummaryText, got.ConversationDigest)
	require.NotContains(t, got.SummaryText, "You're viewing")

	// A digest of only side-chat lines leaves the summary without the section.
	only := "You're viewing Job 1 at A."
	got, _ = chatfix.CleanPlacement(chatfix.PlacementText{
		SummaryText:        "# P\n\n## Intent (conversation-grounded)\n" + only + "\n\n## Preferences (what they want)\nx",
		ConversationDigest: only,
	})
	require.Empty(t, got.ConversationDigest)
	require.Equal(t, "# P\n\n## Preferences (what they want)\nx", got.SummaryText)
}

func TestCleanDraft_KeepsTheQuestionAndOnlyCapsChangedDrafts(t *testing.T) {
	t.Parallel()
	var msgs []map[string]any
	for i := range 90 {
		msgs = append(msgs, map[string]any{"role": "user", "content": fmt.Sprintf("m%d", i)})
	}
	untouched, _ := json.Marshal(map[string]any{"step": 1, "fields": map[string]any{}, "messages": msgs})
	_, changed, err := chatfix.CleanDraft(untouched)
	require.NoError(t, err)
	require.False(t, changed, "a long draft without side-chat residue is not truncated")

	withChrome := append(msgs, map[string]any{"role": "user", "content": "[Viewing opportunity: Data Analyst] is it remote?"})
	raw, _ := json.Marshal(map[string]any{"step": 1, "fields": map[string]any{}, "messages": withChrome})
	out, changed, err := chatfix.CleanDraft(raw)
	require.NoError(t, err)
	require.True(t, changed)
	var got struct {
		Messages []map[string]string `json:"messages"`
	}
	require.NoError(t, json.Unmarshal(out, &got))
	require.Len(t, got.Messages, 80)
	require.Equal(t, "is it remote?", got.Messages[len(got.Messages)-1]["content"], "the question is kept without the chrome")
}
