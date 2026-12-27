package billing

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/stawi-opportunities/opportunities/pkg/fx"
	"github.com/stawi-opportunities/opportunities/ui"
)

// Prices. Every product has one price, in US dollars (ui/data/plans.json);
// a card is always charged that. Where mobile money collects in the payer's
// country (the edge's CF-IPCountry header: Cloudflare sets it and the API is
// reachable only through the Cloudflare tunnel) the payer may pay the same
// price in their own currency, at the day's exchange rate (pkg/fx) and
// rounded to the nearest whole unit. No local price is kept anywhere. A
// currency without a usable rate is not charged: the payer pays by card in
// US dollars.

// methodCard is the hosted checkout's card method key.
const methodCard = "card"

// CurrencyUSD is the price list's currency and the card's charge currency.
const CurrencyUSD = fx.USD

// minorPerMajor is the ledger unit: hundredths of the currency unit for
// every currency (amount_cents; KES 1,433 is 143300, UGX 47,770 is 4777000).
const minorPerMajor = 100

// ErrCurrencyNotOffered means the payer asked to pay in a currency their
// country is never offered (only its own, by mobile money, and USD by card).
var ErrCurrencyNotOffered = errors.New("billing: currency not offered for this country")

// ErrPriceChanged means the local amount the payer was shown can no longer
// be charged: its rate was replaced too long ago, or mobile money is not
// available to them now. Nothing is charged until they accept the new price.
var ErrPriceChanged = errors.New("billing: the price shown has changed")

// Price is what a checkout charges and which payment methods it offers.
type Price struct {
	// AmountMinor is hundredths of the currency unit (ledger units).
	AmountMinor int64
	// Currency is the ISO 4217 code.
	Currency string
	// Methods are the hosted checkout method keys a session for the price
	// asks for.
	Methods []string
	// USDCents is the product's price in US cents.
	USDCents int64
	// Rate is the rate AmountMinor was worked out at; zero for a price in
	// US dollars.
	Rate fx.Quote
}

// Amount is the decimal major-unit amount checkout sessions take
// ("1300.00", "10.00").
func (p Price) Amount() string {
	return strconv.FormatInt(p.AmountMinor/minorPerMajor, 10) + "." + fmt.Sprintf("%02d", p.AmountMinor%minorPerMajor)
}

// MobileMoneyPricing is the "mobileMoney" section of ui/data/plans.json.
type MobileMoneyPricing struct {
	// Countries may pay by mobile money in their own currency, while the
	// provider's live capability says it collects there.
	Countries []string `json:"countries"`
	// MarginPercent is added to the exchange rate before charging. The one
	// place a margin is set; 0 charges the rate as it is.
	MarginPercent int64 `json:"marginPercent"`
}

// maxMarginPercent refuses a mistyped margin.
const maxMarginPercent = 20

