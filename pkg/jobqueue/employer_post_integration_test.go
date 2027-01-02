//go:build integration

package jobqueue_test

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/rs/xid"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
	eventsv1 "github.com/stawi-opportunities/opportunities/pkg/events/v1"
	"github.com/stawi-opportunities/opportunities/pkg/jobqueue"
	"github.com/stawi-opportunities/opportunities/pkg/postreview"
)

// postDB is the product catalog with the employer-listing tables.
type postDB struct {
	*dualDB
}

func newPostDB(t *testing.T, trust *int) *postDB {
	t.Helper()
	d := newDualDB(t)
	require.NoError(t, d.product.AutoMigrate(&jobqueue.EmployerListingRecord{}, &postreview.NoticeRecord{}))
	if trust != nil {
		d.store = d.store.WithPostTrustedAfterApprovals(*trust)
	}
	return &postDB{d}
}

func intp(n int) *int { return &n }

func newPost(poster string) eventsv1.EmployerListingV1 {
	return eventsv1.EmployerListingV1{
		JobID: xid.New().String(), TenantID: "t", PartitionID: "p", Revision: 1, Listed: true,
		Title: "House help needed", Description: "Cooking and cleaning for a family of four in Kilimani.",
		Location: "Nairobi", ApplyURLTemplate: "https://stawi.test/jobs/{slug}/",
		PublishedAt: time.Now().UTC().Format(time.RFC3339),
		Post: &eventsv1.PostListingV1{
			PosterProfileID: poster, Occupation: "House help", Country: "ke", City: "Nairobi",
			PayMin: 12000, PayMax: 15000, PayCurrency: "KES", PayPeriod: eventsv1.PayPeriodMonth,
			EmploymentType: "full_time", StartDate: "2026-12-10",
			ExpiresAt:   time.Now().UTC().Add(21 * 24 * time.Hour).Format(time.RFC3339),
			ContentHash: "h1",
		},
	}
}

// next is l's following revision.
func next(l eventsv1.EmployerListingV1) eventsv1.EmployerListingV1 {
	l.Revision++
	p := *l.Post
	l.Post = &p
	return l
}

func (d *postDB) apply(t *testing.T, l eventsv1.EmployerListingV1) jobqueue.EmployerListingResult {
	t.Helper()
	res, err := d.store.ApplyEmployerListing(d.ctx, l)
	require.NoError(t, err)
	require.True(t, res.Applied)
	return res
}

type listingRow struct {
	Slug          string
	IssuingEntity *string
	Hidden        bool
	HiddenReason  *string
	Country       *string
	City          *string
	Currency      *string
	AmountMin     *float64
	AmountMax     *float64
	Deadline      *time.Time
	Employment    *string `gorm:"column:employment_type"`
	Attributes    json.RawMessage
}

func (d *postDB) row(t *testing.T, id string) listingRow {
	t.Helper()
	var r listingRow
	require.NoError(t, d.product.Raw(`SELECT slug, issuing_entity, hidden, hidden_reason, country, city, currency, amount_min, amount_max,
		deadline, employment_type, attributes FROM opportunities WHERE canonical_id = ?`, id).Scan(&r).Error)
	require.NotEmpty(t, r.Slug, "listing %s exists", id)
	return r
}

func (r listingRow) reason() string {
	if r.HiddenReason == nil {
		return ""
	}
	return *r.HiddenReason
}

func (d *postDB) record(t *testing.T, id string) jobqueue.EmployerListingRecord {
	t.Helper()
	var rec jobqueue.EmployerListingRecord
	require.NoError(t, d.product.Where("job_id = ?", id).First(&rec).Error)
	return rec
}

func (d *postDB) approve(t *testing.T, id string) {
	t.Helper()
	require.NoError(t, d.product.Exec(`UPDATE opportunities SET hidden = false, hidden_reason = NULL WHERE canonical_id = ?`, id).Error)
	require.NoError(t, d.store.MarkEmployerListingApproved(d.ctx, id))
}

func (d *postDB) moderatorHide(t *testing.T, id string) {
	t.Helper()
	require.NoError(t, d.product.Exec(`UPDATE opportunities SET hidden = true, hidden_reason = 'operator_removed' WHERE canonical_id = ?`, id).Error)
}

// approvedPost publishes a post for poster and has a moderator approve it.
func (d *postDB) approvedPost(t *testing.T, poster string) eventsv1.EmployerListingV1 {
	t.Helper()
	l := newPost(poster)
	d.apply(t, l)
	d.approve(t, l.JobID)
	return l
}

