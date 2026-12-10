package catalogfix

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestRepairAttributes(t *testing.T) {
	patch, before, err := repairAttributes([]byte(`{"description":"Weâ€™re","skills":["Auditâ€™s","ISO",3],"remote":true,"title":"Chef"}`))
	require.NoError(t, err)
	require.Equal(t, map[string]any{"description": "We’re", "skills": []any{"Audit’s", "ISO", float64(3)}}, patch)
	require.Equal(t, map[string]any{"description": "Weâ€™re", "skills": []any{"Auditâ€™s", "ISO", float64(3)}}, before)

	// Attributes that are not an object (never written by ingest) are left
	// alone rather than failing the fixture.
	for _, raw := range []string{`["x"]`, `"Weâ€™re"`, ``} {
		patch, before, err := repairAttributes([]byte(raw))
		require.NoError(t, err, raw)
		require.Empty(t, patch, raw)
		require.Empty(t, before, raw)
	}
}
