package fx_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/fx"
)

var noon = time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)

func quote(currency, id string, micros int64, at time.Time) fx.Quote {
	return fx.Quote{Currency: currency, RateID: id, Micros: micros, At: at}
}

func TestQuote_UnitsRoundsToTheNearestUnit(t *testing.T) {
	for _, c := range []struct {
		currency string
		micros   int64
		usdCents int64
		want     int64
	}{
		{"KES", 130_230_000, 1100, 1433},     // 1432.53
		{"NGN", 1_393_090_000, 9700, 135130}, // 135129.73
		{"GHS", 11_902_000, 700, 83},         // 83.314
		{"UGX", 4_342_730_000, 1300, 56455},  // 56455.49
		{"GHS", 11_500_000, 100, 12},         // 11.5 rounds up
		{"KWD", 305_000, 100, 1},             // never a free purchase
		{"UGX", 4_342_730_000, 0, 0},
	} {
		require.Equal(t, c.want, quote(c.currency, "r", c.micros, noon).Units(c.usdCents), "%s %d", c.currency, c.usdCents)
	}
	require.Equal(t, int64(1027), quote("EUR", "r", 933_670, noon).Hundredths(1100))
	require.Zero(t, quote("XXX", "r", 1<<62, noon).Units(1<<62), "an overflow is no amount")
}

func TestTable_RatesAgeOutAndReplacedOnesAreHonouredForADay(t *testing.T) {
	replaced := noon.Add(-23 * time.Hour)
	long := noon.Add(-24 * time.Hour)
	day2, day1 := quote("KES", "day2", 129_000_000, noon.Add(-47*time.Hour)), quote("KES", "day1", 128_000_000, noon.Add(-70*time.Hour))
	day2.ReplacedAt, day1.ReplacedAt = &replaced, &long
	quotes := []fx.Quote{quote("KES", "day3", 130_000_000, replaced), day2, day1, quote("UGX", "old", 4_000_000_000, noon.Add(-73*time.Hour))}
	table := fx.NewTable(quotes, noon)

	cur, ok := table.Rate("kes")
	require.True(t, ok)
	require.Equal(t, "day3", cur.RateID)
	shown, ok := table.Shown("KES", "day2")
	require.True(t, ok)
	require.Equal(t, int64(129_000_000), shown.Micros)
	for _, id := range []string{"day1", "made-up", ""} {
		_, ok = table.Shown("KES", id)
		require.False(t, ok, id)
	}
	_, ok = table.Rate("UGX")
	require.False(t, ok, "a rate over 72 hours old is not used")

	_, ok = fx.NewTable(quotes, noon.Add(fx.MaxAge)).Shown("KES", "day3")
	require.False(t, ok, "nor is it honoured")
	_, ok = fx.Table{}.Rate("KES")
	require.False(t, ok)
}

func TestCurrencyOf(t *testing.T) {
	for country, want := range map[string]string{
		"DE": "EUR", "IN": "INR", "BR": "BRL", "JP": "JPY", "US": "USD", "KE": "KES", "NG": "NGN", "GH": "GHS", "ug": "UGX",
		"HR": "EUR", "BG": "EUR", "SL": "SLE", "EC": "USD", "SV": "USD", "PA": "USD", "ZW": "USD", "SN": "XOF", "CM": "XAF",
		"": "", "XX": "", "T1": "", "EU": "", "ZZ": "", "KEN": "",
	} {
		require.Equal(t, want, fx.CurrencyOf(country), country)
	}
}

func TestReader_KeepsTheLastReadAndRereadsForAnUnknownRate(t *testing.T) {
	var body string
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		if body == "" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()
	at := func(id string) string {
		return `{"quotes":[{"currency":"KES","rate_id":"` + id + `","micros":130000000,"at":"` + time.Now().UTC().Format(time.RFC3339) + `"}]}`
	}
	ctx := context.Background()
	r := fx.NewHTTPReader(srv.URL)
	now := time.Now()
	r.SetClock(func() time.Time { return now })

	_, ok := r.Table(ctx).Rate("KES")
	require.False(t, ok, "no rates before the first good read")
	body = at("a")
	now = now.Add(time.Minute)
	_, ok = r.Table(ctx).Rate("KES")
	require.True(t, ok)

	body = at("b")
	_, ok = r.TableWith(ctx, "KES", "b").Shown("KES", "b")
	require.False(t, ok, "read moments ago: not read again")
	now = now.Add(6 * time.Second)
	_, ok = r.TableWith(ctx, "KES", "b").Shown("KES", "b")
	require.True(t, ok)

	before := calls
	_ = r.Table(ctx)
	require.Equal(t, before, calls, "cached")
	body = ""
	now = now.Add(10 * time.Minute)
	_, ok = r.Table(ctx).Rate("KES")
	require.True(t, ok, "a failed read keeps the last one")
	now = now.Add(fx.MaxAge)
	_, ok = r.Table(ctx).Rate("KES")
	require.False(t, ok, "but a rate still ages out")

	require.Nil(t, fx.NewHTTPReader(" "))
	_, ok = (*fx.Reader)(nil).Table(ctx).Rate("KES")
	require.False(t, ok)
}

