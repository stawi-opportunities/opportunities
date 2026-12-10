package config_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/apps/worker/config"
	"github.com/stawi-opportunities/opportunities/pkg/postreview"
)

func TestLoad_PostReviewModeratorContactIDsIsACommaList(t *testing.T) {
	t.Setenv("POST_REVIEW_MODERATOR_CONTACT_IDS", "c1, c2,,c1")
	cfg, err := config.Load()
	require.NoError(t, err)
	require.Equal(t, []string{"c1", "c2"}, postreview.ContactIDs(cfg.PostReviewModeratorContactIDs))
}

func TestLoad_PostReviewModeratorContactIDsDefaultsToNone(t *testing.T) {
	cfg, err := config.Load()
	require.NoError(t, err)
	require.Empty(t, postreview.ContactIDs(cfg.PostReviewModeratorContactIDs))
}