// ParseMobileMoneyPricing reads the "mobileMoney" section of a plans.json
// document: distinct ISO 3166-1 alpha-2 countries, each with a currency of
// its own that is not the US dollar, and a margin of 0 to 20 percent.
func ParseMobileMoneyPricing(raw []byte) (MobileMoneyPricing, error) {
	var doc struct {
		MobileMoney MobileMoneyPricing `json:"mobileMoney"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return MobileMoneyPricing{}, fmt.Errorf("mobile money pricing: %w", err)
	}
	out := doc.MobileMoney
	if out.MarginPercent < 0 || out.MarginPercent > maxMarginPercent {
		return MobileMoneyPricing{}, fmt.Errorf("mobile money pricing: margin %d%% is not 0 to %d", out.MarginPercent, maxMarginPercent)
	}
	for i, c := range out.Countries {
		if c != strings.ToUpper(c) || slices.Contains(out.Countries[:i], c) {
			return MobileMoneyPricing{}, fmt.Errorf("mobile money pricing: bad or repeated country %q", c)
		}
		if cur := fx.CurrencyOf(c); cur == "" || cur == CurrencyUSD {
			return MobileMoneyPricing{}, fmt.Errorf("mobile money pricing: %q has no currency of its own", c)
		}
	}
	return out, nil
}

var mobileMoneyPricing = func() MobileMoneyPricing {
	m, err := ParseMobileMoneyPricing(ui.PlansJSON)
	if err != nil {
		panic(err) // the embedded file is checked by TestMobileMoneyPricing_PlansJSON
	}
	return m
}()

// MobileMoneyCurrencies lists the currencies mobile money may charge: the
// ones whose rates must not fail unnoticed.
func MobileMoneyCurrencies() []string {
	out := make([]string, 0, len(mobileMoneyPricing.Countries))
	for _, c := range mobileMoneyPricing.Countries {
		if cur := fx.CurrencyOf(c); !slices.Contains(out, cur) {
			out = append(out, cur)
		}
	}
	return out
}

// LocalCurrency is the currency a payer in country may pay in by mobile
// money, or "" when the country is charged in US dollars only.
func LocalCurrency(country string) string {
	country = strings.ToUpper(strings.TrimSpace(country))
	if !slices.Contains(mobileMoneyPricing.Countries, country) {
		return ""
	}
	return fx.CurrencyOf(country)
}

// ChargeRate is the rate mobile money is charged at: the day's rate plus
// the margin. Every charged amount, and every amount a page works out from
// a rate we send it, uses this rate.
func ChargeRate(q fx.Quote) fx.Quote {
	q.Micros += q.Micros * mobileMoneyPricing.MarginPercent / 100
	return q
}

// usdPrice is the price-list price, paid by card.
func usdPrice(plan Plan) Price {
	return Price{AmountMinor: int64(plan.USDCents), Currency: CurrencyUSD, Methods: CheckoutMethods(), USDCents: int64(plan.USDCents)}
}

// localPrice is plan's price at rate (a ChargeRate), in whole units of its
// currency, paid by mobile money. A purchase of several posts or months is
// converted from its total in US dollars, so it is rounded once. False when
// the rate gives no amount.
func localPrice(plan Plan, rate fx.Quote) (Price, bool) {
	units := rate.Units(int64(plan.USDCents))
	if units <= 0 {
		return Price{}, false
	}
	return Price{
		AmountMinor: units * minorPerMajor,
		Currency:    rate.Currency,
		Methods:     []string{methodMobileMoney},
		USDCents:    int64(plan.USDCents),
		Rate:        rate,
	}, true
}

// Market is what can be charged right now beside card in US dollars: the
// day's rates and where mobile money collects. The zero Market charges card
// in US dollars everywhere.
type Market struct {
	Rates fx.Table
	// MobileMoney is where mobile money collects; empty when unknown.
	MobileMoney []MobileMoneyLocality
}

// Markets reads the Market of a moment. The zero Markets charges card in US
// dollars everywhere.
type Markets struct {
	Rates       fx.Rates
	MobileMoney MobileMoneyCapability
}

// For is what a payer in country can be charged now. rateID is the rate of
// the amount they were shown, if any.
func (m Markets) For(ctx context.Context, country, rateID string) Market {
	var out Market
	currency := LocalCurrency(country)
	if m.Rates != nil {
		out.Rates = m.Rates.TableWith(ctx, currency, rateID)
	}
	if currency != "" && m.MobileMoney != nil {
		out.MobileMoney = m.MobileMoney.Localities(ctx)
	}
	return out
}

// LocalRate is the rate a payer in country may be charged at by mobile
// money: the country is enabled, its currency has a usable rate, and the
// provider collects there now.
func (m Market) LocalRate(country string) (fx.Quote, bool) {
	rate, ok := m.chargeRate(country)
	if !ok || !mobileMoneyServes(PayerReach{Market: m, Anonymous: true}, country, rate.Currency) {
		return fx.Quote{}, false
	}
	return rate, true
}

// chargeRate is the ChargeRate of country's mobile money currency; false
// when it has none, or no usable rate.
func (m Market) chargeRate(country string) (fx.Quote, bool) {
	q, ok := m.Rates.Rate(LocalCurrency(country))
	return ChargeRate(q), ok
}

// PriceOptions lists what a payer in country may pay plan in, the default
// first: by mobile money in their own currency where that is possible now,
// then by card in US dollars.
func (m Market) PriceOptions(plan Plan, country string) []Price {
	usd := usdPrice(plan)
	if rate, ok := m.LocalRate(country); ok {
		if local, ok := localPrice(plan, rate); ok {
			return []Price{local, usd}
		}
	}
	return []Price{usd}
}

// PriceToday is plan's price as a message states it: in US dollars, with
// what mobile money charges for it today where it is offered: "US$11 (KES
// 1,433 today)". Not for a page that sells: the amount is only known to hold
// for the day.
func (m Market) PriceToday(plan Plan, country string) string {
	options := m.PriceOptions(plan, country)
	usd := FormatPrice(int64(plan.USDCents), CurrencyUSD)
	if options[0].Currency == CurrencyUSD {
		return usd
	}
	return usd + " (" + FormatPrice(options[0].AmountMinor, options[0].Currency) + " today)"
}

// MethodsFor lists the hosted checkout methods a payment in currency asks
// for: card for US dollars, mobile money for any other currency.
func MethodsFor(currency string) []string {
	if normCurrency(currency) == CurrencyUSD {
		return CheckoutMethods()
	}
	return []string{methodMobileMoney}
}

// FormatAmount renders ledger units as the payer reads them: thousands
// separators and no decimals for a whole amount (130000 → "1,300",
// 250 → "2.50").
func FormatAmount(minor int64) string {
	neg := minor < 0
	if neg {
		minor = -minor
	}
	whole := strconv.FormatInt(minor/minorPerMajor, 10)
	var b strings.Builder
	for i, c := range whole {
		if i > 0 && (len(whole)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(c)
	}
	out := b.String()
	if frac := minor % minorPerMajor; frac != 0 {
		out = fmt.Sprintf("%s.%02d", out, frac)
	}
	if neg {
		return "-" + out
	}
	return out
}

// FormatPrice renders a price for people: "US$11", "KES 1,433".
func FormatPrice(minor int64, currency string) string {
	currency = strings.ToUpper(strings.TrimSpace(currency))
	if currency == CurrencyUSD {
		return "US$" + FormatAmount(minor)
	}
	return currency + " " + FormatAmount(minor)
}

// Payer is where a checkout's payer is (their edge country), the currency
// they chose ("" for the country's default) and the rate of the local amount
// they were shown ("" for none). Connect handlers put it on the context
// (WithPayer) for business code that opens checkouts.
type Payer struct {
	Country  string
	Currency string
	RateID   string
}

type payerKey struct{}

// WithPayer returns ctx carrying p.
func WithPayer(ctx context.Context, p Payer) context.Context {
	return context.WithValue(ctx, payerKey{}, Payer{
		Country:  strings.ToUpper(strings.TrimSpace(p.Country)),
		Currency: strings.ToUpper(strings.TrimSpace(p.Currency)),
		RateID:   strings.TrimSpace(p.RateID),
	})
}

// PayerFromContext is the payer WithPayer set; zero (USD default) when none.
func PayerFromContext(ctx context.Context) Payer {
	p, _ := ctx.Value(payerKey{}).(Payer)
	return p
}
