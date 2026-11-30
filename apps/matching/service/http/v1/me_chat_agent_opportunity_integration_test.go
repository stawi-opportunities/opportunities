//go:build integration

package v1_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	v1 "github.com/stawi-opportunities/opportunities/apps/matching/service/http/v1"
	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
	"github.com/stawi-opportunities/opportunities/pkg/repository"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

// Job side-chat against the real draft store: browsing and engaging with
// listings leaves no listing data in the seeker's stored draft.
func TestOpportunityChat_DraftKeepsNoJobData(t *testing.T) {
	ctx := context.Background()
	db := testhelpers.PostgresContainer(t, ctx)
	g, err := gorm.Open(postgres.New(postgres.Config{Conn: db}), &gorm.Config{})
	require.NoError(t, err)
	repo := repository.NewCandidateRepository(func(ctx context.Context, _ bool) *gorm.DB { return g.WithContext(ctx) })

	const cand = "cand_chat_1" // chatPOST's X-Candidate-ID
	cv := `{"step":1,"fields":{"extra_info":"CURRICULUM VITAE\nJane Doe\nEXPERIENCE\nAnalyst 2019-2024"},` +
		`"messages":[{"role":"assistant","content":"What role?"},{"role":"user","content":"Analyst"}]}`
	require.NoError(t, repo.SetOnboardingDraft(ctx, cand, []byte(cv)))

	agent := newFakeChatAgent(t)
	h := httpmw.NewCandidateAuth(nil)(v1.MeChatAgentHandler(&v1.MeChatAgentDeps{Client: agent.client(), Drafts: repo}))

	// Viewing jobs 1 and 3 sends nothing; the seeker writes about job 2 twice.
	out := oppTurn(t, h, listingBody("opp_2", "Data Analyst", "Beta Ltd", secondJobBody, "Am I a fit?"))
	require.Len(t, out.JobRefs, 1)
	out = oppTurn(t, h, listingBody("opp_2", "Data Analyst", "Beta Ltd", secondJobBody, "Help me apply"))
	require.Len(t, out.JobRefs, 1, "the same job engaged twice is one reference")

	after, err := repo.GetOnboardingDraft(ctx, cand)
	require.NoError(t, err)
	for _, s := range []string{secondJobBody, "opp_2", "Data Analyst", "CURRENT LISTING", "Am I a fit?"} {
		require.NotContains(t, string(after), s)
	}
	require.Contains(t, string(after), "CURRICULUM VITAE", "the CV survives side-chat turns")
	require.Contains(t, string(after), `"content": "Analyst"`, "the intake transcript survives")
}
