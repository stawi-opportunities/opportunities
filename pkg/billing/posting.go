package billing

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/stawi-opportunities/opportunities/pkg/brand"
	"github.com/stawi-opportunities/opportunities/ui"
)

// Job posting is sold as one-time products: a post that stays up for a
// number of days, alone or in a pack of several posts of that length at a
// discount. The prices live in ui/data/plans.json ("posting"), the file the
// pricing page and FAQ render, so the price shown is the price charged and
// changing a price is an edit to that file.
//
// A pack is per duration (5 posts of 14 days, not 5 posts of mixed
// lengths): every catalog entry is one fixed-price product, which is what
// the checkout ledger records and the hosted checkout charges.

// PostingCatalog is the "posting" section of ui/data/plans.json.
type PostingCatalog struct {
	// FreePostDays is how long a poster's one free post stays up.
	FreePostDays int `json:"freePostDays"`
	// Durations are the lengths a post can be bought for, each with the
	// price of one post.
	Durations []PostDuration `json:"durations"`
	// Packs are the volume discounts (Posts > 1).
	Packs []PostPack `json:"packs"`
}

// PostDuration is one post length and the price of one post of it.
type PostDuration struct {
	Days     int `json:"days"`
	USDCents int `json:"usdCents"`
}

// PostPack is a volume discount: Posts posts of one length for
// DiscountPercent off.
type PostPack struct {
	Posts           int `json:"posts"`
	DiscountPercent int `json:"discountPercent"`
}

// PostingProduct is one sellable posting product.
type PostingProduct struct {
	Plan
	Days            int
	Posts           int
	DiscountPercent int
}

// ParsePostingCatalog reads the "posting" section of a plans.json document.
// Durations must be distinct and positive with a positive price; packs must
// hold more than one post with a discount below 100%.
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
	if len(c.Durations) == 0 {
		return PostingCatalog{}, errors.New("posting catalog: no durations")
	}
	seen := map[int]bool{}
	for _, d := range c.Durations {
		if d.Days <= 0 || d.USDCents <= 0 || seen[d.Days] {
			return PostingCatalog{}, fmt.Errorf("posting catalog: bad duration %+v", d)
		}
		seen[d.Days] = true
	}
	if !seen[c.FreePostDays] {
		return PostingCatalog{}, fmt.Errorf("posting catalog: freePostDays %d is not one of the durations", c.FreePostDays)
	}
	packs := map[int]bool{}
	for _, p := range c.Packs {
		if p.Posts <= 1 || p.DiscountPercent < 0 || p.DiscountPercent >= 100 || packs[p.Posts] {
			return PostingCatalog{}, fmt.Errorf("posting catalog: bad pack %+v", p)
		}
		packs[p.Posts] = true
	}
	return c, nil
}

var postingCatalog = func() PostingCatalog {
	c, err := ParsePostingCatalog(ui.PlansJSON)
	if err != nil {
		panic(err) // the embedded file is checked by TestPostingCatalog_IsPlansJSON
	}
	return c
}()

// Posting returns the posting catalog of the embedded ui/data/plans.json.
func Posting() PostingCatalog { return postingCatalog }

// PostDays lists the post lengths on sale, shortest first.
func (c PostingCatalog) PostDays() []int {
	out := make([]int, len(c.Durations))
	for i, d := range c.Durations {
		out[i] = d.Days
	}
	slices.Sort(out)
	return out
}

// PackPrice is the price of posts posts of one duration in USD cents:
// posts × the one-post price, less the pack's discount (rounded to the
// nearest cent). ok is false for a duration or pack size not on sale.
func (c PostingCatalog) PackPrice(days, posts int) (int, bool) {
	unit := 0
	for _, d := range c.Durations {
		if d.Days == days {
			unit = d.USDCents
		}
	}
	if unit == 0 {
		return 0, false
	}
	if posts == 1 {
		return unit, true
	}
	for _, p := range c.Packs {
		if p.Posts == posts {
			gross := unit * posts * (100 - p.DiscountPercent)
			return (gross + 50) / 100, true
		}
	}
	return 0, false
}

// PostingProductID names the product of posts posts of days days:
// "post_14d" for one post, "post_14d_x5" for a pack of five.
func PostingProductID(days, posts int) PlanID {
	id := "post_" + strconv.Itoa(days) + "d"
	if posts > 1 {
		id += "_x" + strconv.Itoa(posts)
	}
	return PlanID(id)
}

// Products lists every posting product: each duration alone, then in each
// pack, shortest duration first.
func (c PostingCatalog) Products() []PostingProduct {
	sizes := []int{1}
	discounts := map[int]int{1: 0}
	for _, p := range c.Packs {
		sizes = append(sizes, p.Posts)
		discounts[p.Posts] = p.DiscountPercent
	}
	slices.Sort(sizes)
	var out []PostingProduct
	for _, days := range c.PostDays() {
		for _, n := range sizes {
			cents, _ := c.PackPrice(days, n)
			name := fmt.Sprintf("Job post, %d days", days)
			desc := fmt.Sprintf("One job post on %s for %d days.", brand.Name, days)
			if n > 1 {
				name = fmt.Sprintf("%d job posts, %d days each", n, days)
				desc = fmt.Sprintf("%d job posts of %d days each, %d%% off.", n, days, discounts[n])
			}
			out = append(out, PostingProduct{
				Plan: Plan{
					ID: PostingProductID(days, n), Name: name, Description: desc,
					Interval: "once", Amount: cents / 100, Currency: "USD", USDCents: cents,
				},
				Days: days, Posts: n, DiscountPercent: discounts[n],
			})
		}
	}
	return out
}

// PostingProductByID returns the posting product id names.
func PostingProductByID(id PlanID) (PostingProduct, bool) {
	want := PlanID(strings.ToLower(strings.TrimSpace(string(id))))
	for _, p := range postingCatalog.Products() {
		if p.ID == want {
			return p, true
		}
	}
	return PostingProduct{}, false
}

// IsPostingProduct reports whether id is a job posting product.
func IsPostingProduct(id PlanID) bool {
	_, ok := PostingProductByID(id)
	return ok
}

func init() {
	// Posting products are one-time purchases on the existing checkout
	// path: the gateway and the activator treat them like the ATS report.
	for _, p := range postingCatalog.Products() {
		oneTimeProducts = append(oneTimeProducts, p.Plan)
	}
}
