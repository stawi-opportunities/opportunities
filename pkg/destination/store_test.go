package destination

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestBoardApplyURL_IsRecordedOnceAndKept(t *testing.T) {
	held := &destinationAttr{BoardApplyURL: "https://board.example/1", Fields: map[string]string{FieldApplyURL: fromDestination}}
	legacy := &destinationAttr{Fields: map[string]string{FieldApplyURL: fromDestination}}
	notHeld := &destinationAttr{BoardApplyURL: "https://stale.example/1", Fields: map[string]string{FieldApplyURL: fromListing}}
	row := opportunityRow{ApplyURL: "https://current.example/1"}
	cases := []struct {
		name string
		prev *destinationAttr
		want string
	}{
		{"first merge records the current apply URL", nil, "https://current.example/1"},
		{"a later merge keeps the recorded one", held, "https://board.example/1"},
		{"a hold recorded before the field records none", legacy, ""},
		{"no hold: the current apply URL is the board's", notHeld, "https://current.example/1"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, boardApplyURL(row, tc.prev))
		})
	}
}

func TestRestoreApplyURL_PrefersThePreEnrichmentURLWhileABoardSendsIt(t *testing.T) {
	cases := []struct {
		name     string
		recorded string
		listing  []string
		want     string
	}{
		{"recorded and still sent", "https://a.example/1", []string{"https://b.example/1", "https://a.example/1"}, "https://a.example/1"},
		{"recorded but no board sends it any more", "https://a.example/1", []string{"https://b.example/1"}, "https://b.example/1"},
		{"recorded, lineage unknown", "https://a.example/1", nil, "https://a.example/1"},
		{"not recorded: newest lineage", "", []string{"https://b.example/1", "https://a.example/1"}, "https://b.example/1"},
		{"nothing known", "", nil, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, restoreApplyURL(&destinationAttr{BoardApplyURL: tc.recorded}, tc.listing))
		})
	}
}