func TestApplyEmployerListing_PostVisibility(t *testing.T) {
	cases := []struct {
		name       string
		trust      *int
		arrange    func(t *testing.T, d *postDB, poster string)
		hold       string
		wantHidden bool
		wantReason string
	}{
		{name: "new poster is held for review", wantHidden: true, wantReason: jobqueue.PostReviewHiddenReason},
		{
			name: "a poster with an approved post publishes at once", trust: intp(1),
			arrange: func(t *testing.T, d *postDB, poster string) { d.approvedPost(t, poster) },
		},
		{
			name:    "the default threshold is one approval",
			arrange: func(t *testing.T, d *postDB, poster string) { d.approvedPost(t, poster) },
		},
		{
			name: "threshold 0 holds every new post", trust: intp(0),
			arrange: func(t *testing.T, d *postDB, poster string) {
				d.approvedPost(t, poster)
				d.approvedPost(t, poster)
			},
			wantHidden: true, wantReason: jobqueue.PostReviewHiddenReason,
		},
		{
			name: "threshold 2 needs two approvals", trust: intp(2),
			arrange:    func(t *testing.T, d *postDB, poster string) { d.approvedPost(t, poster) },
			wantHidden: true, wantReason: jobqueue.PostReviewHiddenReason,
		},
		{
			name: "a removed post makes the poster untrusted",
			arrange: func(t *testing.T, d *postDB, poster string) {
				d.approvedPost(t, poster)
				d.moderatorHide(t, d.approvedPost(t, poster).JobID)
			},
			wantHidden: true, wantReason: jobqueue.PostReviewHiddenReason,
		},
		{
			name: "a poster's own closed post does not count against them",
			arrange: func(t *testing.T, d *postDB, poster string) {
				closed := next(d.approvedPost(t, poster))
				closed.Listed, closed.Reason = false, "closed"
				d.apply(t, closed)
			},
		},
		{
			name:    "a content hold applies even to a trusted poster",
			arrange: func(t *testing.T, d *postDB, poster string) { d.approvedPost(t, poster) },
			hold:    "fee", wantHidden: true, wantReason: jobqueue.HeldHiddenReason("fee"),
		},
		{
			name: "a content hold on an untrusted poster names the scam reason", hold: "mlm",
			wantHidden: true, wantReason: jobqueue.HeldHiddenReason("mlm"),
		},
		{
			name:    "a discriminatory hold applies even to a trusted poster",
			arrange: func(t *testing.T, d *postDB, poster string) { d.approvedPost(t, poster) },
			hold:    "gender", wantHidden: true, wantReason: jobqueue.HeldHiddenReason("gender"),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := newPostDB(t, tc.trust)
			poster := "poster-" + xid.New().String()
			if tc.arrange != nil {
				tc.arrange(t, d, poster)
			}
			l := newPost(poster)
			l.Post.HoldReason = tc.hold

			res := d.apply(t, l)

			row := d.row(t, l.JobID)
			require.Equal(t, tc.wantHidden, row.Hidden)
			require.Equal(t, tc.wantReason, row.reason())
			require.Equal(t, !tc.wantHidden, res.Visible)
		})
	}
}

