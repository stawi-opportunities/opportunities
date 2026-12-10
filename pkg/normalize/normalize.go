package normalize

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/RadhiFadlillah/whatlanggo"
	"github.com/stawi-opportunities/opportunities/pkg/content"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/geocode"
	"github.com/stawi-opportunities/opportunities/pkg/locale"
	"github.com/stawi-opportunities/opportunities/pkg/opportunity"
	"github.com/stawi-opportunities/opportunities/pkg/publish"
)

// Normalizer holds optional collaborators (currently a geocoder) that
// enrich an ExternalOpportunity in-place before the variant is built.
// It is safe to leave the geocoder nil — Normalize falls back to the
// raw ExternalToVariant pipeline.
type Normalizer struct {
	geocoder *geocode.Geocoder
}

// New constructs a Normalizer. Pass nil for geocoder to skip
// gazetteer enrichment (useful in unit tests that don't care about
// coordinates).
func New(geocoder *geocode.Geocoder) *Normalizer {
	return &Normalizer{geocoder: geocoder}
}

// Normalize converts an ExternalOpportunity into a JobVariant. It
// mutates ext.AnchorLocation when the bundled gazetteer recognises
// the city (Lat/Lon and Region get filled in if blank), then
// delegates to ExternalToVariant for the existing field-level
// normalisation.
func (n *Normalizer) Normalize(ext *domain.ExternalOpportunity, sourceID, country, sourceBoard, language string, scrapedAt time.Time) JobVariant {
	if n != nil && n.geocoder != nil {
		n.cityFromLocationText(ext, country)
		n.geocoder.Enrich(ext)
	}
	return ExternalToVariant(*ext, sourceID, country, sourceBoard, language, scrapedAt)
}

// cityFromLocationText fills a blank extracted city from the location
// text's first segment when the gazetteer knows that city in the listing's
// country ("London", "Berlin, Germany"). Many boards send only free text,
// which left every listing without a city. With no country known the city
// is taken only when no other country has one of that name, and the country
// with it.
func (n *Normalizer) cityFromLocationText(ext *domain.ExternalOpportunity, sourceCountry string) {
	if ext.AnchorLocation != nil && strings.TrimSpace(ext.AnchorLocation.City) != "" {
		return
	}
	first, _, _ := strings.Cut(strings.TrimSpace(ext.LocationText), ",")
	first = strings.TrimSpace(first)
	if first == "" {
		return
	}
	country := ResolveCountry(ext.AnchorLocation, ext.LocationText, sourceCountry)
	var loc domain.Location
	var ok bool
	if country != "" {
		loc, ok = n.geocoder.Lookup(first, country)
	} else {
		loc, ok = n.geocoder.LookupUnique(first)
	}
	if !ok {
		return
	}
	if ext.AnchorLocation == nil {
		ext.AnchorLocation = &domain.Location{}
	}
	ext.AnchorLocation.City = loc.City
	if strings.TrimSpace(ext.AnchorLocation.Country) == "" || locale.CountryCode(ext.AnchorLocation.Country) == "" {
		ext.AnchorLocation.Country = loc.Country
	}
}

// ResolveCountry returns the listing's ISO-3166 alpha-2 country, trusting
// the most explicit evidence first: the extracted country when it names one,
// a country the extracted city/region/location text names outright ("Paris,
// France"), the source's own country, and only then a single-country
// inference from a city or state ("London", "Austin, TX"), which is a guess
// and so never overrides the source. Values arrive as codes, alpha-3 codes
// or names in any case ("SOUTH AFRICA"); all are stored as the alpha-2 code.
// Empty when none is known.
func ResolveCountry(anchor *domain.Location, locationText, sourceCountry string) string {
	var city, region string
	if anchor != nil {
		if c := locale.CountryCode(anchor.Country); c != "" {
			return c
		}
		city, region = strings.TrimSpace(anchor.City), strings.TrimSpace(anchor.Region)
	}
	parts := make([]string, 0, 3)
	for _, p := range []string{city, region, strings.TrimSpace(locationText)} {
		if p != "" {
			parts = append(parts, p)
		}
	}
	text := strings.Join(parts, ", ")
	if c := locale.ExplicitCountry(text); c != "" {
		return c
	}
	if c := locale.CountryCode(sourceCountry); c != "" {
		return c
	}
	return locale.InferCountry(text)
}

