//go:build integration

package jobqueue_test

import (
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/rs/xid"
	"github.com/stretchr/testify/require"

	eventsv1 "github.com/stawi-opportunities/opportunities/pkg/events/v1"
	"github.com/stawi-opportunities/opportunities/pkg/jobqueue"
)

const testPhone = "+254712345678"

// postDB is the product catalog with the employer-listing tables.
type postDB struct {
	*dualDB
}

func newPostDB(t *testing.T, trust *int) *postDB {
	t.Helper()
	d := newDualDB(t)
	require.NoError(t, d.product.AutoMigrate(&jobqueue.EmployerListingRecord{}, &jobqueue.ListingContactReveal{}))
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
			ExpiresAt:    time.Now().UTC().Add(21 * 24 * time.Hour).Format(time.RFC3339),
			ContactPhone: testPhone, ContactMethod: eventsv1.PostContactBoth, ContentHash: "h1",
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
	Slug         string
	Hidden       bool
	HiddenReason *string
	Country      *string
	City         *string
	Currency     *string
	AmountMin    *float64
	AmountMax    *float64
	Deadline     *time.Time
	Employment   *string `gorm:"column:employment_type"`
	Attributes   json.RawMessage
}

func (d *postDB) row(t *testing.T, id string) listingRow {
	t.Helper()
	var r listingRow
	require.NoError(t, d.product.Raw(`SELECT slug, hidden, hidden_reason, country, city, currency, amount_min, amount_max,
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
	require.Equal(t, "both", attrs["contact_method"])
	require.Equal(t, []any{"domestic-work"}, attrs["categories"], "the occupation classifies the post")

	// The number is in no public column.
	var leaks int64
	require.NoError(t, d.product.Raw(`SELECT count(*) FROM opportunities o WHERE canonical_id = ?
		AND (o::text LIKE ? OR o::text LIKE ?)`, l.JobID, "%712345678%", "%"+testPhone+"%").Scan(&leaks).Error)
	require.Zero(t, leaks)
	rec := d.record(t, l.JobID)
	require.Equal(t, testPhone, rec.ContactPhone)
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
		"phone without plus": func(p *eventsv1.PostListingV1) { p.ContactPhone = "0712345678" },
		"phone too short":    func(p *eventsv1.PostListingV1) { p.ContactPhone = "+2547" },
		"phone with letters": func(p *eventsv1.PostListingV1) { p.ContactPhone = "+2547123abc" },
		"unknown method":     func(p *eventsv1.PostListingV1) { p.ContactMethod = "sms" },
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
	require.Equal(t, true, attrs["employer_verified"])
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

func TestRevealPostContact(t *testing.T) {
	d := newPostDB(t, intp(1))
	poster := "poster-reveal"
	live := []eventsv1.EmployerListingV1{d.approvedPost(t, poster), d.approvedPost(t, poster), d.approvedPost(t, poster)}
	slug := func(l eventsv1.EmployerListingV1) string { return d.row(t, l.JobID).Slug }

	held := newPost("other-new-poster")
	d.apply(t, held)
	hire := newPost("")
	hire.Post = nil
	d.apply(t, hire)

	t.Run("not available unless a visible, active post", func(t *testing.T) {
		for name, s := range map[string]string{"held": slug(held), "hire job": slug(hire), "unknown": "nope"} {
			_, _, err := d.store.RevealPostContact(d.ctx, jobqueue.RevealRequest{ProfileID: "seeker-a", Slug: s, PerProfileDay: 30})
			require.ErrorIs(t, err, jobqueue.ErrContactNotAvailable, name)
		}
	})
	t.Run("returns the number and method", func(t *testing.T) {
		phone, method, err := d.store.RevealPostContact(d.ctx, jobqueue.RevealRequest{ProfileID: "seeker-a", Slug: slug(live[0]), PerProfileDay: 30})
		require.NoError(t, err)
		require.Equal(t, testPhone, phone)
		require.Equal(t, eventsv1.PostContactBoth, method)
	})
	t.Run("limit counts distinct listings; repeats are free", func(t *testing.T) {
		seeker := "seeker-b"
		_, _, err := d.store.RevealPostContact(d.ctx, jobqueue.RevealRequest{ProfileID: seeker, Slug: slug(live[0]), PerProfileDay: 2})
		require.NoError(t, err)
		_, _, err = d.store.RevealPostContact(d.ctx, jobqueue.RevealRequest{ProfileID: seeker, Slug: slug(live[0]), PerProfileDay: 2})
		require.NoError(t, err, "a repeat does not count")
		_, _, err = d.store.RevealPostContact(d.ctx, jobqueue.RevealRequest{ProfileID: seeker, Slug: slug(live[1]), PerProfileDay: 2})
		require.NoError(t, err)
		_, _, err = d.store.RevealPostContact(d.ctx, jobqueue.RevealRequest{ProfileID: seeker, Slug: slug(live[2]), PerProfileDay: 2})
		require.ErrorIs(t, err, jobqueue.ErrContactRevealLimit)
		_, _, err = d.store.RevealPostContact(d.ctx, jobqueue.RevealRequest{ProfileID: seeker, Slug: slug(live[1]), PerProfileDay: 2})
		require.NoError(t, err, "an already revealed listing is still served at the limit")

		// Reveals older than a day leave the window.
		require.NoError(t, d.product.Exec(`UPDATE listing_contact_reveals SET revealed_at = now() - interval '25 hours'
			WHERE profile_id = ?`, seeker).Error)
		_, _, err = d.store.RevealPostContact(d.ctx, jobqueue.RevealRequest{ProfileID: seeker, Slug: slug(live[2]), PerProfileDay: 2})
		require.NoError(t, err)
	})
	t.Run("concurrent reveals never pass the limit", func(t *testing.T) {
		seeker := "seeker-c"
		var wg sync.WaitGroup
		errs := make([]error, len(live))
		for i, l := range live {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, _, errs[i] = d.store.RevealPostContact(d.ctx, jobqueue.RevealRequest{ProfileID: seeker, Slug: slug(l), PerProfileDay: 1})
			}()
		}
		wg.Wait()
		ok := 0
		for _, err := range errs {
			if err == nil {
				ok++
			} else {
				require.ErrorIs(t, err, jobqueue.ErrContactRevealLimit)
			}
		}
		require.Equal(t, 1, ok)
	})
	t.Run("the poster's own reveal is not recorded", func(t *testing.T) {
		_, _, err := d.store.RevealPostContact(d.ctx, jobqueue.RevealRequest{ProfileID: poster, Slug: slug(live[0]), PerProfileDay: 0})
		require.NoError(t, err)
		var n int64
		require.NoError(t, d.product.Model(&jobqueue.ListingContactReveal{}).Where("profile_id = ?", poster).Count(&n).Error)
		require.Zero(t, n)
	})
	t.Run("one network is capped across accounts", func(t *testing.T) {
		net := jobqueue.NetworkKeyOf([]byte("k"), "2001:db8:1:2::5")
		req := func(seeker string, l int) jobqueue.RevealRequest {
			return jobqueue.RevealRequest{ProfileID: seeker, Slug: slug(live[l]), NetworkKey: net, PerProfileDay: 30, PerNetworkDay: 2}
		}
		_, _, err := d.store.RevealPostContact(d.ctx, req("scraper-1", 0))
		require.NoError(t, err)
		_, _, err = d.store.RevealPostContact(d.ctx, req("scraper-2", 1))
		require.NoError(t, err)
		_, _, err = d.store.RevealPostContact(d.ctx, req("scraper-3", 2))
		require.ErrorIs(t, err, jobqueue.ErrContactRevealNetworkLimit, "a third account on the same /64")
		other := req("scraper-3", 2)
		other.NetworkKey = jobqueue.NetworkKeyOf([]byte("k"), "2001:db8:1:3::5")
		_, _, err = d.store.RevealPostContact(d.ctx, other)
		require.NoError(t, err, "another /64 is another network")
	})
	t.Run("reveals older than the retention are purged", func(t *testing.T) {
		require.NoError(t, d.product.Model(&jobqueue.ListingContactReveal{}).Where("profile_id = ?", "scraper-1").
			Update("revealed_at", time.Now().Add(-jobqueue.ContactRevealRetention-time.Hour)).Error)
		n, err := d.store.PurgeContactReveals(d.ctx, time.Now())
		require.NoError(t, err)
		require.Equal(t, int64(1), n)
	})
	t.Run("a moderator's removal stops reveals", func(t *testing.T) {
		d.moderatorHide(t, live[2].JobID)
		_, _, err := d.store.RevealPostContact(d.ctx, jobqueue.RevealRequest{ProfileID: "seeker-d", Slug: slug(live[2]), PerProfileDay: 30})
		require.ErrorIs(t, err, jobqueue.ErrContactNotAvailable)
	})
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

	_, _, err := d.store.RevealPostContact(d.ctx, jobqueue.RevealRequest{ProfileID: "seeker-1", Slug: d.row(t, live.JobID).Slug, PerProfileDay: 30})
	require.NoError(t, err)
	_, _, err = d.store.RevealPostContact(d.ctx, jobqueue.RevealRequest{ProfileID: "seeker-2", Slug: d.row(t, live.JobID).Slug, PerProfileDay: 30})
	require.NoError(t, err)

	ids := []string{inReview.JobID, live.JobID, removed.JobID, closed.JobID, expired.JobID, others.JobID, pending, live.JobID}
	got, err := d.store.PosterPostStatuses(d.ctx, poster, ids)
	require.NoError(t, err)
	states := map[string]string{}
	for _, s := range got {
		states[s.JobID] = s.State
		if s.JobID == live.JobID {
			require.Equal(t, 2, s.Reveals)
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
