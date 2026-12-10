package main

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/adminaudit"
)

type stubAuditLister struct {
	entries []adminaudit.Entry
	err     error
	got     adminaudit.Filter
}

func (s *stubAuditLister) List(_ context.Context, f adminaudit.Filter) ([]adminaudit.Entry, error) {
	s.got = f
	return s.entries, s.err
}

func auditEntry(id string, at time.Time) adminaudit.Entry {
	e := adminaudit.Entry{}
	e.ID, e.CreatedAt = id, at
	return e
}

func ids(es []adminaudit.Entry) []string {
	out := make([]string, 0, len(es))
	for _, e := range es {
		out = append(out, e.ID)
	}
	return out
}

// The audit page lists the crawl database's admin changes and the product
// database's catalog repairs as one log, newest first, one page at a time.
func TestMergedAuditLister_List(t *testing.T) {
	t0 := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	tests := []struct {
		name           string
		crawl, product []adminaudit.Entry
		productErr     error
		limit          int
		want           []string
	}{
		{
			name:    "interleaved newest first",
			crawl:   []adminaudit.Entry{auditEntry("c3", t0.Add(3*time.Minute)), auditEntry("c1", t0.Add(time.Minute))},
			product: []adminaudit.Entry{auditEntry("p2", t0.Add(2*time.Minute)), auditEntry("p0", t0)},
			limit:   10, want: []string{"c3", "p2", "c1", "p0"},
		},
		{
			name:    "page is the requested size",
			crawl:   []adminaudit.Entry{auditEntry("c3", t0.Add(3*time.Minute)), auditEntry("c1", t0.Add(time.Minute))},
			product: []adminaudit.Entry{auditEntry("p2", t0.Add(2*time.Minute)), auditEntry("p0", t0)},
			limit:   2, want: []string{"c3", "p2"},
		},
		{
			name:    "same time orders by id like the keyset",
			crawl:   []adminaudit.Entry{auditEntry("a", t0)},
			product: []adminaudit.Entry{auditEntry("b", t0)},
			limit:   10, want: []string{"b", "a"},
		},
		{
			name:       "product log unreadable still lists the crawl log",
			crawl:      []adminaudit.Entry{auditEntry("c1", t0)},
			productErr: errors.New("relation admin_audit_log does not exist"),
			limit:      10, want: []string{"c1"},
		},
		{
			name:  "default page size applies to the union",
			crawl: manyEntries("c", 40, t0), product: manyEntries("p", 40, t0.Add(time.Hour)),
			want: append(ids(manyEntries("p", 40, t0.Add(time.Hour))), ids(manyEntries("c", 40, t0)[:10])...),
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			crawl := &stubAuditLister{entries: tc.crawl}
			product := &stubAuditLister{entries: tc.product, err: tc.productErr}
			f := adminaudit.Filter{ActorID: "system:catalog-quality-backfill", Limit: tc.limit}
			got, err := mergedAuditLister{crawl: crawl, product: product}.List(context.Background(), f)
			require.NoError(t, err)
			require.Equal(t, tc.want, ids(got))
			require.Equal(t, f, crawl.got, "the filter reaches the crawl log unchanged")
			require.Equal(t, f, product.got, "the filter reaches the product log unchanged")
		})
	}
}

func TestMergedAuditLister_CrawlErrorFails(t *testing.T) {
	_, err := mergedAuditLister{
		crawl:   &stubAuditLister{err: errors.New("down")},
		product: &stubAuditLister{},
	}.List(context.Background(), adminaudit.Filter{})
	require.Error(t, err)
}

// manyEntries returns n entries newest first, one second apart, from start.
func manyEntries(prefix string, n int, start time.Time) []adminaudit.Entry {
	out := make([]adminaudit.Entry, 0, n)
	for i := n - 1; i >= 0; i-- {
		out = append(out, auditEntry(prefix+string(rune('A'+i/26))+string(rune('a'+i%26)), start.Add(time.Duration(i)*time.Second)))
	}
	return out
}
