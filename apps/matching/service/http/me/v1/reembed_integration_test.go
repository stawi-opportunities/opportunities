//go:build integration

package v1_test

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	meV1 "github.com/stawi-opportunities/opportunities/apps/matching/service/http/me/v1"
	"github.com/stawi-opportunities/opportunities/pkg/chatagentclient"
	"github.com/stawi-opportunities/opportunities/pkg/chatfix"
	"github.com/stawi-opportunities/opportunities/pkg/matching"
	"github.com/stawi-opportunities/opportunities/pkg/placement"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

// recordingEmbedder returns a fixed vector and records what it embedded.
type recordingEmbedder struct {
	mu    sync.Mutex
	texts []string
}

func (e *recordingEmbedder) Embed(_ context.Context, text string) ([]float32, error) {
	e.mu.Lock()
	e.texts = append(e.texts, text)
	e.mu.Unlock()
	v := make([]float32, 1024)
	v[0] = 1
	return v, nil
}

// The full repair path with the real re-embed: chatfix resets a persona
// that held a listing, the outbox worker rebuilds it, and the rebuilt
// persona still has no CV, so the seeker is asked for one.
func TestReembed_AfterChatfixKeepsTheNoCVPlaceholder(t *testing.T) {
	ctx := context.Background()
	sqlDB := testhelpers.PostgresContainer(t, ctx)
	g, err := gorm.Open(postgres.New(postgres.Config{Conn: sqlDB}), &gorm.Config{})
	require.NoError(t, err)
	dbFn := func(ctx context.Context, _ bool) *gorm.DB { return g.WithContext(ctx) }

	listing := chatagentclient.ListingDocMarker + "\nTitle: Senior Accountant\n\nDescription:\nCPA, IFRS, five years of audit experience at a university hospital."
	qual := "## Qualifications\n" + listing
	persona := "# Matching persona v1\nUnified document for opportunity matching: intent + preferences + CV.\n\n" +
		"## Match headline\nAnalyst\n\n## Preferences (what they want)\nTarget role: Analyst\n\n" + qual
	seed := func(id, draft string) {
		require.NoError(t, g.Exec(`INSERT INTO candidate_profiles (id, profile_id, onboarding_draft) VALUES (?, ?, ?::jsonb)`,
			id, "p_"+id, draft).Error)
		require.NoError(t, g.Exec(`INSERT INTO candidate_placement_profiles (candidate_id, summary_text, qualifications_text)
			VALUES (?, ?, ?)`, id, persona, qual).Error)
		require.NoError(t, g.Exec(`INSERT INTO candidate_match_indexes (candidate_id, embedding)
			VALUES (?, ('[' || array_to_string(array_fill(0.5::float8, ARRAY[1024]), ',') || ']')::vector)`, id).Error)
	}
	draft, _ := json.Marshal(map[string]any{"step": 1, "fields": map[string]any{
		"target_job_title": "Analyst", "preferred_countries": []string{"KE"}, "extra_info": listing,
	}})
	seed("cand_title", string(draft))
	seed("cand_empty", `{"step":1,"fields":{}}`)

	rep, err := chatfix.Run(ctx, g)
	require.NoError(t, err)
	require.Equal(t, 2, rep.Placements)

	embedder := &recordingEmbedder{}
	svc := &placement.Service{
		Store:    placement.NewGormStore(dbFn),
		Index:    matching.NewIndexStore(sqlDB),
		Embedder: embedder,
	}
	deps := &meV1.Deps{DB: sqlDB, Placement: svc}
	worker := &placement.ReembedWorker{DB: dbFn, Reembed: func(ctx context.Context, id string) error {
		return meV1.ReembedCandidate(ctx, deps, id)
	}}
	n, err := worker.DrainDue(ctx, 10)
	require.NoError(t, err)
	require.Equal(t, 2, n)

	// Rebuilt from real data: the role, no CV.
	doc, err := svc.Store.Get(ctx, "cand_title")
	require.NoError(t, err)
	require.NotNil(t, doc)
	require.Equal(t, "## Qualifications\n(CV not yet provided)", doc.QualificationsText, "no persona or listing stored as the CV")
	require.NotContains(t, doc.Missing, "capabilities", "a role title is enough to match on: no CV demanded")
	require.NotContains(t, doc.SummaryText, "CPA, IFRS")
	require.Contains(t, doc.SummaryText, "Target role: Analyst")
	idx, err := matching.NewIndexStore(sqlDB).Get(ctx, "cand_title")
	require.NoError(t, err)
	require.Equal(t, float32(1), idx.Embedding[0], "re-embedded")
	require.Len(t, embedder.texts, 1, "only the candidate with material is embedded")
	require.True(t, strings.HasPrefix(embedder.texts[0], matching.SeekerQueryInstruction),
		"the vector is the seeker match query, not the persona: %q", embedder.texts[0])
	require.Contains(t, embedder.texts[0], "Analyst")
	require.NotContains(t, embedder.texts[0], "Matching persona")

	// Nothing to embed: the stale vector is removed, not kept matching.
	_, err = matching.NewIndexStore(sqlDB).Get(ctx, "cand_empty")
	require.ErrorIs(t, err, matching.ErrNotFound)
	empty, err := svc.Store.Get(ctx, "cand_empty")
	require.NoError(t, err)
	require.Equal(t, "## Qualifications\n(CV not yet provided)", empty.QualificationsText)
}
