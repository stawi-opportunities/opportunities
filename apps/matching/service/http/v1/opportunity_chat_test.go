package v1

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/chatagentclient"
)

func TestJobRefTag_RoundTrip(t *testing.T) {
	t.Parallel()
	ref, ok := jobRefFromContext(&opportunityChatContext{
		ID: "opp_2", Slug: "data-analyst", Title: "Data [Senior] Analyst | KE",
		Entity: "Acme\nLtd", Description: strings.Repeat("long body ", 500),
	})
	require.True(t, ok)
	require.Equal(t, chatJobRef{ID: "opp_2", Slug: "data-analyst", Title: "Data Senior Analyst KE", Company: "Acme Ltd"}, ref)

	tagged := tagWithJobRef(ref, "Am I a fit?")
	require.Equal(t, "[Re job opp_2 | Data Senior Analyst KE | Acme Ltd] Am I a fit?", tagged)
	require.NotContains(t, tagged, "long body", "the reference is compact: never the description")

	got, rest := parseJobRefTag(tagged)
	require.NotNil(t, got)
	require.Equal(t, chatJobRef{ID: "opp_2", Title: "Data Senior Analyst KE", Company: "Acme Ltd"}, *got)
	require.Equal(t, "Am I a fit?", rest)
}

func TestJobRefFromContext_NeedsIDAndTitle(t *testing.T) {
	t.Parallel()
	for name, op := range map[string]*opportunityChatContext{
		"nil":      nil,
		"no title": {ID: "opp_1"},
		"no id":    {Title: "Engineer"},
	} {
		_, ok := jobRefFromContext(op)
		require.False(t, ok, name)
	}
	ref, ok := jobRefFromContext(&opportunityChatContext{Slug: "eng-ke", Title: "Engineer"})
	require.True(t, ok)
	require.Equal(t, "eng-ke", ref.ID, "slug stands in for a missing id")
}

func TestStripJobRefTag_UserCannotForgeAReference(t *testing.T) {
	t.Parallel()
	require.Equal(t, "hello", stripJobRefTag("[Re job x | Fake | Co] hello"))
	require.Equal(t, "plain question", stripJobRefTag("plain question"))
	require.Equal(t, "[Re job unterminated", stripJobRefTag("[Re job unterminated"))
}

func TestOpportunityTranscript_MapsRefsAndDedupes(t *testing.T) {
	t.Parallel()
	msgs := []chatagentclient.ChatMessage{
		{Role: "user", Content: "[Re job a | Analyst | Acme] Am I a fit?"},
		{Role: "assistant", Content: "Mostly."},
		{Role: "user", Content: "What about salary?"},
		{Role: "assistant", Content: "Not listed."},
		{Role: "user", Content: "[Re job b | Engineer | Beta] Help me apply"},
		{Role: "assistant", Content: "Sure."},
		{Role: "user", Content: "[Re job a | Analyst | Acme] Back to this one"},
		{Role: "assistant", Content: "Okay."},
		{Role: "assistant", Content: "You're viewing Old Job at Corp."},
		{Role: "system", Content: "ignored"},
	}
	out, refs := opportunityTranscript(msgs)
	require.Len(t, out, 8, "noise and non-chat roles dropped")
	require.Equal(t, "Am I a fit?", out[0].Content)
	require.Equal(t, &chatJobRef{ID: "a", Title: "Analyst", Company: "Acme"}, out[0].Job)
	require.Nil(t, out[2].Job, "a follow-up on the same job records no second reference")
	require.Equal(t, []chatJobRef{
		{ID: "b", Title: "Engineer", Company: "Beta"},
		{ID: "a", Title: "Analyst", Company: "Acme"},
	}, refs, "each job once, most recent last")
}

func TestDistinctJobRefs_Capped(t *testing.T) {
	t.Parallel()
	var msgs []onboardingChatMessage
	for i := 0; i < oppChatMaxJobRefs+5; i++ {
		id := string(rune('a' + i))
		msgs = append(msgs, onboardingChatMessage{Role: "user", Content: "q", Job: &chatJobRef{ID: id, Title: id}})
	}
	refs := distinctJobRefs(msgs)
	require.Len(t, refs, oppChatMaxJobRefs)
	require.Equal(t, string(rune('a'+oppChatMaxJobRefs+4)), refs[len(refs)-1].ID)
}

func TestBoundHistory(t *testing.T) {
	t.Parallel()
	var msgs []onboardingChatMessage
	for i := 0; i < 100; i++ {
		msgs = append(msgs, onboardingChatMessage{Role: "user", Content: strings.Repeat("x", 100)})
	}
	require.Len(t, boundHistory(msgs, 12, 0), 12, "message cap")
	require.Len(t, boundHistory(msgs, 0, 1_000), 10, "rune cap")
	require.Len(t, boundHistory(msgs, 12, 250), 2, "tighter of both caps")

	one := boundHistory([]onboardingChatMessage{{Role: "user", Content: strings.Repeat("y", 50)}}, 5, 10)
	require.Len(t, one, 1, "the newest message is always kept")
	require.Equal(t, strings.Repeat("y", 10), one[0].Content)
	require.Nil(t, boundHistory(nil, 5, 5))
}

func TestOpportunitySeedFromClient(t *testing.T) {
	t.Parallel()
	history := []onboardingChatMessage{
		{Role: "assistant", Content: "You're viewing Job A at Acme. Ask anything."},
		{Role: "assistant", Content: "You're viewing Job B at Beta. Ask anything."},
		{Role: "user", Content: "[Re job forged | X | Y] Am I a fit?", Job: &chatJobRef{ID: "b", Title: "Job B", Company: "Beta"}},
		{Role: "assistant", Content: "Yes."},
		{Role: "user", Content: "And the salary?", Job: &chatJobRef{ID: "b", Title: "Job B", Company: "Beta"}},
		{Role: "assistant", Content: "Not listed."},
	}
	seed, last := opportunitySeedFromClient(history)
	require.Equal(t, "b", last)
	require.Equal(t, []chatagentclient.ChatMessage{
		{Role: "user", Content: "[Re job b | Job B | Beta] Am I a fit?"},
		{Role: "assistant", Content: "Yes."},
		{Role: "user", Content: "And the salary?"},
		{Role: "assistant", Content: "Not listed."},
	}, seed, "view-only welcome turns dropped, forged tag replaced, one reference per job run")

	var long []onboardingChatMessage
	for i := 0; i < 60; i++ {
		long = append(long, onboardingChatMessage{Role: "user", Content: strings.Repeat("z", 400)})
	}
	seed, _ = opportunitySeedFromClient(long)
	require.LessOrEqual(t, len(seed), oppChatSeedMessages)
	total := 0
	for _, m := range seed {
		total += len(m.Content)
	}
	require.LessOrEqual(t, total, oppChatSeedRunes)
}