type memStore struct{ rows []fx.Record }

func (m *memStore) Latest(context.Context) (map[string]fx.Record, error) {
	out := map[string]fx.Record{}
	for _, r := range m.rows {
		if r.Status == fx.StatusAccepted {
			out[r.Currency] = r
		}
	}
	return out, nil
}

func (m *memStore) Held(_ context.Context, since time.Time) ([]fx.Record, error) {
	var out []fx.Record
	for _, r := range m.rows {
		if r.Status == fx.StatusHeld && !r.FetchedAt.Before(since) {
			out = append(out, r)
		}
	}
	return out, nil
}
func (m *memStore) Add(_ context.Context, rows []fx.Record) error {
	m.rows = append(m.rows, rows...)
	return nil
}
func (*memStore) Prune(context.Context, time.Time) error { return nil }

type fakeSource struct {
	rates map[string]fx.Observation
	err   error
}

func (*fakeSource) Name() string { return "fake" }
func (f *fakeSource) Rates(context.Context) (map[string]fx.Observation, error) {
	return f.rates, f.err
}

func TestRefresh_HoldsWhatFailsAChecks(t *testing.T) {
	ctx, now := context.Background(), noon
	store, primary, check := &memStore{}, &fakeSource{}, &fakeSource{}
	r := fx.NewRefresher(store, primary, check, []string{"KES", "NGN"}).WithClock(func() time.Time { return now })
	set := func(kes, kesCheck, eur int64) {
		primary.rates = map[string]fx.Observation{"KES": {Micros: kes, AsOf: now}, "EUR": {Micros: eur, AsOf: now}, "BTC": {Micros: 10, AsOf: now}}
		check.rates = map[string]fx.Observation{"KES": {Micros: kesCheck, AsOf: now}, "EUR": {Micros: eur, AsOf: now}}
	}
	current := func() int64 {
		last, _ := store.Latest(ctx)
		return last["KES"].Micros
	}

	set(130_000_000, 131_000_000, 930_000)
	res, err := r.Refresh(ctx)
	require.NoError(t, err)
	require.Equal(t, 2, res.Accepted, "a currency no country uses is not stored")
	require.Equal(t, []fx.HeldRate{{Currency: "NGN", Reason: "missing from the source"}}, res.Held)

	// The sources disagree.
	now = now.Add(24 * time.Hour)
	set(130_000_000, 140_000_000, 930_000)
	res, err = r.Refresh(ctx)
	require.NoError(t, err)
	require.Contains(t, res.Held, fx.HeldRate{Currency: "KES", Reason: "the two sources disagree"})

	// The second source has no rate, or the first an old one.
	delete(check.rates, "KES")
	res, _ = r.Refresh(ctx)
	require.Contains(t, res.Held, fx.HeldRate{Currency: "KES", Reason: "missing from the check source"})
	set(130_000_000, 130_000_000, 930_000)
	primary.rates["KES"] = fx.Observation{Micros: 130_000_000, AsOf: now.Add(-8 * 24 * time.Hour)}
	res, _ = r.Refresh(ctx)
	require.Contains(t, res.Held, fx.HeldRate{Currency: "KES", Reason: "the source's rate is too old"})

	// A jump both sources show is held the first day, also when the pass is
	// repeated, and accepted the next day.
	set(160_000_000, 161_000_000, 930_000)
	for range 2 {
		res, err = r.Refresh(ctx)
		require.NoError(t, err)
		require.Contains(t, res.Held, fx.HeldRate{Currency: "KES", Reason: "moved too far since the last accepted rate"})
	}
	require.Equal(t, int64(130_000_000), current())
	now = now.Add(24 * time.Hour)
	set(190_000_000, 190_000_000, 930_000) // not yesterday's level
	res, _ = r.Refresh(ctx)
	require.Len(t, res.Held, 2)
	now = now.Add(24 * time.Hour)
	set(188_000_000, 189_000_000, 930_000)
	_, err = r.Refresh(ctx)
	require.NoError(t, err)
	require.Equal(t, int64(188_000_000), current())

	// A source that cannot be read stores nothing.
	rows := len(store.rows)
	check.err = errors.New("down")
	_, err = r.Refresh(ctx)
	require.Error(t, err)
	check.err, primary.err = nil, errors.New("down")
	_, err = r.Refresh(ctx)
	require.Error(t, err)
	require.Len(t, store.rows, rows)

	// Nor does a table in which nothing passes count as a refresh.
	primary.err, check.rates = nil, nil
	_, err = r.Refresh(ctx)
	require.Error(t, err)
}

