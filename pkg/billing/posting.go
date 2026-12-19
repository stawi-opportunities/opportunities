package billing

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/stawi-opportunities/opportunities/pkg/brand"
	"github.com/stawi-opportunities/opportunities/ui"
)

// Job posting is sold as one-time purchases the buyer pays for once: a
// number of posts, each staying up for one length. The lengths are periods
// of a priced unit (14 days, or 1 to 3 months of 30 days), and a purchase
// costs posts × periods × the unit's price: 1 post for a month is USD 13,
// 1 post for 3 months USD 39, 3 posts for a month USD 39, 4 posts of 14
// days USD 28. The prices live in ui/data/plans.json ("posting"), the file
// the pricing page and FAQ render, so the price shown is the price charged
// and changing a price is an edit to that file. Local prices are the
// locality's unit price times the same count (pricing.go).
//
// A purchase is named by its product id, "post_<days>d" for one post and
// "post_<days>d_x<posts>" for several: the checkout ledger keeps it, and
// what it grants (posts × one credit of <days>) is read back from it.

// PostingCatalog is the "posting" section of ui/data/plans.json.
type PostingCatalog struct {
	// FreePostDays is how long a poster's one free post stays up.
	FreePostDays int `json:"freePostDays"`
	// MaxPosts is the most posts one purchase holds.
	MaxPosts int `json:"maxPosts"`
	// Durations are the priced units a post's length is made of.
	Durations []PostDuration `json:"durations"`
}

// PostDuration is a priced unit of post length: a post runs for 1 to
// MaxPeriods back-to-back periods of Days, each costing USDCents.
type PostDuration struct {
	Days       int `json:"days"`
	USDCents   int `json:"usdCents"`
	MaxPeriods int `json:"maxPeriods"`
}

// PostingProduct is one posting purchase: Posts posts of Days each.
type PostingProduct struct {
	Plan
	Days  int
	Posts int
	// Periods is how many units of UnitDays one post's length is.
	Periods  int
	UnitDays int
}

// Units is how many unit prices the purchase costs (posts × periods).
func (p PostingProduct) Units() int { return p.Posts * p.Periods }

// UnitID is the price key of the purchase's unit ("post_30d"): what a
// locality prices.
func (p PostingProduct) UnitID() PlanID { return PostingProductID(p.UnitDays, 1) }

