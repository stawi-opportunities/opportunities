package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/attribution"
)

// slugStub serves GetBySlug from rows and counts the reads; the embedded
// nil interface panics on any other read the detail handler should not make.
type slugStub struct {
	JobsBackend
	rows  map[string]*job
	reads *int
	fail  string
}

func (s slugStub) GetBySlug(_ context.Context, slug string) (*job, error) {
	*s.reads++
	if slug == s.fail {
		return nil, errors.New("pq: connection reset")
	}
	return s.rows[slug], nil
}

func (slugStub) SourceCredit(context.Context, string) (*attribution.Listing, error) { return nil, nil }

func TestJobDetail_MergedDuplicateRedirectsToItsSurvivor(t *testing.T) {
	live := func(id, slug string) *job {
		return &job{CanonicalID: id, Slug: slug, Kind: "job", Title: "Fleet Team Lead", Visibility: visibilityLive}
	}
	dupOf := func(id, slug, survivor string) *job {
		return &job{CanonicalID: id, Slug: slug, Kind: "job", Visibility: visibilityHidden, DuplicateOf: survivor}
	}
	cases := []struct {
		name      string
		rows      map[string]*job
		fail      string
		status    int
		location  string
		wantSlug  string
		wantReads int
	}{
		{
			name:     "live survivor: 301 to its slug",
			rows:     map[string]*job{"dup": dupOf("c-dup", "dup", "c-live"), "c-live": live("c-live", "fleet-team-lead-live")},
			status:   http.StatusMovedPermanently,
			location: "./fleet-team-lead-live", wantSlug: "fleet-team-lead-live", wantReads: 2,
		},
		{
			name: "survivor merged again: 301 to the last survivor",
			rows: map[string]*job{
				"dup": dupOf("c-dup", "dup", "c-mid"), "c-mid": dupOf("c-mid", "mid", "c-end"),
				"c-end": live("c-end", "end"),
			},
			status: http.StatusMovedPermanently, location: "./end", wantSlug: "end", wantReads: 3,
		},
		{
			name: "survivor expired or closed: 410, as the survivor answers",
			rows: map[string]*job{
				"dup":    dupOf("c-dup", "dup", "c-gone"),
				"c-gone": {CanonicalID: "c-gone", Slug: "gone", Kind: "job", Visibility: visibilityClosed},
			},
			status: http.StatusGone, wantReads: 2,
		},
		{
			name: "survivor hidden by moderation: 404, never revealed",
			rows: map[string]*job{
				"dup":   dupOf("c-dup", "dup", "c-mod"),
				"c-mod": {CanonicalID: "c-mod", Slug: "mod", Kind: "job", Visibility: visibilityHidden},
			},
			status: http.StatusNotFound, wantReads: 2,
		},
		{
			name:   "survivor missing: 404",
			rows:   map[string]*job{"dup": dupOf("c-dup", "dup", "c-none")},
			status: http.StatusNotFound, wantReads: 2,
		},
		{
			name:   "a merge cycle in bad data stops after a bounded number of reads",
			rows:   map[string]*job{"dup": dupOf("c-a", "dup", "c-b"), "c-b": dupOf("c-b", "b", "c-a"), "c-a": dupOf("c-a", "dup", "c-b")},
			status: http.StatusNotFound, wantReads: 1 + maxSurvivorHops,
		},
		{
			name:   "survivor read fails: 502",
			rows:   map[string]*job{"dup": dupOf("c-dup", "dup", "c-err")},
			fail:   "c-err",
			status: http.StatusBadGateway, wantReads: 2,
		},
		{
			name:   "live listing: served, one read",
			rows:   map[string]*job{"dup": live("c-dup", "dup")},
			status: http.StatusOK, wantReads: 1,
		},
		{
			name:   "hidden for another reason: 404, one read",
			rows:   map[string]*job{"dup": {CanonicalID: "c-dup", Slug: "dup", Kind: "job", Visibility: visibilityHidden}},
			status: http.StatusNotFound, wantReads: 1,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reads := 0
			mux := http.NewServeMux()
			mux.HandleFunc("GET /api/opportunities/{id}",
				publicCache(detailCache, jobByIDHandler(slugStub{rows: tc.rows, reads: &reads, fail: tc.fail})))
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/opportunities/dup", nil))

			require.Equal(t, tc.status, rec.Code, rec.Body.String())
			require.Equal(t, tc.wantReads, reads, "reads of the listing table")
			require.Equal(t, tc.location, rec.Header().Get("Location"))
			if tc.status != http.StatusMovedPermanently {
				return
			}
			require.Equal(t, detailCache.header(true), rec.Header().Get("Cache-Control"), "a merge is permanent")
			var body struct{ Slug, Kind string }
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
			require.Equal(t, tc.wantSlug, body.Slug)
			require.Equal(t, "job", body.Kind)
		})
	}
}

// The Location is relative, so it resolves to the survivor's detail URL
// under whatever prefix the gateway mounts the API at.
func TestJobDetail_SurvivorLocationResolvesUnderAnyPrefix(t *testing.T) {
	for _, base := range []string{
		"https://api.stawi.org/opportunities/api/opportunities/dup-slug",
		"http://127.0.0.1:8080/api/opportunities/dup-slug",
	} {
		b, err := url.Parse(base)
		require.NoError(t, err)
		loc, err := url.Parse("./" + url.PathEscape("nurse:ward/7 è"))
		require.NoError(t, err)
		got := b.ResolveReference(loc)
		require.Equal(t, b.Host, got.Host)
		dir := b.Path[:len(b.Path)-len("dup-slug")]
		require.Equal(t, dir+"nurse:ward/7 è", got.Path, base)
	}
}