// JobVariant is the normalised, pipeline-ready representation of one observed
// job posting. It is an in-memory-only struct — it is never persisted to
// Postgres directly. Downstream callers map its fields into event payloads
// (e.g. eventsv1.VariantIngestedV1) for PostgreSQL ingestion.
type JobVariant struct {
	ExternalID     string
	SourceID       string
	HardKey        string
	SourceURL      string
	ApplyURL       string
	Title          string
	Company        string
	LocationText   string
	Country        string
	Region         string
	City           string
	Language       string
	RemoteType     string
	EmploymentType string
	SalaryMin      float64
	SalaryMax      float64
	Currency       string
	Description    string
	// HowToApply is application instructions peeled from the body (or set
	// explicitly by a connector). Stored separately and only returned to
	// subscribed candidates — never on the public jobs API.
	HowToApply       string
	Seniority        string
	Skills           string
	Roles            string
	Benefits         string
	ContactName      string
	ContactEmail     string
	Department       string
	Industry         string
	Education        string
	Experience       string
	Deadline         string
	UrgencyLevel     string
	UrgencySignals   string
	HiringTimeline   string
	InterviewStages  int
	HasTakeHome      bool
	FunnelComplexity string
	CompanySize      string
	FundingStage     string
	RequiredSkills   string
	NiceToHaveSkills string
	ToolsFrameworks  string
	GeoRestrictions  string
	TimezoneReq      string
	ApplicationType  string
	ATSPlatform      string
	RoleScope        string
	TeamSize         string
	ReportsTo        string
	PostedAt         *time.Time
	ScrapedAt        time.Time
	ContentHash      string
}

// Minimum description length, in runes, before we trust whatlanggo to
// override the source-declared language. Below this, the detection is noisy
// (especially on titles like "Senior Engineer"), so we stick with the
// source default.
const minLangDetectRunes = 200

// detectLanguage returns an ISO 639-1 code. It prefers whatlanggo's detection
// on long-enough text; otherwise it falls back to `fallback`, or "en" if the
// fallback is blank.
func detectLanguage(text, fallback string) string {
	fb := strings.ToLower(strings.TrimSpace(fallback))
	if fb == "" {
		fb = "en"
	}
	if len([]rune(text)) < minLangDetectRunes {
		return fb
	}
	info := whatlanggo.Detect(text)
	if !info.IsReliable() {
		return fb
	}
	if iso := whatlanggo.LangToStringShort(info.Lang); iso != "" {
		return iso
	}
	return fb
}

// companySuffixes is the ordered list of suffixes to strip from company names.
// Longer / more-specific entries must come before shorter ones so that
// "Pty. Ltd." is handled before "Ltd." etc.
var companySuffixes = []string{
	"Incorporated",
	"Limited",
	"Corp.",
	"Corp",
	"GmbH",
	"Inc.",
	"Inc",
	"Ltd.",
	"Ltd",
	"Pty.",
	"Pty",
	"PLC",
	"LLC",
}

// regionMap maps ISO-3166-1 alpha-2 country codes to region names.
var regionMap = map[string]string{
	// East Africa
	"KE": "east_africa", "UG": "east_africa", "TZ": "east_africa",
	"RW": "east_africa", "ET": "east_africa", "SO": "east_africa",
	// West Africa
	"NG": "west_africa", "GH": "west_africa", "SN": "west_africa",
	"CI": "west_africa", "CM": "west_africa", "ML": "west_africa",
	// Southern Africa
	"ZA": "southern_africa", "ZW": "southern_africa", "BW": "southern_africa",
	"MZ": "southern_africa", "ZM": "southern_africa", "MW": "southern_africa",
	"NA": "southern_africa",
	// North Africa
	"EG": "north_africa", "MA": "north_africa", "TN": "north_africa",
	"DZ": "north_africa", "LY": "north_africa",
	// Europe
	"GB": "europe", "DE": "europe", "FR": "europe", "NL": "europe",
	"IE": "europe", "ES": "europe", "IT": "europe", "SE": "europe",
	"NO": "europe", "DK": "europe", "FI": "europe", "PL": "europe",
	"PT": "europe", "AT": "europe", "CH": "europe", "BE": "europe",
	// Oceania
	"AU": "oceania", "NZ": "oceania",
	// Americas
	"US": "americas", "CA": "americas", "BR": "americas", "MX": "americas",
	// Asia
	"IN": "asia", "SG": "asia", "JP": "asia", "CN": "asia",
	"AE": "asia", "IL": "asia",
}

