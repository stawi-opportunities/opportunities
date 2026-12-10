package normalize

import (
	"strings"
	"testing"
	"time"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/publish"
)

func TestExternalToVariant_PreservesExplicitHowToApply(t *testing.T) {
	ext := domain.ExternalOpportunity{
		Kind:          "job",
		ExternalID:    "job-apply-split",
		Title:         "Engineer",
		IssuingEntity: "Acme",
		Description:   "## Role\n\nBuild things.",
		HowToApply:    "Email jobs@acme.test",
		ApplyURL:      "https://acme.test/apply",
	}
	v := ExternalToVariant(ext, "src", "KE", "api", "en", time.Now().UTC())
	if !strings.Contains(v.Description, "Build things") {
		t.Fatalf("description missing role body: %q", v.Description)
	}
	if !strings.Contains(v.HowToApply, "jobs@acme.test") {
		t.Fatalf("how_to_apply missing email: %q", v.HowToApply)
	}
	// Does not heuristically peel when HowToApply was already provided.
	if strings.Contains(v.Description, "jobs@acme.test") {
		t.Fatalf("description should not contain apply email: %q", v.Description)
	}
}

// TestExternalToVariant verifies the main conversion: trimming, company
// normalisation, country/currency casing, content hash, hard key and that
// the sourceBoard value does not panic.
func TestExternalToVariant(t *testing.T) {
	scrapedAt := time.Date(2026, 4, 15, 12, 0, 0, 0, time.UTC)

	ext := domain.ExternalOpportunity{
		Kind:          "job",
		ExternalID:    "  job-123  ",
		Title:         "  Software Engineer  ",
		IssuingEntity: "  Acme Corp Ltd  ",
		LocationText:  "  Nairobi, Kenya  ",
		Description:   "  Great role.\x00  Exciting team.  ",
		ApplyURL:      "  https://apply.example.com  ",
		SourceURL:     "  https://source.example.com  ",
		Currency:      "kes",
		AmountMin:     50000,
		AmountMax:     80000,
		Attributes: map[string]any{
			"remote_type":     "REMOTE",
			"employment_type": "FULL_TIME",
		},
	}

	v := ExternalToVariant(ext, "src_test_42", "ke", "schema_org", "en", scrapedAt)

	// Trimming
	if v.Title != "Software Engineer" {
		t.Errorf("title not trimmed: got %q", v.Title)
	}
	if v.LocationText != "Nairobi, Kenya" {
		t.Errorf("location not trimmed: got %q", v.LocationText)
	}
	if v.ApplyURL != "https://apply.example.com" {
		t.Errorf("apply_url not trimmed: got %q", v.ApplyURL)
	}
	if v.SourceURL != "https://source.example.com" {
		t.Errorf("source_url not trimmed: got %q", v.SourceURL)
	}

	// Company normalisation (suffix stripped + trimmed)
	if v.Company != "Acme Corp" {
		t.Errorf("company not normalised: got %q", v.Company)
	}

	// Country to UPPER
	if v.Country != "KE" {
		t.Errorf("country not uppercased: got %q", v.Country)
	}

	// Currency to UPPER
	if v.Currency != "KES" {
		t.Errorf("currency not uppercased: got %q", v.Currency)
	}

	// RemoteType to lower
	if v.RemoteType != "remote" {
		t.Errorf("remote_type not lowercased: got %q", v.RemoteType)
	}

	// EmploymentType to lower
	if v.EmploymentType != "full_time" {
		t.Errorf("employment_type not lowercased: got %q", v.EmploymentType)
	}

	// Description stored as sanitized HTML (null bytes removed).
	if strings.Contains(v.Description, "\x00") {
		t.Error("description still contains null bytes")
	}
	if !strings.Contains(v.Description, "Great role") {
		t.Errorf("description lost body: %q", v.Description)
	}
	// Plain text becomes HTML (goldmark wraps paragraphs).
	if !strings.Contains(v.Description, "<") {
		t.Errorf("description should be HTML, got plain: %q", v.Description)
	}

	// Content hash must be a 64-char hex string
	if len(v.ContentHash) != 64 {
		t.Errorf("content hash length wrong: got %d", len(v.ContentHash))
	}

	// Hard key must be a 64-char hex string
	if len(v.HardKey) != 64 {
		t.Errorf("hard key length wrong: got %d", len(v.HardKey))
	}

	if v.ExternalID != "job-123" {
		t.Errorf("external_id wrong: got %q", v.ExternalID)
	}

	// SourceID passed through
	if v.SourceID != "src_test_42" {
		t.Errorf("source_id wrong: got %q", v.SourceID)
	}

	// ScrapedAt passed through
	if !v.ScrapedAt.Equal(scrapedAt) {
		t.Errorf("scraped_at wrong: got %v", v.ScrapedAt)
	}

	// Salary fields passed through
	if v.SalaryMin != 50000 || v.SalaryMax != 80000 {
		t.Errorf("salary wrong: min=%v max=%v", v.SalaryMin, v.SalaryMax)
	}
}