func TestApplyEmployerListing_PostRevisions(t *testing.T) {
	t.Run("a moderator's removal survives republishing", func(t *testing.T) {
		d := newPostDB(t, intp(1))
		l := d.approvedPost(t, "p1")
		d.moderatorHide(t, l.JobID)
		res := d.apply(t, next(l))
		require.False(t, res.Visible)
		require.Equal(t, "operator_removed", d.row(t, l.JobID).reason())
	})
	t.Run("an approved post stays visible when edited without a hold", func(t *testing.T) {
		d := newPostDB(t, intp(1))
		l := next(d.approvedPost(t, "p2"))
		l.Post.ContentHash = "h2"
		l.Title = "House help wanted"
		require.True(t, d.apply(t, l).Visible)
	})
	t.Run("a content change that trips a hold re-holds an approved post", func(t *testing.T) {
		d := newPostDB(t, intp(1))
		l := next(d.approvedPost(t, "p3"))
		l.Post.ContentHash, l.Post.HoldReason = "h2", "fee"
		require.False(t, d.apply(t, l).Visible)
		require.Equal(t, jobqueue.HeldHiddenReason("fee"), d.row(t, l.JobID).reason())
	})
	t.Run("an unchanged post a moderator approved despite a hold stays visible", func(t *testing.T) {
		d := newPostDB(t, intp(1))
		l := newPost("p4")
		l.Post.HoldReason = "phone_only"
		d.apply(t, l)
		d.approve(t, l.JobID)
		require.True(t, d.apply(t, next(l)).Visible)
	})
	t.Run("editing out the text a scam hold caught does not release it", func(t *testing.T) {
		d := newPostDB(t, intp(1))
		d.approvedPost(t, "p7") // the poster is trusted
		l := newPost("p7")
		l.Post.HoldReason = "fee"
		d.apply(t, l)
		edited := next(l)
		edited.Post.ContentHash, edited.Post.HoldReason = "clean", ""
		require.False(t, d.apply(t, edited).Visible, "only a moderator releases a scam hold")
		require.Equal(t, jobqueue.HeldHiddenReason("fee"), d.row(t, l.JobID).reason())
	})
	t.Run("a held post stays held through a republish", func(t *testing.T) {
		d := newPostDB(t, intp(1))
		l := newPost("p5")
		d.apply(t, l)
		require.False(t, d.apply(t, next(l)).Visible)
		require.Equal(t, jobqueue.PostReviewHiddenReason, d.row(t, l.JobID).reason())
	})
	t.Run("a held post closed and renewed is still held", func(t *testing.T) {
		d := newPostDB(t, intp(1))
		l := newPost("p6")
		d.apply(t, l)
		closed := next(l)
		closed.Listed, closed.Reason = false, "closed"
		d.apply(t, closed)
		require.Equal(t, jobqueue.PostReviewHiddenReason, d.row(t, l.JobID).reason(), "the hold outlives the close")
		renewed := next(closed)
		renewed.Listed, renewed.Reason = true, ""
		require.False(t, d.apply(t, renewed).Visible)
		require.Equal(t, jobqueue.PostReviewHiddenReason, d.row(t, l.JobID).reason())
	})
	t.Run("expiry hides with its own reason and a renewal shows it again", func(t *testing.T) {
		d := newPostDB(t, intp(1))
		l := d.approvedPost(t, "p7")
		expired := next(l)
		expired.Listed, expired.Reason = false, "expired"
		res := d.apply(t, expired)
		require.False(t, res.Visible)
		require.Equal(t, jobqueue.HiddenEmployerExpired, d.row(t, l.JobID).reason())
		require.False(t, d.record(t, l.JobID).EmbedPending, "an unlisted revision is not embedded")
		renewed := next(expired)
		renewed.Listed, renewed.Reason = true, ""
		require.True(t, d.apply(t, renewed).Visible)
	})
}

func TestApplyEmployerListing_PostColumns(t *testing.T) {
	d := newPostDB(t, intp(1))
	l := newPost("poster-cols")
	d.apply(t, l)

	row := d.row(t, l.JobID)
	require.Equal(t, "KE", *row.Country)
	require.Equal(t, "Nairobi", *row.City)
	require.Equal(t, "KES", *row.Currency)
	require.InDelta(t, 12000, *row.AmountMin, 0.001)
	require.InDelta(t, 15000, *row.AmountMax, 0.001)
	require.Equal(t, "full_time", *row.Employment)
	require.NotNil(t, row.Deadline)
	var attrs map[string]any
	require.NoError(t, json.Unmarshal(row.Attributes, &attrs))
	require.Equal(t, "stawi_post", attrs["apply_channel"])
	require.Equal(t, false, attrs["employer_verified"])
	require.Equal(t, "household", attrs["poster"])
	require.Equal(t, "month", attrs["salary_period"])
	require.Equal(t, "House help", attrs["occupation"])
	require.Equal(t, "2026-12-10", attrs["start_date"])
	require.NotContains(t, attrs, "contact_method", "posts carry no contact details")
	require.Equal(t, []any{"domestic-work"}, attrs["categories"], "the occupation classifies the post")

	rec := d.record(t, l.JobID)
	require.Equal(t, "poster-cols", rec.PosterProfileID)

	// A business post, pay removed: the stale pay attributes go.
	edit := next(l)
	edit.EmployerName = "Mama Mboga Shop"
	edit.Post.PayMin, edit.Post.PayMax, edit.Post.PayPeriod = 0, 0, ""
	d.apply(t, edit)
	row = d.row(t, l.JobID)
	require.Nil(t, row.Currency)
	require.Nil(t, row.AmountMax)
	attrs = nil
	require.NoError(t, json.Unmarshal(row.Attributes, &attrs))
	require.Equal(t, "business", attrs["poster"])
	require.NotContains(t, attrs, "salary_period")
}