// DetectRegion returns the region name for the given upper-case country code,
// or an empty string if the country is not mapped.
func DetectRegion(country string) string {
	return regionMap[strings.ToUpper(country)]
}

// normalizeCompany strips known legal suffixes from a company name and
// collapses surrounding whitespace.
func normalizeCompany(name string) string {
	name = strings.TrimSpace(name)
	for _, suffix := range companySuffixes {
		// Match suffix at end of string, optionally preceded by a comma or space.
		for _, sep := range []string{", " + suffix, " " + suffix} {
			if strings.HasSuffix(name, sep) {
				name = strings.TrimSpace(name[:len(name)-len(sep)])
				break
			}
		}
	}
	// Collapse internal whitespace
	return strings.Join(strings.Fields(name), " ")
}

// sanitizeDescription removes null bytes from stored description HTML
// without flattening structure (tags and whitespace between elements matter).
func sanitizeDescription(s string) string {
	return strings.TrimSpace(strings.ReplaceAll(s, "\x00", ""))
}

// contentHash computes a SHA-256 hex digest over the canonical identity fields.
func contentHash(externalID, title, company, location, description string) string {
	raw := fmt.Sprintf("%s|%s|%s|%s|%s", externalID, title, company, location, description)
	h := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(h[:])
}

// ApplyURLIdentity returns a stable, low-cardinality identity string from an
// apply URL (lowercase host + path, no query/fragment). Empty on parse failure
// or listing-root URLs that would collide every job from a board.
func ApplyURLIdentity(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return ""
	}
	host := strings.ToLower(u.Hostname())
	path := strings.TrimRight(u.EscapedPath(), "/")
	if path == "" || path == "/" {
		// Root listing URL is not a per-job identity.
		return ""
	}
	return host + path
}

