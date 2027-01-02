//go:build integration

package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/rs/xid"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/crawlaccept"
	"github.com/stawi-opportunities/opportunities/pkg/jobqueue"
)

// moderatorMux serves the jobs admin routes behind a gate whose Keto knows
// an owner, an admin, a moderator and a member of the operator tenancy.
func moderatorMux(t *testing.T, f *reviewFixture) *http.ServeMux {
	t.Helper()
	prev := adminGate
	adminGate = gateWith(roleKeto{roles: map[string]string{
		"owner-1": "owner", "admin-1": "admin", "mod-1": "moderator", "member-1": "member",
	}})
	t.Cleanup(func() { adminGate = prev })
	mux := http.NewServeMux()
	registerJobsAdmin(mux, func(context.Context, bool) *gorm.DB { return f.g }, func(context.Context, bool) *gorm.DB { return f.g })
	return mux
}

func as(mux *http.ServeMux, method, target, profile, role string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, nil)
	req = asVerified(req, claimsFor(profile, testOpTenant, testOpPartition, role))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func listedSlugs(t *testing.T, rec *httptest.ResponseRecorder) []string {
	t.Helper()
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var body struct {
		Opportunities []struct {
			Slug string `json:"slug"`
		} `json:"opportunities"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	out := make([]string, 0, len(body.Opportunities))
	for _, o := range body.Opportunities {
		out = append(out, o.Slug)
	}
	return out
}

func hiddenState(t *testing.T, f *reviewFixture, slug string) (bool, string) {
	t.Helper()
	var row struct {
		Hidden       bool
		HiddenReason *string
	}
	require.NoError(t, f.g.Raw(`SELECT hidden, hidden_reason FROM opportunities WHERE slug = ?`, slug).Scan(&row).Error)
	if row.HiddenReason == nil {
		return row.Hidden, ""
	}
	return row.Hidden, *row.HiddenReason
}

func TestModeratorRoutes_HeldPostsOnly(t *testing.T) {
	f := newReviewFixture(t)
	mux := moderatorMux(t, f)
	_, held := f.heldPost(t, "poster-held")
	_, live := f.heldPost(t, "poster-live")
	require.Equal(t, http.StatusOK, as(mux, http.MethodPost, "/admin/opportunities/"+live+"/unhide", "admin-1", "admin").Code)

	t.Run("a moderator's list is the held posts, whatever the query", func(t *testing.T) {
		for _, q := range []string{"", "?held=true", "?held=false", "?hidden=false"} {
			got := listedSlugs(t, as(mux, http.MethodGet, "/admin/opportunities"+q, "mod-1", "moderator"))
			require.Equal(t, []string{held}, got, "query %q", q)
		}
	})

	t.Run("an admin's list is unchanged", func(t *testing.T) {
		got := listedSlugs(t, as(mux, http.MethodGet, "/admin/opportunities", "admin-1", "admin"))
		require.ElementsMatch(t, []string{held, live}, got)
		got = listedSlugs(t, as(mux, http.MethodGet, "/admin/opportunities?held=false", "owner-1", "owner"))
		require.Equal(t, []string{live}, got)
	})

	t.Run("a moderator sees a held post, not a live listing", func(t *testing.T) {
		require.Equal(t, http.StatusOK, as(mux, http.MethodGet, "/admin/opportunities/"+held, "mod-1", "moderator").Code)
		require.Equal(t, http.StatusForbidden, as(mux, http.MethodGet, "/admin/opportunities/"+live, "mod-1", "moderator").Code)
		require.Equal(t, http.StatusNotFound, as(mux, http.MethodGet, "/admin/opportunities/no-such-slug", "mod-1", "moderator").Code)
	})

	t.Run("a moderator cannot hide a live listing or touch other routes", func(t *testing.T) {
		rec := as(mux, http.MethodDelete, "/admin/opportunities/"+live+"?reason=spam", "mod-1", "moderator")
		require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
		hidden, _ := hiddenState(t, f, live)
		require.False(t, hidden, "the refused hide changed nothing")

		require.Equal(t, http.StatusForbidden, as(mux, http.MethodPatch, "/admin/opportunities/"+held, "mod-1", "moderator").Code)
		require.Equal(t, http.StatusForbidden, as(mux, http.MethodGet, "/admin/ops/overview", "mod-1", "moderator").Code)
	})

	t.Run("members get nothing", func(t *testing.T) {
		require.Equal(t, http.StatusForbidden, as(mux, http.MethodGet, "/admin/opportunities?held=true", "member-1", "member").Code)
		require.Equal(t, http.StatusForbidden, as(mux, http.MethodPost, "/admin/opportunities/"+held+"/unhide", "member-1", "member").Code)
	})

	t.Run("a moderator releases a held post", func(t *testing.T) {
		require.Equal(t, http.StatusOK, as(mux, http.MethodPost, "/admin/opportunities/"+held+"/unhide", "mod-1", "moderator").Code)
		hidden, _ := hiddenState(t, f, held)
		require.False(t, hidden)
		// A retried release answers 200 and changes nothing.
		retry := as(mux, http.MethodPost, "/admin/opportunities/"+held+"/unhide", "mod-1", "moderator")
		require.Equal(t, http.StatusOK, retry.Code, retry.Body.String())
		require.Contains(t, retry.Body.String(), `"hidden":false`)
		// Released, it is a live listing: no longer the moderator's.
		require.Equal(t, http.StatusForbidden, as(mux, http.MethodDelete, "/admin/opportunities/"+held+"?reason=x", "mod-1", "moderator").Code)
	})
}

// A crawled ad held for a discriminatory restriction is visible to a
// moderator through the same held-listing path, with its hold reason.
func TestModeratorRoutes_HeldDiscriminatoryListingShowsReason(t *testing.T) {
	f := newReviewFixture(t)
	mux := moderatorMux(t, f)
	id := xid.New().String()
	reason := jobqueue.HeldHiddenReason(crawlaccept.HoldGender)
	require.NoError(t, f.g.Exec(`INSERT INTO opportunities (canonical_id, slug, kind, title, apply_url, status, hidden, hidden_reason)
		VALUES (?, ?, 'job', 'Cook', 'https://x.test/cook', 'active', true, ?)`, id, id, reason).Error)

	list := as(mux, http.MethodGet, "/admin/opportunities", "mod-1", "moderator")
	require.Equal(t, http.StatusOK, list.Code, list.Body.String())
	var body struct {
		Opportunities []struct {
			Slug         string `json:"slug"`
			HiddenReason string `json:"hidden_reason"`
		} `json:"opportunities"`
	}
	require.NoError(t, json.Unmarshal(list.Body.Bytes(), &body))
	require.Len(t, body.Opportunities, 1)
	require.Equal(t, id, body.Opportunities[0].Slug)
	require.Equal(t, reason, body.Opportunities[0].HiddenReason)

	got := as(mux, http.MethodGet, "/admin/opportunities/"+id, "mod-1", "moderator")
	require.Equal(t, http.StatusOK, got.Code, got.Body.String())
	require.Contains(t, got.Body.String(), `"hidden_reason":"`+reason+`"`)
}

func TestModeratorRoutes_RejectHeldPost(t *testing.T) {
	f := newReviewFixture(t)
	mux := moderatorMux(t, f)
	_, held := f.heldPost(t, "poster-r")

	rec := as(mux, http.MethodDelete, "/admin/opportunities/"+held+"?reason=rejected:+fee", "mod-1", "moderator")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	hidden, reason := hiddenState(t, f, held)
	require.True(t, hidden)
	require.True(t, strings.HasPrefix(reason, "rejected:"), reason)

	// A retry of the same decision (a double click, a lost response) is
	// answered with the post's current state and changes nothing.
	var updatedAt string
	require.NoError(t, f.g.Raw(`SELECT updated_at::text FROM opportunities WHERE slug = ?`, held).Scan(&updatedAt).Error)
	rec = as(mux, http.MethodDelete, "/admin/opportunities/"+held+"?reason=rejected:+fee", "mod-1", "moderator")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Contains(t, rec.Body.String(), `"hidden":true`)
	var after string
	require.NoError(t, f.g.Raw(`SELECT updated_at::text FROM opportunities WHERE slug = ?`, held).Scan(&after).Error)
	require.Equal(t, updatedAt, after, "the retry wrote nothing")

	// A different decision on a decided post is not a moderator's to make.
	require.Equal(t, http.StatusForbidden, as(mux, http.MethodPost, "/admin/opportunities/"+held+"/unhide", "mod-1", "moderator").Code)
}
