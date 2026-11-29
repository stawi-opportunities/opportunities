package normalize

import (
	"testing"
	"time"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
)

// brighterMondayUnspecified is a listing as BrighterMonday's JSON-LD
// describes one with no location: addressCountry "AD", addressRegion
// "Andorra" (the first entry of its country list), validThrough set to
// the render day plus 30 days, and a shouted, entity-escaped title.
func brighterMondayUnspecified(scraped time.Time) domain.ExternalOpportunity {
	deadline := time.Date(scraped.Year(), scraped.Month(), scraped.Day(), 0, 0, 0, 0, time.UTC).AddDate(0, 0, 30)
	posted := scraped.AddDate(0, 0, -10)
	return domain.ExternalOpportunity{
		Kind:           "job",
		Title:          "IT OFFICER – SOFTWARE DEVELOPMENT &amp; DIGITAL TRANSFORMATION",
		IssuingEntity:  "Esquire &amp; Partners",
		ApplyURL:       "https://www.brightermonday.co.ke/listings/it-officer-abc",
		LocationText:   "Andorra, AD",
		AnchorLocation: &domain.Location{Country: "AD", Region: "Andorra"},
		PostedAt:       &posted,
		Deadline:       &deadline,
	}
}

func TestExternalToVariant_CleansBoardPlaceholders(t *testing.T) {
	scraped := time.Date(2026, 11, 29, 13, 34, 0, 0, time.UTC)
	ext := brighterMondayUnspecified(scraped)
	raw := ExternalToVariant(ext, "src", "KE", "html", "en", scraped)

	if raw.Title != "IT Officer – Software Development & Digital Transformation" {
		t.Errorf("title = %q", raw.Title)
	}
	if raw.Company != "Esquire & Partners" {
		t.Errorf("company = %q", raw.Company)
	}
	if raw.Country != "KE" || raw.Region != "" || raw.LocationText != "KE" {
		t.Errorf("location = %q/%q/%q, want the source country KE and no Andorra", raw.Country, raw.Region, raw.LocationText)
	}
	if raw.Deadline != "" {
		t.Errorf("deadline = %q: a validThrough of crawl day + 30 is the board's default, not a deadline", raw.Deadline)
	}

	// Identity and change detection are computed from the listing as
	// extracted, so cleaning does not fork existing rows or re-peel them.
	plain := ext
	plain.Title = "IT OFFICER – SOFTWARE DEVELOPMENT &amp; DIGITAL TRANSFORMATION"
	v2 := ExternalToVariant(plain, "src", "KE", "html", "en", scraped.Add(time.Hour))
	if v2.HardKey != raw.HardKey {
		t.Error("hard key changed between crawls")
	}
	wantKey := domain.BuildHardKey("Esquire &amp; Partners", ext.Title, "Andorra, AD", raw.ExternalID)
	if raw.HardKey != wantKey {
		t.Error("hard key must hash the extracted (uncleaned) title, employer and location")
	}
}

func TestExternalToVariant_KeepsRealDeadlinesAndCountries(t *testing.T) {
	scraped := time.Date(2026, 11, 29, 13, 34, 0, 0, time.UTC)
	for _, days := range []int{7, 14, 28, 33, 60} {
		d := time.Date(2026, 11, 29, 0, 0, 0, 0, time.UTC).AddDate(0, 0, days)
		ext := domain.ExternalOpportunity{Title: "Nurse", ApplyURL: "https://x.test/a", Deadline: &d,
			AnchorLocation: &domain.Location{Country: "UG", Region: "Kampala"}}
		v := ExternalToVariant(ext, "src", "KE", "html", "en", scraped)
		if v.Deadline == "" {
			t.Errorf("deadline %d days out was dropped", days)
		}
		if v.Country != "UG" || v.Region != "Kampala" {
			t.Errorf("extracted location replaced: %q/%q", v.Country, v.Region)
		}
	}

	// Andorra with no source country to fall back to: unknown, not Andorra.
	ext := brighterMondayUnspecified(scraped)
	v := ExternalToVariant(ext, "src", "", "html", "en", scraped)
	if v.Country != "" || v.Region != "" || v.LocationText != "" {
		t.Errorf("location = %q/%q/%q, want empty", v.Country, v.Region, v.LocationText)
	}
}

func TestIsBoardDefaultDeadline(t *testing.T) {
	scraped := time.Date(2026, 11, 29, 13, 34, 0, 0, time.UTC)
	cases := []struct {
		deadline time.Time
		want     bool
	}{
		{time.Date(2026, 12, 29, 0, 0, 0, 0, time.UTC), true},
		{time.Date(2026, 12, 29, 23, 59, 0, 0, time.UTC), true},
		{time.Date(2026, 12, 28, 21, 0, 0, 0, time.UTC), true}, // render in a UTC+3 timezone
		{time.Date(2026, 12, 27, 0, 0, 0, 0, time.UTC), false},
		{time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC), false},
		{time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC), false},
	}
	for _, c := range cases {
		if got := IsBoardDefaultDeadline(c.deadline, scraped); got != c.want {
			t.Errorf("IsBoardDefaultDeadline(%s) = %v, want %v", c.deadline, got, c.want)
		}
	}
}
