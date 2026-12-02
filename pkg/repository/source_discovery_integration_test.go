//go:build integration

package repository_test

import (
	"context"
	"testing"
	"time"

	"github.com/lib/pq"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/repository"
)

func discoveredSource(url, by string, st domain.SourceStatus, review domain.DiscoveryReview) *domain.Source {
	return &domain.Source{
		Type: domain.SourceAPI, BaseURL: url, Status: st, Kinds: pq.StringArray{"job"},
		DiscoveredBy: by, DiscoveryReview: review,
		DiscoveryEvidence: &domain.DiscoveryEvidence{
			Method: "ats", Platform: "workable", Tenant: "acme", SampledJobs: 4, AfricanJobs: 3,
			Countries: map[string]int{"KE": 2, "UG": 1}, RobotsAllowed: true, TermsVerdict: "not_found",
			DiscoveredAt: time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC),
		},
	}
}

func TestDiscoveredSource_EvidenceRoundTrips(t *testing.T) {
	g, _, ctx := setupCandidateDB(t)
	repo := repository.NewSourceRepository(func(context.Context, bool) *gorm.DB { return g })

	in := discoveredSource("https://apply.workable.com/acme", "ats:workable", domain.SourcePaused, domain.DiscoveryReviewPending)
	inserted, err := repo.InsertIfAbsent(ctx, in)
	require.NoError(t, err)
	require.True(t, inserted)

	row, err := repo.GetByTypeAndURL(ctx, domain.SourceAPI, in.BaseURL)
	require.NoError(t, err)
	require.Equal(t, "ats:workable", row.DiscoveredBy)
	require.Equal(t, domain.DiscoveryReviewPending, row.DiscoveryReview)
	require.NotNil(t, row.DiscoveryEvidence)
	require.Equal(t, map[string]int{"KE": 2, "UG": 1}, row.DiscoveryEvidence.Countries)
	require.Equal(t, 3, row.DiscoveryEvidence.AfricanJobs)
}

// ApproveDiscovered is a compare-and-set: only a paused source pending
// review is activated.
func TestApproveDiscovered_OnlyPausedPendingReview(t *testing.T) {
	g, _, ctx := setupCandidateDB(t)
	repo := repository.NewSourceRepository(func(context.Context, bool) *gorm.DB { return g })
	mk := func(url string, st domain.SourceStatus, review domain.DiscoveryReview) string {
		s := discoveredSource(url, "ats:workable", st, review)
		_, err := repo.InsertIfAbsent(ctx, s)
		require.NoError(t, err)
		return s.ID
	}
	proposed := mk("https://a.example.com", domain.SourcePaused, domain.DiscoveryReviewPending)
	stopped := mk("https://b.example.com", domain.SourceDisabled, domain.DiscoveryReviewPending)
	operatorPaused := mk("https://c.example.com", domain.SourcePaused, domain.DiscoveryReviewNone)

	at := time.Now().UTC().Truncate(time.Second)
	for id, want := range map[string]bool{proposed: true, stopped: false, operatorPaused: false} {
		ok, err := repo.ApproveDiscovered(ctx, id, "op-1", at)
		require.NoError(t, err)
		require.Equal(t, want, ok, id)
	}
	row, err := repo.GetByID(ctx, proposed)
	require.NoError(t, err)
	require.Equal(t, domain.SourceActive, row.Status)
	require.Equal(t, domain.DiscoveryReviewAccepted, row.DiscoveryReview)
	require.Equal(t, "op-1", row.ApprovedBy)
	require.NotNil(t, row.ApprovedAt)

	row, err = repo.GetByID(ctx, stopped)
	require.NoError(t, err)
	require.Equal(t, domain.SourceDisabled, row.Status, "a stopped source is not revived")
}

// Every operator decision on a discovered source ends its pending review;
// a source with no review keeps none.
func TestOperatorDecisionsEndThePendingReview(t *testing.T) {
	g, _, ctx := setupCandidateDB(t)
	repo := repository.NewSourceRepository(func(context.Context, bool) *gorm.DB { return g })
	at := time.Now().UTC()

	cases := []struct {
		name   string
		review domain.DiscoveryReview
		status domain.SourceStatus
		act    func(id string) error
		want   domain.DiscoveryReview
	}{
		{"resume accepts", domain.DiscoveryReviewPending, domain.SourcePaused,
			func(id string) error { return repo.EnableSource(ctx, id) }, domain.DiscoveryReviewAccepted},
		{"stop dismisses", domain.DiscoveryReviewPending, domain.SourcePaused,
			func(id string) error { return repo.StopSource(ctx, id, "op", at) }, domain.DiscoveryReviewDismissed},
		{"reject dismisses", domain.DiscoveryReviewPending, domain.SourcePending,
			func(id string) error { return repo.Reject(ctx, id, "not a job board") }, domain.DiscoveryReviewDismissed},
		{"verified approve accepts", domain.DiscoveryReviewPending, domain.SourceVerified,
			func(id string) error { return repo.Approve(ctx, id, "op", at) }, domain.DiscoveryReviewAccepted},
		{"pause keeps pending", domain.DiscoveryReviewPending, domain.SourceActive,
			func(id string) error { return repo.PauseSource(ctx, id) }, domain.DiscoveryReviewPending},
		{"no review stays none", domain.DiscoveryReviewNone, domain.SourcePaused,
			func(id string) error { return repo.EnableSource(ctx, id) }, domain.DiscoveryReviewNone},
		{"a decided review is not reopened", domain.DiscoveryReviewDismissed, domain.SourcePaused,
			func(id string) error { return repo.EnableSource(ctx, id) }, domain.DiscoveryReviewDismissed},
	}
	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := discoveredSource("https://case"+string(rune('a'+i))+".example.com", "sitemap_jsonld", tc.status, tc.review)
			_, err := repo.InsertIfAbsent(ctx, s)
			require.NoError(t, err)
			require.NoError(t, tc.act(s.ID))
			row, err := repo.GetByID(ctx, s.ID)
			require.NoError(t, err)
			require.Equal(t, tc.want, row.DiscoveryReview)
		})
	}
}

