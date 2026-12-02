//go:build integration

package catalogfix_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/catalogfix"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

// Rows as the live catalogue held them: names for countries, and no country
// at all for boards that only send a location text.
func TestRun_NormalisesCountries(t *testing.T) {
	ctx := context.Background()
	db := testhelpers.PostgresContainer(t, ctx)
	g, err := gorm.Open(postgres.New(postgres.Config{Conn: db}), &gorm.Config{})
	require.NoError(t, err)

	lastSeen := time.Date(2026, 11, 29, 13, 0, 0, 0, time.UTC)
	loc := func(s string) map[string]any { return map[string]any{"location_text": s} }
	seed(t, ctx, db, lastSeen, []row{
		{id: "za-name", source: "s1", kind: "job", title: "Teller", country: "SOUTH AFRICA",
			attrs: map[string]any{"location_text": "Johannesburg", "country": "SOUTH AFRICA"}},
		{id: "lower", source: "s1", kind: "job", title: "Clerk", country: "ke", attrs: map[string]any{"country": "ke"}},
		{id: "london", source: "s2", kind: "job", title: "Analyst", attrs: loc("London")},
		{id: "paris", source: "s2", kind: "job", title: "Analyst", attrs: loc("Paris, Île-de-France, France")},
		{id: "uk-only", source: "s2", kind: "job", title: "Analyst", attrs: loc("UK Only")},
		{id: "remote", source: "s2", kind: "job", title: "Analyst", attrs: loc("Remote")},
		{id: "no-text", source: "s2", kind: "job", title: "Analyst"},
		{id: "garbage", source: "s2", kind: "job", title: "Analyst", country: "Worldwide",
			attrs: map[string]any{"location_text": "Worldwide", "country": "Worldwide"}},
		{id: "uk-code", source: "s2", kind: "job", title: "Analyst", country: "UK", attrs: map[string]any{"country": "UK"}},
		{id: "eu-code", source: "s2", kind: "job", title: "Analyst", country: "EU", attrs: map[string]any{"country": "EU"}},
		{id: "xx-code", source: "s2", kind: "job", title: "Analyst", country: "XX", attrs: map[string]any{"country": "XX"}},
		{id: "paris-tx", source: "s2", kind: "job", title: "Analyst", attrs: loc("Paris, TX")},
		{id: "cambridge-ma", source: "s2", kind: "job", title: "Analyst", attrs: loc("Cambridge, MA")},
		{id: "london-on", source: "s2", kind: "job", title: "Analyst", attrs: loc("London, ON")},
		{id: "clean", source: "s3", kind: "job", title: "Driver", country: "NG", attrs: loc("Berlin")},
	})

	rep, err := catalogfix.Run(ctx, g)
	require.NoError(t, err)

	za := load(t, ctx, db, "za-name")
	require.Equal(t, "ZA", za.Country)
	require.Equal(t, "ZA", za.Attrs["country"])
	require.Equal(t, "KE", load(t, ctx, db, "lower").Country)
	require.Equal(t, "GB", load(t, ctx, db, "london").Country)
	require.Equal(t, "GB", load(t, ctx, db, "london").Attrs["country"])
	require.Equal(t, "FR", load(t, ctx, db, "paris").Country)
	require.Equal(t, "GB", load(t, ctx, db, "uk-only").Country)
	require.Empty(t, load(t, ctx, db, "remote").Country, "nothing to infer from: left unknown")
	require.Empty(t, load(t, ctx, db, "no-text").Country)
	garbage := load(t, ctx, db, "garbage")
	require.Empty(t, garbage.Country, "a value naming no country is cleared")
	require.NotContains(t, garbage.Attrs, "country")
	require.Equal(t, "NG", load(t, ctx, db, "clean").Country, "a stored code is never second-guessed")
	require.Equal(t, "GB", load(t, ctx, db, "uk-code").Country, "UK is not an ISO code: normalised")
	require.Equal(t, "GB", load(t, ctx, db, "uk-code").Attrs["country"])
	for _, id := range []string{"eu-code", "xx-code"} {
		got := load(t, ctx, db, id)
		require.Empty(t, got.Country, id+" names no country: cleared")
		require.NotContains(t, got.Attrs, "country")
	}
	require.Equal(t, "US", load(t, ctx, db, "paris-tx").Country, "a state is not the city's country")
	require.Empty(t, load(t, ctx, db, "cambridge-ma").Country, "ambiguous: left unknown")
	require.Equal(t, "CA", load(t, ctx, db, "london-on").Country)
	require.Equal(t, 11, rep.Countries)

	again, err := catalogfix.Run(ctx, g)
	require.NoError(t, err)
	require.Zero(t, again.Countries, "idempotent")
}