// ExternalToVariant converts a raw ExternalOpportunity into a normalised JobVariant
// ready for deduplication and storage.
//
// language is the ISO 639-1 code declared on the source (e.g. "en", "fr",
// "ja"). Callers that don't yet track language per source should pass "en".
// The normalizer will opportunistically override this with a whatlanggo
// detection when the description is long enough to give a reliable signal.
//
// Field mapping: job-specific scalars (RemoteType, EmploymentType, Seniority,
// etc.) and slices (Skills, Roles, Benefits, RequiredSkills,
// NiceToHaveSkills, ToolsFrameworks, ...) live under ext.Attributes and are
// read via the AttrString / AttrStringSlice / AttrFloat helpers.
func ExternalToVariant(ext domain.ExternalOpportunity, sourceID string, country, sourceBoard, language string, scrapedAt time.Time) JobVariant {
	// 1. Trim all text fields. Identity (hard key, content hash) is computed
	// from the listing as extracted; the display forms are cleaned after.
	title := strings.TrimSpace(ext.Title)
	company := strings.TrimSpace(ext.IssuingEntity)
	location := strings.TrimSpace(ext.LocationText)
	// Descriptions arrive as HTML, entity-escaped HTML, markdown, or plain
	// text. Convert once to sanitized HTML so every display surface renders
	// the same (no client markdown dialect).
	description := sanitizeDescription(publish.DescriptionHTML(ext.Description))
	// identityDescription is the description as identity has always hashed
	// it, before ad and tracking scripts were stripped: stripping must not
	// change a listing's content hash or hash-derived posting id.
	identityDescription := sanitizeDescription(publish.IdentityHTML(ext.Description))
	applyURL := strings.TrimSpace(ext.ApplyURL)
	sourceURL := strings.TrimSpace(ext.SourceURL)
	externalID := strings.TrimSpace(ext.ExternalID)

	// 2b. HowToApply is peeled by inference (extraction.PeelHowToApply /
	// crawlaccept.PeelAccepted) or returned by kind extraction — never by
	// heading regex. Store as sanitized HTML like description.
	howToApply := sanitizeDescription(publish.DescriptionHTML(strings.TrimSpace(ext.HowToApply)))

	// 3. Normalize company name.
	company = normalizeCompany(company)

	// 4. Geo: prefer fields extracted from the page (AnchorLocation), then
	// free-text location, then the source-declared country fallback.
	// Overwriting extracted country with the source stamp was a frequent
	// quality bug (every job from a multi-country board looked local).
	city := ""
	region := ""
	resolvedCountry := ResolveCountry(ext.AnchorLocation, location, country)
	// legacyCountry is the country as extracted (else the source's), which a
	// location text built from the structured location carries: that text is
	// part of the hard key, so normalising the country must not change it.
	legacyCountry := strings.ToUpper(strings.TrimSpace(country))
	if ext.AnchorLocation != nil {
		if c := strings.ToUpper(strings.TrimSpace(ext.AnchorLocation.Country)); c != "" {
			legacyCountry = c
		}
		region = strings.TrimSpace(ext.AnchorLocation.Region)
		city = strings.TrimSpace(ext.AnchorLocation.City)
	}
	// legacyRegion is the region a synthesized location text has always
	// carried (the extracted value, else the country's labour-market
	// bucket): identity only. The stored region is for display, so it is
	// a subdivision name or nothing: never a bucket ("southern_africa") or
	// a bare code ("09", "GP"), see geocode.RegionName.
	legacyRegion := region
	if region == "" {
		legacyRegion = DetectRegion(legacyCountry)
	}
	region = geocode.RegionName(resolvedCountry, city, region)
	synthesized := location == "" && (city != "" || legacyRegion != "" || legacyCountry != "")
	if synthesized {
		parts := make([]string, 0, 3)
		for _, p := range []string{city, legacyRegion, legacyCountry} {
			if p != "" {
				parts = append(parts, p)
			}
		}
		location = strings.Join(parts, ", ")
	}

	currency := domain.NormalizeCurrencyIn(ext.Currency, resolvedCountry)
	remoteType := strings.ToLower(strings.TrimSpace(ext.AttrString("remote_type")))
	if remoteType == "" && ext.Remote {
		remoteType = "remote"
	}
	// A house help, cook or guard flagged remote is a source's mistake.
	if remoteType == "remote" && opportunity.RemoteImplausible(defaultKind(ext.Kind), ext.Title, ext.Attributes) {
		remoteType = ""
	}
	employmentType := domain.NormalizeEmploymentType(ext.AttrString("employment_type"))
	// A future posting date is passed through as the source sent it: the
	// catalog merge clamps it (ClampPostedAt) and must see that it did, so
	// the stored date stays put (jobqueue Canonical.PostedAtClamped).
	postedAt := ext.PostedAt

	// 5. Compute SHA-256 content hash.
	hash := contentHash(externalID, title, company, location, identityDescription)

	// 6. Stable external identity. Prefer board-provided IDs; when missing,
	// use a canonical apply-URL identity (unique per posting) instead of a
	// content hash slice — hash IDs cause false merges when titles match.
	if externalID == "" {
		if id := ApplyURLIdentity(applyURL); id != "" {
			externalID = id
		} else {
			externalID = hash[:16]
		}
	}

	// 7. Hard key — include apply-URL identity so two postings with the same
	// title/company/location but different apply links stay distinct.
	postingKey := externalID
	if applyID := ApplyURLIdentity(applyURL); applyID != "" && applyID != externalID {
		postingKey = externalID + "|" + applyID
	}
	hardKey := domain.BuildHardKey(company, title, location, postingKey)

	// 7a. The stored location text is for display (and the cross-source
	// place): a synthesized one is rebuilt from the display region, after
	// identity has been taken from the legacy form.
	if synthesized {
		displayCountry := resolvedCountry
		if displayCountry == "" {
			displayCountry = legacyCountry
		}
		parts := make([]string, 0, 3)
		for _, p := range []string{city, region, displayCountry} {
			if p != "" {
				parts = append(parts, p)
			}
		}
		location = strings.Join(parts, ", ")
	}

	// 7b. Display cleanup, after identity: entity-decoded, recased titles
	// and employer names, and no board placeholders (Andorra for "no
	// location"). Hashing the cleaned values instead would fork every
	// existing row of an affected listing into a new canonical.
	title = domain.CleanTitle(title)
	company = domain.DecodeEntities(company)
	// "Farm Poultry Attendant at Regal Bablo Farms" in the title, and no
	// employer (or the same text again): the role and the employer apart.
	if t, c, ok := domain.SplitTitleEmployer(title, company); ok {
		title, company = t, c
	}
	// Only the board's "Unspecified" pattern is a placeholder: the code with
	// at most the country's own name as region and no town, from a source
	// in another country. A listing naming an Andorran town or region, or
	// from a source with no other country, keeps its location.
	fallback := locale.CountryCode(country)
	placeholderName := domain.PlaceholderCountryName(resolvedCountry)
	if domain.IsPlaceholderCountry(resolvedCountry) && fallback != "" && !domain.IsPlaceholderCountry(fallback) &&
		(region == "" || strings.EqualFold(region, placeholderName)) &&
		(city == "" || strings.EqualFold(city, placeholderName)) {
		resolvedCountry = fallback
		if strings.EqualFold(region, placeholderName) {
			region = ""
		}
		if strings.EqualFold(city, placeholderName) {
			city = ""
		}
		parts := make([]string, 0, 2)
		for _, p := range []string{city, region, resolvedCountry} {
			if p != "" {
				parts = append(parts, p)
			}
		}
		if location == "" || strings.Contains(strings.ToLower(location), strings.ToLower(placeholderName)) {
			location = strings.Join(parts, ", ")
		}
	}

	country = resolvedCountry

	_ = sourceBoard // reserved for future board-level provenance

	// 8. Resolve language from plain text of the description (not HTML tags).
	lang := detectLanguage(content.ToCleanText(description), language)

	// Serialize array fields to comma-separated strings for storage.
	skills := strings.Join(ext.AttrStringSlice("skills"), ", ")
	roles := strings.Join(ext.AttrStringSlice("roles"), ", ")
	benefits := strings.Join(ext.AttrStringSlice("benefits"), ", ")
	urgencySignals := strings.Join(ext.AttrStringSlice("urgency_signals"), ", ")
	requiredSkills := strings.Join(ext.AttrStringSlice("required_skills"), ", ")
	niceToHaveSkills := strings.Join(ext.AttrStringSlice("nice_to_have_skills"), ", ")
	toolsFrameworks := strings.Join(ext.AttrStringSlice("tools_frameworks"), ", ")

	// Deadline is now *time.Time on ExternalOpportunity. JobVariant still
	// carries a free-form string (RFC3339 if present, blank otherwise).
	deadlineStr := ""
	if ext.Deadline != nil && !ext.Deadline.IsZero() {
		deadlineStr = ext.Deadline.UTC().Format(time.RFC3339)
	}

	return JobVariant{
		ExternalID:       externalID,
		SourceID:         sourceID,
		HardKey:          hardKey,
		SourceURL:        sourceURL,
		ApplyURL:         applyURL,
		Title:            title,
		Company:          company,
		LocationText:     location,
		Country:          country,
		Region:           region,
		City:             city,
		Language:         lang,
		RemoteType:       remoteType,
		EmploymentType:   employmentType,
		SalaryMin:        ext.AmountMin,
		SalaryMax:        ext.AmountMax,
		Currency:         currency,
		Description:      description,
		HowToApply:       howToApply,
		Seniority:        strings.ToLower(strings.TrimSpace(ext.AttrString("seniority"))),
		Skills:           skills,
		Roles:            roles,
		Benefits:         benefits,
		ContactName:      strings.TrimSpace(ext.AttrString("contact_name")),
		ContactEmail:     strings.TrimSpace(ext.AttrString("contact_email")),
		Department:       strings.TrimSpace(ext.AttrString("department")),
		Industry:         strings.TrimSpace(ext.AttrString("industry")),
		Education:        strings.TrimSpace(ext.AttrString("education")),
		Experience:       strings.TrimSpace(ext.AttrString("experience")),
		Deadline:         deadlineStr,
		UrgencyLevel:     strings.ToLower(strings.TrimSpace(ext.AttrString("urgency_level"))),
		UrgencySignals:   urgencySignals,
		HiringTimeline:   strings.ToLower(strings.TrimSpace(ext.AttrString("hiring_timeline"))),
		InterviewStages:  int(ext.AttrFloat("interview_stages")),
		HasTakeHome:      attrBool(ext, "has_take_home"),
		FunnelComplexity: strings.ToLower(strings.TrimSpace(ext.AttrString("funnel_complexity"))),
		CompanySize:      strings.ToLower(strings.TrimSpace(ext.AttrString("company_size"))),
		FundingStage:     strings.ToLower(strings.TrimSpace(ext.AttrString("funding_stage"))),
		RequiredSkills:   requiredSkills,
		NiceToHaveSkills: niceToHaveSkills,
		ToolsFrameworks:  toolsFrameworks,
		GeoRestrictions:  strings.ToLower(strings.TrimSpace(ext.AttrString("geo_restrictions"))),
		TimezoneReq:      strings.TrimSpace(ext.AttrString("timezone_req")),
		ApplicationType:  strings.ToLower(strings.TrimSpace(ext.AttrString("application_type"))),
		ATSPlatform:      strings.ToLower(strings.TrimSpace(ext.AttrString("ats_platform"))),
		RoleScope:        strings.ToLower(strings.TrimSpace(ext.AttrString("role_scope"))),
		TeamSize:         strings.ToLower(strings.TrimSpace(ext.AttrString("team_size"))),
		ReportsTo:        strings.TrimSpace(ext.AttrString("reports_to")),
		PostedAt:         postedAt,
		ScrapedAt:        scrapedAt,
		ContentHash:      hash,
	}
}

