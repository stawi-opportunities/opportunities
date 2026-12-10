package config

import (
	"os"
	"testing"

	fconfig "github.com/pitabwire/frame/v3/config"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/postreview"
)

func TestPostReviewModeratorContactIDs_IsACommaList(t *testing.T) {
	t.Setenv("POST_REVIEW_MODERATOR_CONTACT_IDS", "c1, c2,,c1")
	cfg, err := fconfig.FromEnv[CandidatesConfig]()
	require.NoError(t, err)
	require.Equal(t, []string{"c1", "c2"}, postreview.ContactIDs(cfg.PostReviewModeratorContactIDs))
}

func TestPostReviewModeratorContactIDs_DefaultsToNone(t *testing.T) {
	t.Setenv("POST_REVIEW_MODERATOR_CONTACT_IDS", "restored-after-test")
	require.NoError(t, os.Unsetenv("POST_REVIEW_MODERATOR_CONTACT_IDS"))
	cfg, err := fconfig.FromEnv[CandidatesConfig]()
	require.NoError(t, err)
	require.Empty(t, postreview.ContactIDs(cfg.PostReviewModeratorContactIDs))
}