func TestSources_LeaveOutUnusableRates(t *testing.T) {
	ctx := context.Background()
	serve := func(status int, body string) string {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			require.Empty(t, r.Header.Get("Cookie"))
			w.WriteHeader(status)
			_, _ = w.Write([]byte(body))
		}))
		t.Cleanup(srv.Close)
		return srv.URL
	}
	rates, err := fx.NewFrankfurter(serve(200, `[
		{"date":"2026-12-18","base":"USD","quote":"KES","rate":130.23},
		{"date":"2026-12-18","base":"USD","quote":"NGN","rate":0},
		{"date":"2026-12-18","base":"USD","quote":"GHS","rate":-11.9},
		{"date":"2026-12-18","base":"EUR","quote":"UGX","rate":4000},
		{"date":"yesterday","base":"USD","quote":"TZS","rate":2500},
		{"date":"2026-12-18","base":"USD","quote":"USD","rate":1}]`)).Rates(ctx)
	require.NoError(t, err)
	require.Equal(t, map[string]fx.Observation{"KES": {Micros: 130_230_000, AsOf: time.Date(2026, 12, 18, 0, 0, 0, 0, time.UTC)}}, rates)
	for _, body := range []string{`[]`, `{}`, `<html>`} {
		_, err = fx.NewFrankfurter(serve(200, body)).Rates(ctx)
		require.Error(t, err, body)
	}

	rates, err = fx.NewCurrencyAPI(serve(404, ""), serve(200, `{"date":"2026-12-19","usd":{"kes":130.84,"1inch":19.7,"ngn":0}}`)).Rates(ctx)
	require.NoError(t, err)
	require.Len(t, rates, 1)
	require.Equal(t, int64(130_840_000), rates["KES"].Micros)
	_, err = fx.NewCurrencyAPI(serve(404, ""), serve(200, `{"usd":{"kes":1}}`)).Rates(ctx)
	require.Error(t, err)
}

func TestTable_About(t *testing.T) {
	q := func(currency string, perDollar float64) fx.Quote {
		return quote(currency, "r", int64(perDollar*1_000_000), noon)
	}
	table := fx.NewTable([]fx.Quote{q("EUR", 0.93367), q("INR", 92.21), q("BRL", 5.7049), q("JPY", 161.66), q("KES", 130.23),
		q("IDR", 16204), q("KWD", 0.305), q("CAD", 1.37)}, noon)
	for _, c := range []struct {
		country  string
		usdCents int64
		want     string
	}{
		{"DE", 1100, "€10"}, {"DE", 9700, "€91"}, {"IN", 1100, "₹1,010"}, {"BR", 700, "R$40"}, {"JP", 1100, "¥1,780"},
		{"KE", 1100, "KES 1,430"}, {"ID", 1100, "IDR 178,000"}, {"KW", 1100, "KWD 3.4"}, {"KW", 100, "KWD 0.31"}, {"CA", 700, "CA$9.6"},
		{"US", 1100, ""}, {"EC", 1100, ""}, {"", 1100, ""}, {"XX", 1100, ""}, {"NG", 1100, ""}, {"DE", 0, ""},
	} {
		require.Equal(t, c.want, table.About(c.country, c.usdCents), "%s %d", c.country, c.usdCents)
	}
}