// ParsePostingCatalog reads the "posting" section of a plans.json document.
// The free length and the most posts per purchase are positive; units are
// positive with a positive price and at least one period; no two lengths
// on sale are the same number of days.
func ParsePostingCatalog(raw []byte) (PostingCatalog, error) {
	var doc struct {
		Posting *PostingCatalog `json:"posting"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return PostingCatalog{}, fmt.Errorf("posting catalog: %w", err)
	}
	if doc.Posting == nil {
		return PostingCatalog{}, errors.New("posting catalog: plans.json has no posting section")
	}
	c := *doc.Posting
	if c.FreePostDays <= 0 {
		return PostingCatalog{}, errors.New("posting catalog: freePostDays must be positive")
	}
	if c.MaxPosts <= 0 || c.MaxPosts > maxPostsLimit {
		return PostingCatalog{}, fmt.Errorf("posting catalog: maxPosts must be 1 to %d", maxPostsLimit)
	}
	if len(c.Durations) == 0 {
		return PostingCatalog{}, errors.New("posting catalog: no durations")
	}
	seen := map[int]bool{}
	for _, d := range c.Durations {
		if d.Days <= 0 || d.USDCents <= 0 || d.MaxPeriods <= 0 || d.Days*d.MaxPeriods > maxPostDays {
			return PostingCatalog{}, fmt.Errorf("posting catalog: bad duration %+v", d)
		}
		for k := 1; k <= d.MaxPeriods; k++ {
			if seen[d.Days*k] {
				return PostingCatalog{}, fmt.Errorf("posting catalog: %d days is on sale twice", d.Days*k)
			}
			seen[d.Days*k] = true
		}
	}
	return c, nil
}

// maxPostsLimit and maxPostDays bound what a product id may name, so a
// crafted id never grants an absurd number of credits or days.
const (
	maxPostsLimit = 50
	maxPostDays   = 366
)

var postingCatalog = func() PostingCatalog {
	c, err := ParsePostingCatalog(ui.PlansJSON)
	if err != nil {
		panic(err) // the embedded file is checked by TestPostingCatalog_IsPlansJSON
	}
	return c
}()

// Posting returns the posting catalog of the embedded ui/data/plans.json.
func Posting() PostingCatalog { return postingCatalog }

// lengthOf is the unit and number of periods a length on sale is made of.
func (c PostingCatalog) lengthOf(days int) (PostDuration, int, bool) {
	for _, d := range c.Durations {
		if days > 0 && days%d.Days == 0 && days/d.Days <= d.MaxPeriods {
			return d, days / d.Days, true
		}
	}
	return PostDuration{}, 0, false
}

// PostDays lists the post lengths on sale, shortest first.
func (c PostingCatalog) PostDays() []int {
	var out []int
	for _, d := range c.Durations {
		for k := 1; k <= d.MaxPeriods; k++ {
			out = append(out, d.Days*k)
		}
	}
	slices.Sort(out)
	return out
}

// PostPrice is the price of posts posts of days days in USD cents: posts ×
// periods × the unit price. ok is false for a length or count not on sale.
func (c PostingCatalog) PostPrice(days, posts int) (int, bool) {
	unit, periods, ok := c.lengthOf(days)
	if !ok || posts < 1 || posts > c.MaxPosts {
		return 0, false
	}
	return unit.USDCents * periods * posts, true
}

// PostingProductID names the product of posts posts of days days:
// "post_14d" for one post, "post_30d_x3" for three.
func PostingProductID(days, posts int) PlanID {
	id := "post_" + strconv.Itoa(days) + "d"
	if posts > 1 {
		id += "_x" + strconv.Itoa(posts)
	}
	return PlanID(id)
}

var postingIDPattern = regexp.MustCompile(`^post_([1-9][0-9]{0,2})d(?:_x([1-9][0-9]?))?$`)

// ParsePostingProductID reads what a posting product id grants: posts
// posts of days days. It reads any well-formed id, on sale or not (a
// purchase from an earlier price list: a 7-day post, a pack of 5), so
// what was paid for is always granted and refunds always find it.
func ParsePostingProductID(id PlanID) (days, posts int, ok bool) {
	m := postingIDPattern.FindStringSubmatch(strings.ToLower(strings.TrimSpace(string(id))))
	if m == nil {
		return 0, 0, false
	}
	days, _ = strconv.Atoi(m[1])
	posts = 1
	if m[2] != "" {
		posts, _ = strconv.Atoi(m[2])
	}
	if days > maxPostDays || posts > maxPostsLimit {
		return 0, 0, false
	}
	return days, posts, true
}

// lengthName is a length as people read it: "14 days", "1 month",
// "3 months".
func lengthName(unit PostDuration, periods, days int) string {
	if unit.Days == 30 {
		if periods == 1 {
			return "1 month"
		}
		return strconv.Itoa(periods) + " months"
	}
	return strconv.Itoa(days) + " days"
}

// product is the on-sale product of posts posts of days days.
func (c PostingCatalog) product(days, posts int) (PostingProduct, bool) {
	cents, ok := c.PostPrice(days, posts)
	if !ok {
		return PostingProduct{}, false
	}
	unit, periods, _ := c.lengthOf(days)
	length := lengthName(unit, periods, days)
	name := "Job post, " + length
	desc := fmt.Sprintf("One job post on %s for %s.", brand.Name, length)
	if posts > 1 {
		name = fmt.Sprintf("%d job posts, %s each", posts, length)
		desc = fmt.Sprintf("%d job posts on %s, %s each.", posts, brand.Name, length)
	}
	return PostingProduct{
		Plan: Plan{
			ID: PostingProductID(days, posts), Name: name, Description: desc,
			Interval: "once", Amount: cents / 100, Currency: CurrencyUSD, USDCents: cents,
			Recurrence: RecurrenceOneTime,
		},
		Days: days, Posts: posts, Periods: periods, UnitDays: unit.Days,
	}, true
}

// Products lists the one-post product of every length on sale, shortest
// first: the unit prices a buyer multiplies by the number of posts.
func (c PostingCatalog) Products() []PostingProduct {
	var out []PostingProduct
	for _, days := range c.PostDays() {
		if p, ok := c.product(days, 1); ok {
			out = append(out, p)
		}
	}
	return out
}

// PostingProductByID returns the on-sale posting product id names (a
// length and number of posts the catalog sells).
func PostingProductByID(id PlanID) (PostingProduct, bool) {
	days, posts, ok := ParsePostingProductID(id)
	if !ok {
		return PostingProduct{}, false
	}
	return postingCatalog.product(days, posts)
}

// IsPostingProduct reports whether id is a job posting product, on sale or
// from an earlier price list.
func IsPostingProduct(id PlanID) bool {
	_, _, ok := ParsePostingProductID(id)
	return ok
}
