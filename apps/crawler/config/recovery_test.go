package config

import (
	"testing"

	"github.com/caarlos0/env/v11"
	"github.com/stretchr/testify/require"
)

// The one-time auto-pause recovery ran with v8.3.27/v8.3.28; it never
// resumes a source twice, so it cannot help after a later outage. It is off
// unless an operator turns it on (AUTO_PAUSE_RECOVERY_ENABLED=true).
func TestAutoPauseRecoveryIsOffByDefault(t *testing.T) {
	t.Setenv("AUTO_PAUSE_RECOVERY_ENABLED", "")
	cfg, err := env.ParseAs[CrawlerConfig]()
	require.NoError(t, err)
	require.False(t, cfg.AutoPauseRecoveryEnabled)

	t.Setenv("AUTO_PAUSE_RECOVERY_ENABLED", "true")
	cfg, err = env.ParseAs[CrawlerConfig]()
	require.NoError(t, err)
	require.True(t, cfg.AutoPauseRecoveryEnabled)
}
