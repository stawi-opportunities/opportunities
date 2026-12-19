package business

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/apps/ats/service/models"
)

func TestNormalizePhone(t *testing.T) {
	cases := []struct {
		raw, country, want string
		ok                 bool
	}{
		{"0712 345 678", "KE", "+254712345678", true},
		{"+254 712-345-678", "KE", "+254712345678", true},
		{"254712345678", "KE", "+254712345678", true},
		{"712345678", "KE", "+254712345678", true},
		{"00254712345678", "KE", "+254712345678", true},
		{"0772 123456", "UG", "+256772123456", true},
		{"(0)712345678", "TZ", "+255712345678", true},
		{"0712345678", "", "", false},
		{"0712345678", "XX", "", false},
		{"call me", "KE", "", false},
		{"254712345678", "", "+254712345678", true},
		{"+0712345678", "KE", "", false},
		// Older ways of writing a number keep working without a plus.
		{"5215512345678", "", "+5215512345678", true},
		{"551187654321", "", "+551187654321", true},
		{"12345", "KE", "", false},
		{"+1234567890123456", "KE", "", false},
		{"", "KE", "", false},
	}
	for _, tc := range cases {
		got, ok := NormalizePhone(tc.raw, tc.country)
		assert.Equal(t, tc.ok, ok, tc.raw)
		assert.Equal(t, tc.want, got, tc.raw)
	}
}

func TestContactLeak(t *testing.T) {
	cases := map[string]string{
		"Pay 15,000 a month, 6 days a week from 8am to 5pm.": "",
		"Kazi ni Jumatatu hadi Jumamosi, mshahara 12000.":    "",
		"Call 0712 345 678 for details":                      "a phone number",
		"WhatsApp +254712345678":                             "a phone number",
		"Send CV to jobs@mama.co.ke":                         "an email address",
		"See https://example.org/job":                        "a web address",
		"Visit www.jobs.example":                             "a web address",
		"apply on mamajobs.co.ke":                            "a web address",
		"Mr.Kamau needs a driver":                            "",
		"Ages 18-35, KCSE 2015 or later":                     "",
		"Call 0712/345/678":                                  "a phone number",
		"Call 0712_345_678":                                  "a phone number",
		"Piga ０７１２３４５６７８":                                    "a phone number",
		"Pay 12,000 - 15,000 a month":                        "",
		"Pay 7000-15000 a month":                             "",
		"Salary 1,200,000 UGX":                               "",
		"Ring 254 712 345 678":                               "a phone number",
		"Call 0712 345678 / 0722 345678":                     "a phone number",
		"Pay 200000-250000 per year":                         "",
	}
	for text, want := range cases {
		assert.Equal(t, want, contactLeak(text, "KE"), text)
	}
	for _, tc := range []struct{ text, country, want string }{
		{"Call (415) 555-2671 to apply", "US", "a phone number"},
		{"WhatsApp 98765 43210", "IN", "a phone number"},
		{"Ligue (11) 91234-5678", "BR", "a phone number"},
		{"Tel 0171 2345678", "DE", "a phone number"},
		{"Pay 65000-80000 a month", "IN", ""},
		{"Salário de R$ 2.500 a 3.200 por mês", "BR", ""},
		{"Monday to Friday, 40 hours, start 05.01.2027", "DE", ""},
		{"98765 43210, 98765 43211", "IN", "a phone number"},
		{"Salary 35500 to 45750 a month", "IN", ""},
		{"Salary 98765 43210", "IN", ""},
		{"Pay 25000/- to 30000/- per month", "IN", ""},
		{"Pay Rs. 9876543210 a year", "IN", ""},
		{"Job ref 98765 43210", "IN", ""},
		{"Reference number 415-555-2671", "US", ""},
		{"Requisition ID: 4155552671", "US", ""},
		{"Salário R$ 2.500,00 - 3.200,00", "BR", ""},
		{"Gaji 12.500.000 sebulan", "ID", ""},
		{"Permit no. 202712011530", "EG", ""},
		{"Start 202712011530", "KE", ""},
		{"Reference: call 98765 43210", "IN", "a phone number"},
		{"My phone number is 98765 43210", "IN", "a phone number"},
		{"TEL 98765 43210", "IN", "a phone number"},
	} {
		assert.Equal(t, tc.want, contactLeak(tc.text, tc.country), tc.text)
	}
}

