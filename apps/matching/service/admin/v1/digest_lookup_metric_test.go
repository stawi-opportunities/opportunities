package v1

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/matching"
	"github.com/stawi-opportunities/opportunities/pkg/telemetry"
)

// The matches digest counts lookup_failed{path=matches_digest} only when the
// vote lookup itself failed, not for any other list error.
func TestMatchesDigest_CountsOnlyFeedbackLookupFailures(t *testing.T) {
	var counted []string
	prev := recordFeedbackLookupFailed
	recordFeedbackLookupFailed = func(path string) { counted = append(counted, path) }
	t.Cleanup(func() { recordFeedbackLookupFailed = prev })
	_, svc := newAdminSvc(t)
	run := func(listErr error) {
		t.Helper()
		handler := MatchesWeeklyDigestHandler(MatchesWeeklyDigestDeps{
			Svc:            svc,
			Active:         &fakeActiveLister{members: []DigestAudienceMember{entitled("cnd_1")}},
			Index:          &fakeIndexReader{byID: map[string]*matching.CandidateIndex{"cnd_1": embedIdx("cnd_1")}},
			Unseen:         &fakeUnseenSource{listErr: listErr},
			DefaultCadence: "weekly",
			WeeklyWeekday:  time.Monday,
			Location:       time.UTC,
		})
		handler(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/_admin/matches/weekly_digest", nil))
	}
	run(errors.New("connection reset"))
	require.Empty(t, counted, "an unrelated list error is not a lookup failure")
	run(fmt.Errorf("%w: %w", matching.ErrFeedbackLookup, errors.New("db down")))
	require.Equal(t, []string{telemetry.FeedbackPathMatchesDigest}, counted)
}
