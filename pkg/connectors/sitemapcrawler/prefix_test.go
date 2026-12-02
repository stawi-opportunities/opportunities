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

// nestedBoard serves index → [sub1 (a, b), sub2 (c, d)]; both nested
// indexes' children can change between slices.
type nestedBoard struct {
	mu         sync.Mutex
	sub1, sub2 []string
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
			index(n.sub1...)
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

// resumeNested runs the board until the cursor is in leaf stopAt, lets
// change rewrite the nested indexes, resumes, and returns the resumed
// pass's completeness and the cursor it resumed from.
func resumeNested(t *testing.T, stopAt string, change func(n *nestedBoard)) (cursor, bool, string) {
	t.Helper()
	n := &nestedBoard{sub1: []string{"a", "b"}, sub2: []string{"c", "d"}}
	srv := n.serve(t)
	c := New(httpx.NewClient(5*time.Second, "opportunities-bot/2.0"))
	ctx := context.Background()
	it := c.Crawl(ctx, plain(srv.URL)).(*iterator)
	var cur cursor
	for range 20 {
		require.True(t, it.Next(ctx), "the pass reaches %s", stopAt)
		require.NoError(t, json.Unmarshal(it.Checkpoint().Cursor, &cur))
		if strings.HasSuffix(cur.LeafURL, "/"+stopAt+".xml") {
			break
		}
	}
	require.True(t, strings.HasSuffix(cur.LeafURL, "/"+stopAt+".xml"), cur.LeafURL)
	cp := it.Checkpoint()

	n.mu.Lock()
	change(n)
	n.mu.Unlock()
	next := c.CrawlResume(ctx, plain(srv.URL), cp)
	titlesOf(ctx, next, 20)
	require.NoError(t, next.Err())
	complete, reason := next.(*iterator).Completeness()
	return cur, complete, reason
}

// A resumed slice re-expands only the chain of nested indexes leading to
// its leaf. Changes inside that chain ahead of the leaf are detected; a
// nested index ahead of the leaf that an earlier slice expanded is not
// re-read, so a change inside it (the reviewer's case: sub1 gains a child
// while the cursor is in d) cannot be ruled out and the pass is truncated.
func TestNestedPrefix(t *testing.T) {
	unchanged := func(*nestedBoard) {}
	t.Run("leaf under the first nested index, unchanged: complete", func(t *testing.T) {
		cur, complete, reason := resumeNested(t, "b", unchanged)
		require.False(t, cur.AheadExpanded)
		assert.True(t, complete, reason)
	})
	t.Run("child moved ahead inside the chain: truncated", func(t *testing.T) {
		_, complete, reason := resumeNested(t, "d", func(n *nestedBoard) { n.sub2 = []string{"e", "c", "d"} })
		assert.False(t, complete)
		assert.Equal(t, TruncatedSitemapChanged, reason)
	})
	t.Run("child added inside an earlier nested index: truncated", func(t *testing.T) {
		cur, complete, reason := resumeNested(t, "d", func(n *nestedBoard) { n.sub1 = []string{"a", "b", "new"} })
		require.True(t, cur.AheadExpanded, "sub1, ahead of d, was expanded by an earlier slice")
		assert.False(t, complete)
		assert.Equal(t, TruncatedSitemapChanged, reason)
	})
	t.Run("earlier nested index unchanged: still truncated (not re-read)", func(t *testing.T) {
		_, complete, reason := resumeNested(t, "d", unchanged)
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