func TestListDiscoveryQueueAndReviewFilters(t *testing.T) {
	g, _, ctx := setupCandidateDB(t)
	repo := repository.NewSourceRepository(func(context.Context, bool) *gorm.DB { return g })
	ins := func(url, by string, st domain.SourceStatus, review domain.DiscoveryReview) string {
		s := discoveredSource(url, by, st, review)
		_, err := repo.InsertIfAbsent(ctx, s)
		require.NoError(t, err)
		return s.ID
	}
	workable := ins("https://apply.workable.com/acme", "ats:workable", domain.SourcePaused, domain.DiscoveryReviewPending)
	breezy := ins("https://acme.breezy.hr", "ats:breezy", domain.SourcePaused, domain.DiscoveryReviewPending)
	sitemap := ins("https://careers.example.co.ke", "sitemap_jsonld", domain.SourcePaused, domain.DiscoveryReviewPending)
	verifying := ins("https://verifying.example.com", "", domain.SourceVerifying, domain.DiscoveryReviewNone)
	ins("https://accepted.example.com", "ats:workable", domain.SourceActive, domain.DiscoveryReviewAccepted)
	ins("https://operator-paused.example.com", "", domain.SourcePaused, domain.DiscoveryReviewNone)

	queue, err := repo.ListDiscoveryQueue(ctx, []domain.SourceStatus{domain.SourcePending, domain.SourceVerifying}, 50)
	require.NoError(t, err)
	var ids []string
	for _, s := range queue {
		ids = append(ids, s.ID)
	}
	require.ElementsMatch(t, []string{workable, breezy, sitemap, verifying}, ids)

	cases := []struct {
		name string
		f    repository.ListFilter
		want []string
	}{
		{"pending review", repository.ListFilter{Review: domain.DiscoveryReviewPending}, []string{workable, breezy, sitemap}},
		{"ats prefix", repository.ListFilter{Review: domain.DiscoveryReviewPending, DiscoveredBy: "ats:"}, []string{workable, breezy}},
		{"exact method", repository.ListFilter{DiscoveredBy: "sitemap_jsonld"}, []string{sitemap}},
		{"wildcards are literal", repository.ListFilter{DiscoveredBy: "%:"}, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rows, total, err := repo.ListWithFilters(ctx, tc.f)
			require.NoError(t, err)
			var got []string
			for _, s := range rows {
				got = append(got, s.ID)
			}
			require.ElementsMatch(t, tc.want, got)
			require.Equal(t, int64(len(tc.want)), total)
		})
	}
}

// Discovery evidence read off third-party pages is stored with http(s)
// URLs only: the admin UI renders them as links.
func TestInsertIfAbsent_StoresOnlyHTTPEvidenceURLs(t *testing.T) {
	g, _, ctx := setupCandidateDB(t)
	repo := repository.NewSourceRepository(func(context.Context, bool) *gorm.DB { return g })
	cases := []struct {
		name      string
		terms     string
		samples   []string
		wantTerms string
		wantURLs  []string
	}{
		{"javascript terms", "javascript:alert(1)", nil, "", nil},
		{"mixed-case data terms", "DaTa:text/html,<script>x</script>", nil, "", nil},
		{"protocol-relative terms", "//evil.example.com/terms", nil, "", nil},
		{"https kept, scheme and host lowercased", "HTTPS://Acme.co.KE/terms", []string{"vbscript:x", "http://acme.co.ke/jobs/1"},
			"https://acme.co.ke/terms", []string{"http://acme.co.ke/jobs/1"}},
	}
	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := discoveredSource("https://xss"+string(rune('a'+i))+".example.com", "sitemap_jsonld", domain.SourcePaused, domain.DiscoveryReviewPending)
			s.DiscoveryEvidence.TermsURL = tc.terms
			s.DiscoveryEvidence.SampleURLs = tc.samples
			_, err := repo.InsertIfAbsent(ctx, s)
			require.NoError(t, err)
			row, err := repo.GetByID(ctx, s.ID)
			require.NoError(t, err)
			require.Equal(t, tc.wantTerms, row.DiscoveryEvidence.TermsURL)
			require.Equal(t, tc.wantURLs, row.DiscoveryEvidence.SampleURLs)
		})
	}
}
