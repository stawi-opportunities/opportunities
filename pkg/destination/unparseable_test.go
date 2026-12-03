package destination

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// deepHTML nests more elements than the HTML parser's open-element limit,
// so goquery.NewDocumentFromReader returns an error for it.
func deepHTML() string {
	return "<html><body>" + strings.Repeat("<div>", 600) + "Senior Backend Engineer" + strings.Repeat("</div>", 600) + "</body></html>"
}

func TestParseDoc_UnparseableHTMLYieldsAnEmptyDocument(t *testing.T) {
	p := &Page{URL: boardURL, Status: 200, Body: []byte(deepHTML())}
	d := parseDoc(p)
	require.Nil(t, d.q)
	require.Empty(t, d.text)
	require.Empty(t, d.title())
	require.Empty(t, detectTrap(p, d))
	cands, loginOnly := applyCandidates(d, RegistrableDomain(boardURL))
	require.Empty(t, cands)
	require.False(t, loginOnly)
	require.Nil(t, fromMicrodata(d))
}

func TestEnrich_UnparseableBoardAndDestinationPages(t *testing.T) {
	t.Run("board page", func(t *testing.T) {
		d := newRoutedDoer()
		d.handle("www.board.example", site{"/job/senior-backend-engineer": page(deepHTML())})
		res, err := newTestEnricher(d, nil, EnricherConfig{}).Enrich(context.Background(), listing())
		require.NoError(t, err)
		require.Equal(t, OutcomeNoDestination, res.Outcome)
	})
	t.Run("destination page", func(t *testing.T) {
		d := newRoutedDoer()
		boardTo(d, "https://careers.acme-pay.example/jobs/42")
		d.handle("careers.acme-pay.example", site{"/jobs/42": page(deepHTML())})
		res, err := newTestEnricher(d, nil, EnricherConfig{}).Enrich(context.Background(), listing())
		require.NoError(t, err)
		require.Equal(t, OutcomeNoContent, res.Outcome)
	})
}

func TestRunner_SafeEnrichTurnsAPanicIntoAnOutcome(t *testing.T) {
	r := &Runner{} // nil enricher: Enrich panics on the nil receiver
	out, err := r.safeEnrich(context.Background(), listing())
	require.NoError(t, err)
	require.Equal(t, OutcomeUnreachable, out.Outcome)
	require.Equal(t, "panic", out.Reason)
	require.False(t, out.FetchedAt.IsZero())
}