func TestExternalToVariant_ExtractedCountryWins(t *testing.T) {
	scrapedAt := time.Date(2026, 4, 15, 12, 0, 0, 0, time.UTC)
	ext := domain.ExternalOpportunity{
		ExternalID:    "job-99",
		Title:         "Engineer",
		IssuingEntity: "Acme",
		Description:   "A solid description for language detection and storage.",
		ApplyURL:      "https://jobs.example.com/roles/99",
		AnchorLocation: &domain.Location{
			Country: "ng", City: "Lagos", Region: "Lagos",
		},
	}
	// Source fallback is KE — extracted NG must win.
	v := ExternalToVariant(ext, "src", "ke", "api", "en", scrapedAt)
	if v.Country != "NG" {
		t.Fatalf("country: got %q want NG", v.Country)
	}
	if v.City != "Lagos" {
		t.Fatalf("city: got %q", v.City)
	}
}

func TestApplyURLIdentity(t *testing.T) {
	got := ApplyURLIdentity("https://Jobs.Example.COM/careers/abc/?utm=1#x")
	if got != "jobs.example.com/careers/abc" {
		t.Fatalf("got %q", got)
	}
	if ApplyURLIdentity("https://jobs.example.com/") != "" {
		t.Fatal("root listing URL must not be an identity")
	}
}

func TestExternalToVariant_SyntheticIDFromApplyURL(t *testing.T) {
	scrapedAt := time.Now().UTC()
	ext := domain.ExternalOpportunity{
		Title: "Engineer", IssuingEntity: "Acme",
		Description: "A solid description for language detection and storage.",
		ApplyURL:    "https://boards.example.com/jobs/unique-role",
		// no ExternalID
	}
	v := ExternalToVariant(ext, "src", "US", "generic_html", "en", scrapedAt)
	if v.ExternalID != "boards.example.com/jobs/unique-role" {
		t.Fatalf("external_id from apply URL: got %q", v.ExternalID)
	}
}

// TestGeneratedIDWhenMissing verifies that an empty ExternalID falls back to
// the content-hash prefix when no apply-URL identity is available.
func TestGeneratedIDWhenMissing(t *testing.T) {
	ext := domain.ExternalOpportunity{
		Kind:          "job",
		ExternalID:    "",
		Title:         "Data Analyst",
		IssuingEntity: "BigCo",
		LocationText:  "Lagos",
		Description:   "Analyse data.",
		// No ApplyURL → cannot use ApplyURLIdentity; use hash[:16].
	}

	v := ExternalToVariant(ext, "src_test_1", "NG", "schema_org", "en", time.Now())

	if v.ExternalID == "" {
		t.Fatal("ExternalID should not be empty when input ExternalID is blank")
	}
	if len(v.ExternalID) != 16 {
		t.Errorf("generated ExternalID should be 16 chars, got %d: %q", len(v.ExternalID), v.ExternalID)
	}
	// The generated ID should be a prefix of the content hash.
	if !strings.HasPrefix(v.ContentHash, v.ExternalID) {
		t.Errorf("generated ID %q is not a prefix of content hash %q", v.ExternalID, v.ContentHash)
	}
}

// TestLanguageDetection covers the language-resolution rule: short text
// inherits the source language, long text overrides from whatlanggo, blank
// fallback becomes "en".
func TestLanguageDetection(t *testing.T) {
	shortEN := "Hiring engineer."
	longFR := "Nous recrutons un ingénieur logiciel senior pour rejoindre notre équipe à Paris. " +
		"Le poste est basé dans le 9e arrondissement avec télétravail partiel possible. " +
		"Vous serez responsable de la conception et du développement de services financiers. " +
		"Nous cherchons quelqu'un avec une solide expérience en systèmes distribués et infrastructure. " +
		"Des connaissances en français sont indispensables pour communiquer avec nos équipes locales."

	cases := []struct {
		name     string
		text     string
		fallback string
		want     string
	}{
		{"short text inherits fallback", shortEN, "fr", "fr"},
		{"blank fallback becomes en", shortEN, "", "en"},
		{"long text overrides fallback", longFR, "en", "fr"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := detectLanguage(tc.text, tc.fallback)
			if got != tc.want {
				t.Errorf("detectLanguage(%q, %q) = %q, want %q", tc.text[:min(40, len(tc.text))], tc.fallback, got, tc.want)
			}
		})
	}
}

// TestExternalToVariantLanguage verifies Language is populated on the
// resulting JobVariant, preferring detected over declared on long text.
func TestExternalToVariantLanguage(t *testing.T) {
	longFR := "Nous recrutons un ingénieur logiciel senior pour rejoindre notre équipe à Paris. " +
		"Le poste est basé dans le 9e arrondissement avec télétravail partiel possible. " +
		"Vous serez responsable de la conception et du développement de services financiers. " +
		"Nous cherchons quelqu'un avec une solide expérience en systèmes distribués."
	ext := domain.ExternalOpportunity{
		Kind:          "job",
		ExternalID:    "fr-1",
		Title:         "Ingénieur",
		IssuingEntity: "ACME",
		Description:   longFR,
	}
	v := ExternalToVariant(ext, "src_test_1", "FR", "generic_html", "en", time.Now())
	if v.Language != "fr" {
		t.Errorf("Language = %q, want %q (whatlanggo should override)", v.Language, "fr")
	}

	vShort := ExternalToVariant(domain.ExternalOpportunity{Kind: "job", ExternalID: "j", Title: "Dev", IssuingEntity: "ACME", Description: "Short"},
		"src_test_1", "FR", "generic_html", "fr", time.Now())
	if vShort.Language != "fr" {
		t.Errorf("Language = %q, want %q (short text should inherit source)", vShort.Language, "fr")
	}
}

