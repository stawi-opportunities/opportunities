//go:build integration

package optout_test

import (
	"context"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/connectors/httpx"
	"github.com/stawi-opportunities/opportunities/pkg/crawlpolicy"
	"github.com/stawi-opportunities/opportunities/pkg/optout"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

func setup(t *testing.T) (context.Context, *optout.Repository, *gorm.DB) {
	t.Helper()
	ctx := context.Background()
	sqlDB := testhelpers.PostgresContainer(t, ctx)
	g, err := gorm.Open(postgres.New(postgres.Config{Conn: sqlDB}), &gorm.Config{})
	require.NoError(t, err)
	return ctx, optout.NewRepository(func(context.Context, bool) *gorm.DB { return g }), g
}

type countingDoer struct{ n atomic.Int32 }

func (d *countingDoer) Do(r *http.Request) (*http.Response, error) {
	d.n.Add(1)
	return &http.Response{StatusCode: 200, Header: http.Header{}, Request: r, Body: io.NopCloser(strings.NewReader("ok"))}, nil
}

// An entry is stored normalised, once per site; the crawler's client
// refuses the site as soon as its provider re-reads the list, and serves it
// again once the entry is removed.
func TestOptOutList_BlocksASiteOnceAdded(t *testing.T) {
	ctx, repo, _ := setup(t)
	provider := optout.NewProvider(repo, time.Hour)
	doer := &countingDoer{}
	client := httpx.NewClientFromDoer(doer, "opportunities-bot/2.0 (+https://stawicv.com)").WithOptOuts(provider)

	_, _, err := client.Get(ctx, "https://careers.example.org/jobs/1", nil)
	require.NoError(t, err)
	require.EqualValues(t, 1, doer.n.Load())

	e, err := optout.NewEntry("domain", "https://www.Example.org/", "the site owner asked by email", time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC), "op1")
	require.NoError(t, err)
	require.NoError(t, repo.Create(ctx, e))
	require.NotEmpty(t, e.ID)

	dup, err := optout.NewEntry("domain", "example.org", "again", time.Time{}, "op2")
	require.NoError(t, err)
	require.ErrorIs(t, repo.Create(ctx, dup), optout.ErrExists, "one entry per site")

	require.NoError(t, provider.Refresh(ctx))
	_, _, err = client.Get(ctx, "https://careers.example.org/jobs/2", nil)
	require.ErrorIs(t, err, crawlpolicy.ErrOptedOut)
	require.EqualValues(t, 1, doer.n.Load(), "nothing is requested from an opted-out site")

	rows, err := repo.List(ctx)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, "example.org", rows[0].Value)
	assert.Equal(t, "the site owner asked by email", rows[0].Reason)
	assert.Equal(t, "op1", rows[0].AddedBy)

	removed, err := repo.Delete(ctx, e.ID)
	require.NoError(t, err)
	assert.Equal(t, "example.org", removed.Value)
	_, err = repo.Delete(ctx, e.ID)
	require.ErrorIs(t, err, optout.ErrNotFound)

	again, err := optout.NewEntry("domain", "example.org", "asked again", time.Time{}, "op1")
	require.NoError(t, err)
	require.NoError(t, repo.Create(ctx, again), "a removed site can be listed again")
	_, err = repo.Delete(ctx, again.ID)
	require.NoError(t, err)

	require.NoError(t, provider.Refresh(ctx))
	_, _, err = client.Get(ctx, "https://careers.example.org/jobs/3", nil)
	require.NoError(t, err)
}

// The kind is constrained in the schema too.
func TestOptOutList_RejectsUnknownKinds(t *testing.T) {
	ctx, repo, _ := setup(t)
	err := repo.Create(ctx, &optout.Entry{Kind: "robots", Value: "example.org", Reason: "x"})
	require.Error(t, err)
	require.NotErrorIs(t, err, optout.ErrExists)
}
