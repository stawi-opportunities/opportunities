package sitemapcrawler

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/connectors"
	"github.com/stawi-opportunities/opportunities/pkg/connectors/httpx"
)

// resumeInSecondLeaf runs two slices over b so the saved cursor sits in
// the second listed leaf, then lets change rewrite the index before the
// third slice, and returns that slice's titles and completeness.
func resumeInSecondLeaf(t *testing.T, b *probeBoard, change func()) ([]string, bool, string) {
	t.Helper()
	srv := b.serve(t)
	c := New(httpx.NewClient(5*time.Second, "opportunities-bot/2.0"))
	ctx := context.Background()

	first := c.Crawl(ctx, plain(srv.URL))
	titlesOf(ctx, first, 1)
	second := c.CrawlResume(ctx, plain(srv.URL), first.(*iterator).Checkpoint())
	titlesOf(ctx, second, 1)
	cp := second.(*iterator).Checkpoint()
	require.Contains(t, string(cp.Cursor), "s1.xml", "the cursor is in the second leaf")

	b.mu.Lock()
	change()
	b.mu.Unlock()
	third := c.CrawlResume(ctx, plain(srv.URL), cp)
	rest := titlesOf(ctx, third, 10)
	require.NoError(t, third.Err())
	complete, reason := third.(*iterator).Completeness()
	return rest, complete, reason
}

// The reviewer's case: [s0,s1,s2] served as [s2,s1,s0] mid-pass. s2 is now
// ahead of the cursor and this pass never reads it, so the pass cannot be
// complete.
func TestReorderedIndexAheadOfTheCursorTruncates(t *testing.T) {
	b := &probeBoard{robots: "User-agent: *\nAllow: /", leaves: []string{"s0", "s1", "s2"}}
	_, complete, reason := resumeInSecondLeaf(t, b, func() { b.leaves = []string{"s2", "s1", "s0"} })
	assert.False(t, complete)
	assert.Equal(t, TruncatedSitemapChanged, reason)
}

// A leaf inserted ahead of the cursor is never read by this pass.
func TestLeafInsertedAheadOfTheCursorTruncates(t *testing.T) {
	b := &probeBoard{robots: "User-agent: *\nAllow: /", leaves: []string{"s0", "s1", "s2"}}
	rest, complete, reason := resumeInSecondLeaf(t, b, func() { b.leaves = []string{"s0", "new", "s1", "s2"} })
	assert.NotContains(t, rest, "/job/new-1", "the inserted leaf is behind the cursor")
	assert.False(t, complete)
	assert.Equal(t, TruncatedSitemapChanged, reason)
}

// Leaves added after the cursor, or read ones dropped from ahead of it,
// are fine: the pass still sees everything.
func TestChangesThatSkipNothingKeepThePassComplete(t *testing.T) {
	for name, after := range map[string][]string{
		"appended":          {"s0", "s1", "s2", "s3"},
		"read leaf dropped": {"s1", "s2"},
		"unchanged":         {"s0", "s1", "s2"},
	} {
		t.Run(name, func(t *testing.T) {
			b := &probeBoard{robots: "User-agent: *\nAllow: /", leaves: []string{"s0", "s1", "s2"}}
			_, complete, reason := resumeInSecondLeaf(t, b, func() { b.leaves = after })
			assert.True(t, complete, reason)
		})
	}
}

// nestedBoard serves index → [sub1 (a, b), sub2 (c, d)]; sub2's children
// can change between slices.
type nestedBoard struct {
	mu   sync.Mutex
	sub2 []string
}