// TestCompanyNormalization is a table-driven test for normalizeCompany().
func TestCompanyNormalization(t *testing.T) {
	cases := []struct {
		input string
		want  string
	}{
		{"Acme Corp Ltd", "Acme Corp"},
		{"Google Inc.", "Google"},
		{"Safaricom Pty", "Safaricom"},
		{"MTN Group GmbH", "MTN Group"},
		{"MicroSoft Corp.", "MicroSoft"},
		{"FooBar LLC", "FooBar"},
		{"Baz PLC", "Baz"},
		{"Quux Limited", "Quux"},
		{"Qux Incorporated", "Qux"},
		{"NoSuffix Co", "NoSuffix Co"},
		{"  Padded Ltd  ", "Padded"},
	}

	for _, tc := range cases {
		t.Run(tc.input, func(t *testing.T) {
			got := normalizeCompany(tc.input)
			if got != tc.want {
				t.Errorf("normalizeCompany(%q) = %q; want %q", tc.input, got, tc.want)
			}
		})
	}
}

// TestDetectRegion is a table-driven test for DetectRegion().
func TestDetectRegion(t *testing.T) {
	cases := []struct {
		country string
		want    string
	}{
		{"KE", "east_africa"},
		{"UG", "east_africa"},
		{"TZ", "east_africa"},
		{"RW", "east_africa"},
		{"ET", "east_africa"},
		{"SO", "east_africa"},
		{"NG", "west_africa"},
		{"GH", "west_africa"},
		{"ZA", "southern_africa"},
		{"ZW", "southern_africa"},
		{"EG", "north_africa"},
		{"MA", "north_africa"},
		{"GB", "europe"},
		{"DE", "europe"},
		{"AU", "oceania"},
		{"NZ", "oceania"},
		{"US", "americas"},
		{"CA", "americas"},
		{"IN", "asia"},
		{"SG", "asia"},
		// Lower-case input should still work
		{"ke", "east_africa"},
		{"ng", "west_africa"},
		// Unknown country
		{"XX", ""},
		{"", ""},
	}

	for _, tc := range cases {
		t.Run(tc.country, func(t *testing.T) {
			got := DetectRegion(tc.country)
			if got != tc.want {
				t.Errorf("DetectRegion(%q) = %q; want %q", tc.country, got, tc.want)
			}
		})
	}
}

func TestExternalToVariant_SplitsTitleAtEmployer(t *testing.T) {
	scrapedAt := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	for _, employer := range []string{"", "Farm Poultry Attendant at Regal Bablo Farms"} {
		ext := domain.ExternalOpportunity{
			ExternalID:    "farm-1",
			Title:         "Farm Poultry Attendant at Regal Bablo Farms",
			IssuingEntity: employer,
			Description:   "Feed and water the birds, collect eggs and keep the houses clean.",
			ApplyURL:      "https://jobs.example.com/roles/farm-1",
		}
		v := ExternalToVariant(ext, "src", "ke", "api", "en", scrapedAt)
		if v.Title != "Farm Poultry Attendant" || v.Company != "Regal Bablo Farms" {
			t.Fatalf("employer %q: got title %q company %q", employer, v.Title, v.Company)
		}
	}
}

// A description carrying a board's ad bootstrap is stored without it, while
// the listing's identity (content hash, hash-derived external id, hard key)
// stays what it was before the strip, so cleaning never forks a canonical.
func TestExternalToVariant_StripsAdScriptsKeepingIdentity(t *testing.T) {
	const ad = `(adsbygoogle = window.adsbygoogle || []).push({});`
	ext := domain.ExternalOpportunity{
		Title: "Cook", IssuingEntity: "Acme", LocationText: "Nairobi, Kenya",
		Description: "<p>" + ad + "Cook needed in Nairobi.</p>",
	}
	scraped := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	v := ExternalToVariant(ext, "src", "KE", "board", "en", scraped)
	if strings.Contains(v.Description, "adsbygoogle") {
		t.Fatalf("stored description keeps the ad script: %q", v.Description)
	}
	if !strings.Contains(v.Description, "Cook needed in Nairobi.") {
		t.Fatalf("stored description lost its text: %q", v.Description)
	}
	legacy := sanitizeDescription(publish.IdentityHTML(ext.Description))
	if want := contentHash("", ext.Title, ext.IssuingEntity, ext.LocationText, legacy); v.ContentHash != want {
		t.Fatalf("content hash changed by the strip: got %s want %s", v.ContentHash, want)
	}
	if v.ExternalID != v.ContentHash[:16] {
		t.Fatalf("hash-derived external id: got %s", v.ExternalID)
	}
}