func TestValidatePost(t *testing.T) {
	now := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	base := PostInput{
		Occupation: " Cook ", Description: "Cook for a family of five in Kilimani, lunch and supper.",
		Town: "Nairobi", Country: "KE",
	}
	got, err := ValidatePost(base, now)
	require.NoError(t, err)
	assert.Equal(t, "Cook", got.Title)
	assert.Equal(t, "KE", got.Country)
	assert.Zero(t, got.PayMax)
	assert.Empty(t, got.PayCurrency, "no pay, no currency")

	withPay := base
	withPay.PayMin, withPay.PayPeriod = 800, "day"
	got, err = ValidatePost(withPay, now)
	require.NoError(t, err)
	assert.Equal(t, "KES", got.PayCurrency)

	// An employer anywhere: pay is in the currency of the job's country.
	for country, currency := range map[string]string{"US": "USD", "DE": "EUR", "IN": "INR", "BR": "BRL"} {
		withPay.Country, withPay.Town = country, "Springfield"
		got, err = ValidatePost(withPay, now)
		require.NoError(t, err, country)
		assert.Equal(t, country, got.Country)
		assert.Equal(t, currency, got.PayCurrency)
	}

	start := base
	start.StartDate = "2026-12-05"
	got, err = ValidatePost(start, now)
	require.NoError(t, err)
	require.NotNil(t, got.StartDate)

	bad := map[string]func(p *PostInput){
		"business link":  func(p *PostInput) { p.BusinessName = "mama.co.ke" },
		"bad type":       func(p *PostInput) { p.EmploymentType = "forever" },
		"bad currency":   func(p *PostInput) { p.PayMax, p.PayPeriod, p.PayCurrency = 10, "day", "money" },
		"start in past":  func(p *PostInput) { p.StartDate = "2026-11-01" },
		"negative pay":   func(p *PostInput) { p.PayMax, p.PayPeriod = -1, "day" },
		"long title":     func(p *PostInput) { p.Title = strings.Repeat("a", 81) },
		"bad country":    func(p *PostInput) { p.Country = "Kenya" },
		"no country":     func(p *PostInput) { p.Country = "" },
		"not a country":  func(p *PostInput) { p.Country = "ZZ" },
		"long text":      func(p *PostInput) { p.Description = strings.Repeat("a", PostDescriptionMax+1) },
		"bad start date": func(p *PostInput) { p.StartDate = "tomorrow" },
		"bidi in title":  func(p *PostInput) { p.Title = "Cook\u202e" },
		"phone in town":  func(p *PostInput) { p.Town = "Nairobi call 0712345678" },
		"phone in job":   func(p *PostInput) { p.Occupation, p.Title = "Cook 0712 345 678", "Cook needed" },
		"phone in name":  func(p *PostInput) { p.BusinessName = "Mama Shop 0712345678" },
	}
	for name, mutate := range bad {
		in := base
		mutate(&in)
		_, err := ValidatePost(in, now)
		assert.True(t, errors.Is(err, models.ErrInvalid), "%s: %v", name, err)
	}
}

func TestRenewable(t *testing.T) {
	now := time.Now().UTC()
	cases := []struct {
		name string
		p    models.Post
		want bool
	}{
		{"running, 25 days left: days can be added any time", models.Post{ExpiresAt: now.AddDate(0, 0, 25)}, true},
		{"running, 6 days left", models.Post{ExpiresAt: now.AddDate(0, 0, 6)}, true},
		{"awaiting its first payment", models.Post{ExpiresAt: now.AddDate(0, 0, 7), ClosedReason: models.PostUnpaid}, true},
		{"refunded", models.Post{ExpiresAt: now.AddDate(0, 0, 7), ClosedReason: models.PostRefunded}, false},
		{"expired yesterday", models.Post{ExpiresAt: now.AddDate(0, 0, -1), ClosedReason: models.PostExpired}, true},
		{"expired 61 days ago", models.Post{ExpiresAt: now.AddDate(0, 0, -61), ClosedReason: models.PostExpired}, false},
		{"closed by poster", models.Post{ExpiresAt: now.AddDate(0, 0, 3), ClosedReason: models.PostClosedByPoster}, false},
	}
	for _, tc := range cases {
		assert.Equal(t, tc.want, Renewable(&tc.p, now), tc.name)
	}
}

func TestValidDuration(t *testing.T) {
	cases := []struct {
		in   int32
		want int
		ok   bool
	}{
		{0, 7, true}, {7, 7, true}, {14, 14, true}, {30, 30, true},
		{21, 0, false}, {1, 0, false}, {-7, 0, false}, {365, 0, false},
	}
	for _, tc := range cases {
		got, err := validDuration(tc.in)
		if !tc.ok {
			assert.ErrorIs(t, err, models.ErrInvalid, "%d", tc.in)
			continue
		}
		assert.NoError(t, err, "%d", tc.in)
		assert.Equal(t, tc.want, got, "%d", tc.in)
	}
}

func TestListingDescriptionNamesBothLanguages(t *testing.T) {
	d := listingDescription("Cook for a family.", "Cook")
	assert.Contains(t, d, "Cook for a family.")
	assert.Contains(t, d, "Mpishi")
}
