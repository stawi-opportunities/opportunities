package main

import (
	"context"

	"github.com/pitabwire/util"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/billing"
	"github.com/stawi-opportunities/opportunities/pkg/fx"
)

// newRatesRefresher fetches the exchange rates from the two public sources.
// Their requests name no user and carry no key.
func newRatesRefresher(store *fx.Store) *fx.Refresher {
	return fx.NewRefresher(store,
		fx.NewFrankfurter(fx.FrankfurterURL),
		fx.NewCurrencyAPI(fx.CurrencyAPIURL, fx.CurrencyAPIFallbackURL),
		billing.MobileMoneyCurrencies())
}

// seedRates is the setup Job's first fetch of the exchange rates, so local
// prices work before the first daily refresh. It only runs while there are
// none, and never fails the Job: without rates everyone pays in USD.
func seedRates(ctx context.Context, db func(context.Context, bool) *gorm.DB) {
	store := fx.NewStore(db)
	last, err := store.Latest(ctx)
	if err == nil && len(last) > 0 {
		return
	}
	if err == nil {
		_, err = newRatesRefresher(store).Refresh(ctx)
	}
	if err != nil {
		util.Log(ctx).WithError(err).Warn("exchange rates: first fetch failed; the daily refresh tries again")
	}
}