func (n *nestedBoard) serve(t *testing.T) *httptest.Server {
	t.Helper()
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.mu.Lock()
		defer n.mu.Unlock()
		u := srv.URL
		index := func(kids ...string) {
			_, _ = fmt.Fprint(w, `<sitemapindex>`)
			for _, k := range kids {
				_, _ = fmt.Fprintf(w, `<sitemap><loc>%s/%s.xml</loc></sitemap>`, u, k)
			}
			_, _ = fmt.Fprint(w, `</sitemapindex>`)
		}
		switch {
		case r.URL.Path == "/robots.txt":
			_, _ = fmt.Fprintf(w, "User-agent: *\nAllow: /\nSitemap: %s/index.xml\n", u)
		case r.URL.Path == "/index.xml":
			index("sub1", "sub2")
		case r.URL.Path == "/sub1.xml":
			index("a", "b")
		case r.URL.Path == "/sub2.xml":
			index(n.sub2...)
		case strings.HasSuffix(r.URL.Path, ".xml"):
			k := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/"), ".xml")
			_, _ = fmt.Fprintf(w, `<urlset><url><loc>%s/job/%s-1</loc></url><url><loc>%s/job/%s-2</loc></url></urlset>`, u, k, u, k)
		case strings.HasPrefix(r.URL.Path, "/job/"):
			_, _ = fmt.Fprintf(w, `<script type="application/ld+json">{"@type":"JobPosting","title":"%s","description":"A long enough description for the role.","hiringOrganization":{"name":"Acme"}}</script>`,
				strings.TrimPrefix(r.URL.Path, "/job/"))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

// A run that expanded sub1 earlier and stopped in d (under sub2) resumes by
// re-expanding sub2 alone: sub1 stays unexpanded in the new listing, which
// is not a change. Reordering sub2's children ahead of d is one.
func TestNestedPrefixAllowsForExpansion(t *testing.T) {
	run := func(t *testing.T, sub2After []string) (bool, string) {
		n := &nestedBoard{sub2: []string{"c", "d"}}
		srv := n.serve(t)
		c := New(httpx.NewClient(5*time.Second, "opportunities-bot/2.0"))
		ctx := context.Background()
		it := c.Crawl(ctx, plain(srv.URL)).(*iterator)
		var got []string
		for it.Next(ctx) {
			for _, o := range it.Items() {
				got = append(got, o.Title)
			}
			if len(got) > 0 && got[len(got)-1] == "c-2" {
				break
			}
		}
		require.Equal(t, []string{"a-1", "a-2", "b-1", "b-2", "c-1", "c-2"}, got)
		require.True(t, it.Next(ctx), "move into d")
		cp := it.Checkpoint()
		var cur cursor
		require.NoError(t, json.Unmarshal(cp.Cursor, &cur))
		require.True(t, strings.HasSuffix(cur.LeafURL, "/d.xml"), cur.LeafURL)
		require.Equal(t, 2, cur.AheadN, "sub1 at the top level, c under sub2")

		n.mu.Lock()
		n.sub2 = sub2After
		n.mu.Unlock()
		next := c.CrawlResume(ctx, plain(srv.URL), cp)
		titlesOf(ctx, next, 10)
		require.NoError(t, next.Err())
		return next.(*iterator).Completeness()
	}
	t.Run("unchanged", func(t *testing.T) {
		complete, reason := run(t, []string{"c", "d"})
		assert.True(t, complete, reason)
	})
	t.Run("child moved ahead", func(t *testing.T) {
		complete, reason := run(t, []string{"e", "c", "d"})
		assert.False(t, complete)
		assert.Equal(t, TruncatedSitemapChanged, reason)
	})
}

// A cursor saved before prefixes were recorded cannot rule out a skipped
// leaf: the resumed pass is truncated.
func TestCursorWithoutPrefixTruncates(t *testing.T) {
	b := &probeBoard{robots: "User-agent: *\nAllow: /", leaves: []string{"s0", "s1"}}
	srv := b.serve(t)
	c := New(httpx.NewClient(5*time.Second, "opportunities-bot/2.0"))
	cur, _ := json.Marshal(cursor{Leaf: 1, LeafURL: srv.URL + "/s1.xml"})
	it := c.CrawlResume(context.Background(), plain(srv.URL), &connectors.CheckpointState{Cursor: cur})
	titlesOf(context.Background(), it, 5)
	require.NoError(t, it.Err())
	complete, reason := it.(*iterator).Completeness()
	assert.False(t, complete)
	assert.Equal(t, TruncatedSitemapChanged, reason)
}
