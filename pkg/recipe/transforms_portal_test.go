package recipe

import (
	"encoding/base64"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The link the MIFOTRA portal opens an advert with: its own page decodes
// q (base64 JSON) and shows the open advert whose id matches.
func TestIDQueryLink(t *testing.T) {
	assert.Empty(t, idQueryLink(" "))
	link := idQueryLink("2611000331")
	require.True(t, strings.HasPrefix(link, "/?q="))
	q, err := url.ParseQuery(strings.TrimPrefix(link, "/?"))
	require.NoError(t, err)
	raw, err := base64.StdEncoding.DecodeString(q.Get("q"))
	require.NoError(t, err)
	assert.JSONEq(t, `{"id":"2611000331"}`, string(raw))
}
