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
	// The board-default deadline rule is per source (crawlaccept), not here.
	if raw.Deadline == "" {
		t.Error("normalisation must not drop a deadline by itself")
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
	posted := scraped.AddDate(0, 0, -5)
	for _, days := range []int{7, 14, 28, 33, 60} {
		d := time.Date(2026, 11, 29, 0, 0, 0, 0, time.UTC).AddDate(0, 0, days)
		ext := domain.ExternalOpportunity{Title: "Nurse", ApplyURL: "https://x.test/a", Deadline: &d, PostedAt: &posted,
			AnchorLocation: &domain.Location{Country: "UG", Region: "Kampala"}}
		v := ExternalToVariant(ext, "src", "KE", "html", "en", scraped)
		if v.Deadline == "" {
			t.Errorf("deadline %d days out was dropped", days)
		}
		if v.Country != "UG" || v.Region != "Kampala" {
			t.Errorf("extracted location replaced: %q/%q", v.Country, v.Region)
		}
	}

	// Only the board's "Unspecified" pattern is a placeholder: Andorra as
	// country and region, no town, from a source in another country. A
	// genuine Andorran listing keeps its location.
	for _, c := range []struct {
		name, sourceCountry string
		loc                 domain.Location
		text                string
	}{
		{"a town in Andorra", "KE", domain.Location{Country: "AD", Region: "Andorra", City: "Andorra la Vella"}, "Andorra la Vella, AD"},
		{"a source with no country", "", domain.Location{Country: "AD", Region: "Andorra"}, "Andorra, AD"},
		{"an Andorran source", "AD", domain.Location{Country: "AD", Region: "Andorra"}, "Andorra, AD"},
		{"a region other than the country name", "KE", domain.Location{Country: "AD", Region: "Escaldes-Engordany"}, "Escaldes-Engordany, AD"},
	} {
		ext := domain.ExternalOpportunity{Title: "Ski Instructor", ApplyURL: "https://x.test/ad", LocationText: c.text, AnchorLocation: &c.loc}
		v := ExternalToVariant(ext, "src", c.sourceCountry, "html", "en", scraped)
		if v.Country != "AD" || v.LocationText != c.text {
			t.Errorf("%s: location = %q/%q, want it kept", c.name, v.Country, v.LocationText)
		}
	}
}

func TestIsBoardDefaultDeadline(t *testing.T) {
	scraped := time.Date(2026, 11, 29, 13, 34, 0, 0, time.UTC)
	tenDaysAgo := scraped.AddDate(0, 0, -10)
	today := time.Date(2026, 11, 29, 0, 0, 0, 0, time.UTC)
	cases := []struct {
		name     string
		deadline time.Time
		posted   *time.Time
		want     bool
	}{
		{"crawl day + 30", time.Date(2026, 12, 29, 0, 0, 0, 0, time.UTC), &tenDaysAgo, true},
		{"late in the day", time.Date(2026, 12, 29, 23, 59, 0, 0, time.UTC), &tenDaysAgo, true},
		{"board a timezone behind", time.Date(2026, 12, 28, 21, 0, 0, 0, time.UTC), &tenDaysAgo, true},
		{"board already on the next day", time.Date(2026, 12, 30, 0, 0, 0, 0, time.UTC), &tenDaysAgo, true},
		{"two days early", time.Date(2026, 12, 27, 0, 0, 0, 0, time.UTC), &tenDaysAgo, false},
		{"two days late", time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC), &tenDaysAgo, false},
		{"two weeks out", time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC), &tenDaysAgo, false},
		// Posted on the crawl day, posted + 30 may be the employer's own
		// deadline: kept until a later crawl shows it moving.
		{"posted today", time.Date(2026, 12, 29, 0, 0, 0, 0, time.UTC), &today, false},
		{"posting date unknown", time.Date(2026, 12, 29, 0, 0, 0, 0, time.UTC), nil, false},
	}
	for _, c := range cases {
		if got := IsBoardDefaultDeadline(c.deadline, c.posted, scraped); got != c.want {
			t.Errorf("%s: IsBoardDefaultDeadline(%s) = %v, want %v", c.name, c.deadline, got, c.want)
		}
	}
}