// ClampPostedAt caps a posting date at the time the listing was read: a
// listing cannot be posted after it was seen, and a future date (a board's
// typo, a deadline in the wrong field) would sort it first for months. The
// date is replaced by the read time, not dropped, so the listing keeps a
// posting date. A zero read time (an old payload) uses the current time.
// clamped reports whether the date was replaced.
func ClampPostedAt(posted *time.Time, readAt time.Time) (_ *time.Time, clamped bool) {
	if posted == nil {
		return nil, false
	}
	if readAt.IsZero() {
		readAt = time.Now()
	}
	if !posted.After(readAt) {
		return posted, false
	}
	t := readAt.UTC()
	return &t, true
}

func defaultKind(kind string) string {
	if strings.TrimSpace(kind) == "" {
		return "job"
	}
	return kind
}

// attrBool reads a boolean attribute. Accepts native bool plus the string
// values commonly emitted by JSON encoders ("true"/"false").
func attrBool(ext domain.ExternalOpportunity, key string) bool {
	if ext.Attributes == nil {
		return false
	}
	switch v := ext.Attributes[key].(type) {
	case bool:
		return v
	case string:
		return strings.EqualFold(strings.TrimSpace(v), "true")
	}
	return false
}

// boardDefaultDeadlineDays is the expiry boards stamp on a listing that
// states no closing date: BrighterMonday and its sister boards render
// validThrough as the day of the request plus 30 days.
const boardDefaultDeadlineDays = 30

// IsBoardDefaultDeadline reports whether deadline is a board's synthetic
// expiry rather than one the employer set: it falls on the day the page was
// crawled plus 30 days (half a day either side for the board's timezone and
// queueing), for a listing posted before the crawl day. Such a date moves
// forward on every crawl and says nothing about when applications close, so
// it is not stored.
//
// A listing posted on the crawl day (or with no posting date) keeps it:
// posted + 30 may be the employer's own deadline. If it is the board's, the
// next day's crawl shows it moving, and the catalog upsert then clears the
// stored one (jobqueue Complete).
func IsBoardDefaultDeadline(deadline time.Time, postedAt *time.Time, scrapedAt time.Time) bool {
	if scrapedAt.IsZero() || postedAt == nil {
		return false
	}
	day := scrapedAt.UTC().Truncate(24 * time.Hour)
	if !postedAt.UTC().Before(day) {
		return false
	}
	lo := day.AddDate(0, 0, boardDefaultDeadlineDays-1).Add(12 * time.Hour)
	hi := day.AddDate(0, 0, boardDefaultDeadlineDays+1).Add(12 * time.Hour)
	d := deadline.UTC()
	return !d.Before(lo) && d.Before(hi)
}