func TestApplyEmployerListing_RejectsInvalidPosts(t *testing.T) {
	cases := map[string]func(p *eventsv1.PostListingV1){
		"no poster":          func(p *eventsv1.PostListingV1) { p.PosterProfileID = "" },
		"expiry not RFC3339": func(p *eventsv1.PostListingV1) { p.ExpiresAt = "2026-12-31" },
	}
	d := newPostDB(t, intp(1))
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			l := newPost("p")
			mutate(l.Post)
			_, err := d.store.ApplyEmployerListing(d.ctx, l)
			require.ErrorIs(t, err, jobqueue.ErrInvalidEmployerListing)
		})
	}
}

func TestApplyEmployerListing_HireJobKeepsItsBehaviour(t *testing.T) {
	d := newPostDB(t, intp(0))
	l := newPost("")
	l.Post = nil
	l.EmployerName = "Acme"
	res := d.apply(t, l)
	require.True(t, res.Visible, "a Hire job is never held for review")
	row := d.row(t, l.JobID)
	var attrs map[string]any
	require.NoError(t, json.Unmarshal(row.Attributes, &attrs))
	require.Equal(t, "stawi_hire", attrs["apply_channel"])
	require.Equal(t, false, attrs["employer_verified"], "a Hire job without an ATS-verified workspace is not badged")
	require.Nil(t, row.Country)

	d.moderatorHide(t, l.JobID)
	l.Revision = 2
	require.False(t, d.apply(t, l).Visible, "a moderator-hidden Hire job is not visible (so not embedded) on republish")
}

func TestEmployerEmbedPending_ApprovalAndSweep(t *testing.T) {
	d := newPostDB(t, intp(1))
	l := newPost("poster-embed")
	d.apply(t, l)
	require.True(t, d.record(t, l.JobID).EmbedPending)

	pending, err := d.store.ClaimPendingEmployerEmbeds(d.ctx, 10)
	require.NoError(t, err)
	require.Empty(t, pending, "a held post is not embedded")

	before := time.Now().Add(-time.Second)
	d.approve(t, l.JobID)
	rec := d.record(t, l.JobID)
	require.NotNil(t, rec.ApprovedAt)
	require.True(t, rec.ApprovedAt.After(before))
	stamped := *rec.ApprovedAt
	d.approve(t, l.JobID)
	require.True(t, d.record(t, l.JobID).ApprovedAt.Equal(stamped), "the first approval is kept")

	pending, err = d.store.ClaimPendingEmployerEmbeds(d.ctx, 10)
	require.NoError(t, err)
	require.Len(t, pending, 1)
	require.Equal(t, l.JobID, pending[0].Embed.OpportunityID)
	require.Equal(t, "KE", pending[0].Embed.Country)
	require.Equal(t, "House help needed", pending[0].Embed.Title)
	require.Equal(t, int64(1), pending[0].Revision)

	// A newer revision applied meanwhile keeps it pending.
	d.apply(t, next(l))
	require.NoError(t, d.store.ClearEmployerEmbedPending(d.ctx, l.JobID, 1))
	require.True(t, d.record(t, l.JobID).EmbedPending)
	require.NoError(t, d.store.ClearEmployerEmbedPending(d.ctx, l.JobID, 2))
	require.False(t, d.record(t, l.JobID).EmbedPending)
	pending, err = d.store.ClaimPendingEmployerEmbeds(d.ctx, 10)
	require.NoError(t, err)
	require.Empty(t, pending)

	// Approving a non-employer listing is a no-op; an unlisted one refuses.
	require.NoError(t, d.store.MarkEmployerListingApproved(d.ctx, "not-an-employer-listing"))
	closed := next(next(l))
	closed.Listed, closed.Reason = false, "closed"
	d.apply(t, closed)
	require.ErrorIs(t, d.store.MarkEmployerListingApproved(d.ctx, l.JobID), jobqueue.ErrEmployerListingUnlisted)
}

func TestPosterPostStatuses(t *testing.T) {
	d := newPostDB(t, intp(1))
	poster := "poster-status"
	inReview := newPost(poster)
	d.apply(t, inReview)
	live := d.approvedPost(t, poster)
	removed := d.approvedPost(t, poster)
	d.moderatorHide(t, removed.JobID)
	closed := next(d.approvedPost(t, poster))
	closed.Listed, closed.Reason = false, "closed"
	d.apply(t, closed)
	expired := next(d.approvedPost(t, poster))
	expired.Listed, expired.Reason = false, "expired"
	d.apply(t, expired)
	others := newPost("someone-else")
	d.apply(t, others)
	pending := xid.New().String()

	ids := []string{inReview.JobID, live.JobID, removed.JobID, closed.JobID, expired.JobID, others.JobID, pending, live.JobID}
	got, err := d.store.PosterPostStatuses(d.ctx, poster, ids)
	require.NoError(t, err)
	states := map[string]string{}
	for _, s := range got {
		states[s.JobID] = s.State
		if s.JobID == live.JobID {
			require.Equal(t, d.row(t, live.JobID).Slug, s.Slug)
		}
	}
	require.Equal(t, map[string]string{
		inReview.JobID: jobqueue.PostStateInReview,
		live.JobID:     jobqueue.PostStateLive,
		removed.JobID:  jobqueue.PostStateRemoved,
		closed.JobID:   jobqueue.PostStateClosed,
		expired.JobID:  jobqueue.PostStateExpired,
		pending:        jobqueue.PostStatePending,
	}, states, "somebody else's post is omitted; duplicates are read once")
	require.Len(t, got, 6)

	many := make([]string, 0, 60)
	for i := range 60 {
		many = append(many, fmt.Sprintf("id-%02d", i))
	}
	got, err = d.store.PosterPostStatuses(d.ctx, poster, many)
	require.NoError(t, err)
	require.Len(t, got, jobqueue.MaxPostStatusIDs)
}

// A post's end is an instant. One that falls exactly on midnight UTC is
// stored just before it, so it is not read as a source's date-only deadline
// and given that whole day.
func TestEmployerPost_EndingAtMidnightGetsNoFreeDay(t *testing.T) {
	midnight := time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, 21)
	for name, end := range map[string]time.Time{
		"midnight UTC":            midnight,
		"midnight UTC, +03:00":    midnight.In(time.FixedZone("EAT", 3*60*60)),
		"one second past":         midnight.Add(time.Second),
		"midnight in Nairobi":     midnight.Add(-3 * time.Hour),
		"an ordinary time of day": midnight.Add(15 * time.Hour),
	} {
		t.Run(name, func(t *testing.T) {
			d := newPostDB(t, intp(0))
			l := newPost(xid.New().String())
			l.Post.ExpiresAt = end.Format(time.RFC3339)
			d.apply(t, l)
			got := d.row(t, l.JobID).Deadline
			require.NotNil(t, got)
			require.True(t, domain.DeadlineOpen(got, end.Add(-time.Second)), "open until it ends")
			require.False(t, domain.DeadlineOpen(got, end), "closed the moment it ends, stored %s", got)
			require.WithinDuration(t, end, *got, time.Microsecond)
		})
	}
}

func TestApplyEmployerListing_CompanyDetails(t *testing.T) {
	d := newPostDB(t, intp(0))
	l := newPost("")
	l.Post = nil
	l.EmployerName = "Acme Dairies"
	l.Company = &eventsv1.CompanyListingV1{
		ProfileID: "company-profile-1", LogoURL: "https://cdn.acme.test/logo.png",
		Description: "A farmer-owned dairy.", Website: "https://acme.test",
		Industry: "Dairy", Country: "KE", City: "Nakuru", Verified: true,
	}
	d.apply(t, l)
	row := d.row(t, l.JobID)
	require.Equal(t, "Acme Dairies", *row.IssuingEntity)
	var attrs map[string]any
	require.NoError(t, json.Unmarshal(row.Attributes, &attrs))
	require.Equal(t, "company-profile-1", attrs["company_profile_id"])
	require.Equal(t, "https://cdn.acme.test/logo.png", attrs["logo_url"])
	require.Equal(t, "A farmer-owned dairy.", attrs["company_profile"])
	require.Equal(t, "https://acme.test", attrs["company_website"])
	require.Equal(t, "Dairy", attrs["company_industry"])
	require.Equal(t, "KE", attrs["company_country"])
	require.Equal(t, "Nakuru", attrs["company_city"])
	require.Equal(t, "stawi_hire", attrs["apply_channel"])
	require.Equal(t, true, attrs["employer_verified"])

	// Clearing the logo and description removes the stale brand attributes;
	// a later event without Verified clears the public badge too.
	edit := l
	edit.Revision = 2
	edit.Company = &eventsv1.CompanyListingV1{ProfileID: "company-profile-1", Website: "https://acme.test"}
	d.apply(t, edit)
	row = d.row(t, l.JobID)
	attrs = nil
	require.NoError(t, json.Unmarshal(row.Attributes, &attrs))
	require.Equal(t, "company-profile-1", attrs["company_profile_id"])
	require.NotContains(t, attrs, "logo_url")
	require.NotContains(t, attrs, "company_profile")
	require.NotContains(t, attrs, "company_industry")
	require.Equal(t, "https://acme.test", attrs["company_website"])
	require.Equal(t, false, attrs["employer_verified"], "a revoked/unverified employer loses the public badge")
}
