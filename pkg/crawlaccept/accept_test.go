package crawlaccept_test

import (
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/crawlaccept"
	"github.com/stawi-opportunities/opportunities/pkg/crawlpolicy"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/opportunity"
)

func jobRegistry(t *testing.T) *opportunity.Registry {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	require.True(t, ok)
	// pkg/crawlaccept → repo root → definitions/opportunity-kinds
	dir := filepath.Join(filepath.Dir(file), "..", "..", "definitions", "opportunity-kinds")
	reg, err := opportunity.LoadFromDir(dir)
	require.NoError(t, err)
	return reg
}

func testSource() *domain.Source {
	src := &domain.Source{
		Type:     domain.SourceAPI,
		Country:  "KE",
		Language: "en",
		Kinds:    []string{"job"},
		BaseURL:  "https://board.example.com/",
	}
	src.ID = "src_1"
	return src
}

func TestAccept_ValidJob_ExtractedCountryWins(t *testing.T) {
	t.Parallel()
	desc := "This is a long enough description for the verify gate to accept the job posting fully."
	res := crawlaccept.Accept(crawlaccept.Input{
		Opp: domain.ExternalOpportunity{
			Kind:          "job",
			Title:         "Backend Engineer",
			IssuingEntity: "Acme",
			Description:   desc,
			ApplyURL:      "https://jobs.example.com/postings/abc-123",
			ExternalID:    "abc-123",
			AnchorLocation: &domain.Location{
				Country: "UG", City: "Kampala",
			},
		},
		Source: testSource(),
		Kinds:  jobRegistry(t),
		Now:    func() time.Time { return time.Date(2026, 7, 13, 12, 0, 0, 0, time.UTC) },
	})
	require.Nil(t, res.Rejected)
	require.NotNil(t, res.Accepted)
	require.Equal(t, "Backend Engineer", res.Accepted.Title)
	require.Equal(t, "UG", res.Accepted.AnchorCountry, "extracted country must win over source KE")
	require.Equal(t, "Kampala", res.Accepted.AnchorCity)
	require.NotEmpty(t, res.Accepted.HardKey)
	require.Equal(t, "https://jobs.example.com/postings/abc-123", res.Accepted.ApplyURL)
}

func TestAccept_RejectsMissingDescription(t *testing.T) {
	t.Parallel()
	res := crawlaccept.Accept(crawlaccept.Input{
		Opp: domain.ExternalOpportunity{
			Title: "Short", IssuingEntity: "Acme",
			Description: "too short",
			ApplyURL:    "https://jobs.example.com/x",
		},
		Source: testSource(),
		Kinds:  jobRegistry(t),
	})
	require.NotNil(t, res.Rejected)
	require.Nil(t, res.Accepted)
	require.Equal(t, "missing_description", res.Rejected.Reason)
}

func TestAccept_DoesNotUseBaseURLAsApply(t *testing.T) {
	t.Parallel()
	// No apply_url and no source_url → reject; never invent board BaseURL.
	res := crawlaccept.Accept(crawlaccept.Input{
		Opp: domain.ExternalOpportunity{
			Title: "Engineer", IssuingEntity: "Acme",
			Description: "This is a long enough description for the verify gate to accept the job posting fully.",
		},
		Source: testSource(),
		Kinds:  jobRegistry(t),
	})
	require.NotNil(t, res.Rejected)
	require.Equal(t, "missing_apply_url", res.Rejected.Reason)
}

func TestPrepare_FillsKindAndCountry(t *testing.T) {
	t.Parallel()
	src := &domain.Source{Country: "TZ", Kinds: []string{"job"}}
	opp := domain.ExternalOpportunity{SourceURL: "https://x.test/jobs/1"}
	crawlaccept.Prepare(&opp, src)
	require.Equal(t, "job", opp.Kind)
	require.Equal(t, "https://x.test/jobs/1", opp.ApplyURL)
	require.NotNil(t, opp.AnchorLocation)
	require.Equal(t, "TZ", opp.AnchorLocation.Country)
}

// A board listing with no stated location or closing date (BrighterMonday's
// "Unspecified": Andorra and crawl day + 30) is stored with the source's
// country, no deadline, a clean title, and a derived category.
func TestAccept_CleansBoardPlaceholders(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 29, 13, 0, 0, 0, time.UTC)
	synthetic := time.Date(2026, 12, 29, 0, 0, 0, 0, time.UTC)
	posted := now.AddDate(0, 0, -10)
	src := testSource()
	src.BaseURL = "https://www.brightermonday.co.ke"
	res := crawlaccept.Accept(crawlaccept.Input{
		Opp: domain.ExternalOpportunity{
			Kind:           "job",
			Title:          "JUNIOR SOFTWARE ENGINEER &amp; TESTER",
			IssuingEntity:  "Sheer Logic",
			Description:    "This is a long enough description for the verify gate to accept the job posting fully.",
			ApplyURL:       "https://www.brightermonday.co.ke/listings/junior-software-engineer-x1",
			AnchorLocation: &domain.Location{Country: "AD", Region: "Andorra"},
			Deadline:       &synthetic,
			PostedAt:       &posted,
		},
		Source: src,
		Kinds:  jobRegistry(t),
		Now:    func() time.Time { return now },
	})
	require.Nil(t, res.Rejected)
	got := res.Accepted
	require.Equal(t, "Junior Software Engineer & Tester", got.Title)
	require.Equal(t, "KE", got.AnchorCountry)
	require.Empty(t, got.AnchorRegion)
	require.Equal(t, "KE", got.Attributes["location_text"])
	require.NotContains(t, got.Attributes, "deadline")
	require.Equal(t, []string{"programming"}, got.Attributes["categories"])
}

func TestAccept_KeepsExtractedCategories(t *testing.T) {
	t.Parallel()
	res := crawlaccept.Accept(crawlaccept.Input{
		Opp: domain.ExternalOpportunity{
			Kind:          "job",
			Title:         "Registered Nurse",
			IssuingEntity: "Acme Clinic",
			Description:   "This is a long enough description for the verify gate to accept the job posting fully.",
			ApplyURL:      "https://jobs.example.com/postings/rn-1",
			Categories:    []string{" Healthcare ", ""},
		},
		Source: testSource(),
		Kinds:  jobRegistry(t),
	})
	require.Nil(t, res.Rejected)
	require.Equal(t, []string{"healthcare"}, res.Accepted.Attributes["categories"], "extracted labels are stored as slugs")

	// No functional match: no category rather than "other", so a better
	// classifier can still fill it later.
	res = crawlaccept.Accept(crawlaccept.Input{
		Opp: domain.ExternalOpportunity{
			Kind: "job", Title: "Boiler Operator", IssuingEntity: "Acme Mills",
			Description: "This is a long enough description for the verify gate to accept the job posting fully.",
			ApplyURL:    "https://jobs.example.com/postings/bo-2",
		},
		Source: testSource(),
		Kinds:  jobRegistry(t),
	})
	require.Nil(t, res.Rejected)
	require.NotContains(t, res.Accepted.Attributes, "categories")
}

// The crawl-day + 30 rule applies only to boards known to stamp it
// (BrighterMonday, Jobberman); another board's identical date is kept.
func TestAccept_BoardDefaultDeadlineIsPerSource(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 29, 13, 0, 0, 0, time.UTC)
	stamped := time.Date(2026, 12, 29, 0, 0, 0, 0, time.UTC)
	posted := now.AddDate(0, 0, -10)
	accept := func(base string) map[string]any {
		src := testSource()
		src.BaseURL = base
		res := crawlaccept.Accept(crawlaccept.Input{
			Opp: domain.ExternalOpportunity{
				Kind: "job", Title: "Accountant", IssuingEntity: "Acme", Deadline: &stamped, PostedAt: &posted,
				Description: "This is a long enough description for the verify gate to accept the job posting fully.",
				ApplyURL:    base + "/listings/accountant-1",
			},
			Source: src, Kinds: jobRegistry(t), Now: func() time.Time { return now },
		})
		require.Nil(t, res.Rejected)
		return res.Accepted.Attributes
	}
	for _, base := range []string{"https://www.brightermonday.co.ke", "https://www.brightermonday.co.ug", "https://www.jobberman.com", "https://www.jobberman.com.gh"} {
		attrs := accept(base)
		require.NotContains(t, attrs, "deadline", base)
		require.Equal(t, true, attrs[crawlaccept.BoardDefaultDeadlineAttr], base)
	}
	attrs := accept("https://www.myjobmag.co.ke")
	require.Equal(t, stamped.Format(time.RFC3339), attrs["deadline"])
	require.NotContains(t, attrs, crawlaccept.BoardDefaultDeadlineAttr)
}

// Every kind is accepted from a source declaring it, keeps its kind, and
// gets a category from its own taxonomy.
func TestAccept_EveryKind(t *testing.T) {
	t.Parallel()
	reg := jobRegistry(t)
	deadline := time.Now().UTC().AddDate(0, 2, 0)
	desc := "A long enough description of this opportunity for the verify gate to accept it fully."
	cases := []struct {
		kind     string
		opp      domain.ExternalOpportunity
		category string
	}{
		{"scholarship", domain.ExternalOpportunity{Title: "DAAD Masters Scholarship", IssuingEntity: "DAAD", Deadline: &deadline,
			Attributes: map[string]any{"field_of_study": "Computer Science"}}, "stem"},
		{"tender", domain.ExternalOpportunity{Title: "Supply of ICT equipment", IssuingEntity: "County Government", Deadline: &deadline,
			AnchorLocation: &domain.Location{Country: "KE"}}, "it"},
		{"deal", domain.ExternalOpportunity{Title: "50% off annual SaaS subscription", IssuingEntity: "Acme",
			Attributes: map[string]any{"expiry": "2027-01-31"}}, "subscriptions"},
		{"funding", domain.ExternalOpportunity{Title: "Seed grant", IssuingEntity: "Foundation", Deadline: &deadline,
			Attributes: map[string]any{"focus_area": "Climate adaptation"}}, "climate"},
		{"job", domain.ExternalOpportunity{Title: "Senior Accountant", IssuingEntity: "Acme"}, "finance"},
	}
	for _, c := range cases {
		src := testSource()
		src.Kinds = []string{c.kind}
		opp := c.opp
		opp.Description = desc
		opp.ApplyURL = "https://board.example.com/" + c.kind + "/1"
		res := crawlaccept.Accept(crawlaccept.Input{Opp: opp, Source: src, Kinds: reg})
		require.Nil(t, res.Rejected, "%s: %+v", c.kind, res.Rejected)
		require.Equal(t, c.kind, res.Accepted.Kind, "the connector set no kind: the source's kind applies")
		require.Equal(t, []string{c.category}, res.Accepted.Attributes["categories"], c.kind)
	}

	// A kind the source does not declare is rejected as a mismatch.
	src := testSource()
	src.Kinds = []string{"scholarship"}
	res := crawlaccept.Accept(crawlaccept.Input{Opp: domain.ExternalOpportunity{
		Kind: "job", Title: "Accountant", IssuingEntity: "Acme", Description: desc, ApplyURL: "https://board.example.com/j/1",
	}, Source: src, Kinds: reg})
	require.NotNil(t, res.Rejected)
	require.Equal(t, "mismatch", res.Rejected.Reason)
}

// A board's own category labels are mapped into the kind's taxonomy; a
// label that fits none falls back to classifying the title.
func TestAccept_MapsBoardCategoriesIntoTheTaxonomy(t *testing.T) {
	t.Parallel()
	accept := func(title string, labels ...string) any {
		res := crawlaccept.Accept(crawlaccept.Input{
			Opp: domain.ExternalOpportunity{
				Kind: "job", Title: title, IssuingEntity: "Acme", Categories: labels,
				Description: "This is a long enough description for the verify gate to accept the job posting fully.",
				ApplyURL:    "https://jobs.example.com/postings/" + title,
			},
			Source: testSource(),
			Kinds:  jobRegistry(t),
		})
		require.Nil(t, res.Rejected)
		return res.Accepted.Attributes["categories"]
	}
	require.Equal(t, []string{"finance"}, accept("Clerk", "Accounting/Finance"))
	res := crawlaccept.Accept(crawlaccept.Input{
		Opp: domain.ExternalOpportunity{
			Kind: "job", Title: "Clerk", IssuingEntity: "Acme", Categories: []string{"Accounting/Finance", " "},
			Description: "This is a long enough description for the verify gate to accept the job posting fully.",
			ApplyURL:    "https://jobs.example.com/postings/clerk-2",
		},
		Source: testSource(), Kinds: jobRegistry(t),
	})
	require.Nil(t, res.Rejected)
	require.Equal(t, []string{"Accounting/Finance"}, res.Accepted.Attributes["source_categories"], "the board's own labels are kept")
	require.Equal(t, []string{"customer-support", "sales"}, accept("Agent", "Customer Support", "Sales", "sales"))
	require.Equal(t, []string{"finance"}, accept("Senior Accountant", "ICT/Computer"))
	require.Equal(t, []string{"agriculture"}, accept("Farm Hand", "Agriculture"))
	require.Nil(t, accept("Boiler Operator", "Manufacturing"))
}

// The board page a listing was read from rides on the ingest payload, so
// the source's lineage keeps it: a later pass can then match a page it
// could not read to the listing instead of taking the listing down.
func TestAccept_CarriesTheSourcePage(t *testing.T) {
	t.Parallel()
	res := crawlaccept.Accept(crawlaccept.Input{
		Opp: domain.ExternalOpportunity{
			Kind: "job", Title: "Backend Engineer", IssuingEntity: "Acme",
			Description: "This is a long enough description for the verify gate to accept the job posting fully.",
			ApplyURL:    "https://apply.example.com/abc", ExternalID: "abc-123",
			SourceURL:      "https://board.example.com/job/abc-123",
			AnchorLocation: &domain.Location{Country: "KE"},
		},
		Source: testSource(),
		Kinds:  jobRegistry(t),
	})
	require.NotNil(t, res.Accepted)
	require.Equal(t, "https://board.example.com/job/abc-123", res.Accepted.SourceURL)
}

// A listing carries its source's reuse terms, decided by the source's own
// base URL whatever its apply URL points at; a connector cannot set them.
func TestAccept_StampsTheSourcesReuseTerms(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, base, applyURL string
		connectorTerms       string
		want                 string
	}{
		{"himalayas, apply url on the employer", "https://himalayas.app", "https://careers.acme.example/jobs/1", "", crawlpolicy.SourceTermsNoRedistribution},
		{"remoteok", "https://remoteok.com", "https://remoteok.com/remote-jobs/1", "", crawlpolicy.SourceTermsLinkBack},
		{"jobicy", "https://jobicy.com", "https://jobicy.com/jobs/1", "", crawlpolicy.SourceTermsLinkBack},
		{"ordinary board", "https://www.myjobmag.co.ke", "https://himalayas.app/jobs/1", "", ""},
		{"connector cannot claim terms", "https://www.myjobmag.co.ke", "https://www.myjobmag.co.ke/job/1", crawlpolicy.SourceTermsLinkBack, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			src := testSource()
			src.BaseURL = tc.base
			opp := domain.ExternalOpportunity{
				Kind: "job", Title: "Accountant", IssuingEntity: "Acme",
				Description: "This is a long enough description for the verify gate to accept the job posting fully.",
				ApplyURL:    tc.applyURL,
			}
			if tc.connectorTerms != "" {
				opp.Attributes = map[string]any{crawlpolicy.SourceTermsAttr: tc.connectorTerms}
			}
			res := crawlaccept.Accept(crawlaccept.Input{Opp: opp, Source: src, Kinds: jobRegistry(t), Now: time.Now})
			require.Nil(t, res.Rejected)
			if tc.want == "" {
				require.NotContains(t, res.Accepted.Attributes, crawlpolicy.SourceTermsAttr)
				return
			}
			require.Equal(t, tc.want, res.Accepted.Attributes[crawlpolicy.SourceTermsAttr])
		})
	}
}

// attributes.destination belongs to destination enrichment: whatever a
// connector or LLM extraction supplies under it is dropped at accept, like
// how_to_apply and source_terms.
func TestAccept_DropsTheReservedDestinationAttribute(t *testing.T) {
	t.Parallel()
	src := testSource()
	res := crawlaccept.Accept(crawlaccept.Input{
		Opp: domain.ExternalOpportunity{
			Kind: "job", Title: "Accountant", IssuingEntity: "Acme",
			Description: "This is a long enough description for the verify gate to accept the job posting fully.",
			ApplyURL:    "https://www.myjobmag.co.ke/job/1",
			Attributes: map[string]any{
				crawlaccept.ReservedDestinationAttr: map[string]any{"status": "merged", "fields": map[string]any{"apply_url": "destination"}},
				"seniority":                         "senior",
			},
		},
		Source: src, Kinds: jobRegistry(t), Now: time.Now,
	})
	require.Nil(t, res.Rejected)
	require.NotContains(t, res.Accepted.Attributes, crawlaccept.ReservedDestinationAttr)
	require.Equal(t, "senior", res.Accepted.Attributes["seniority"], "other attributes are kept")
}

// A procurement notice is an organisation buying, not hiring: from any
// source, a "job" titled like one is rejected; a tender source keeps it.
func TestAccept_RejectsProcurementNoticesAsJobs(t *testing.T) {
	t.Parallel()
	reg := jobRegistry(t)
	desc := "A long enough description of this opportunity for the verify gate to accept it fully."
	deadline := time.Now().UTC().AddDate(0, 1, 0)
	cases := []struct {
		name       string
		sourceKind string
		oppKind    string
		title      string
		rejected   bool
	}{
		{"reliefweb RFQ posted as a job", "job", "job", "Request for Quotations: Premises Insurance Service for ILO Offices in Iraq", true},
		{"kind from the source", "job", "", "RFP: Endline evaluation of the WASH programme", true},
		{"invitation to bid", "job", "job", "Invitation to Bid - Construction of boreholes", true},
		{"expression of interest", "job", "job", "Expression of Interest: Roster of translators", true},
		{"call for proposals", "job", "job", "Call for Proposals – Youth livelihoods grants", true},
		{"a job about tenders", "job", "job", "RFP Writer", false},
		{"procurement officer", "job", "job", "Procurement Officer (Tenders and RFQs)", false},
		{"a tender source keeps its notices", "tender", "tender", "Request for Quotation: Supply of ICT equipment", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			src := testSource()
			src.Kinds = []string{c.sourceKind}
			res := crawlaccept.Accept(crawlaccept.Input{Opp: domain.ExternalOpportunity{
				Kind: c.oppKind, Title: c.title, IssuingEntity: "ILO", Description: desc,
				ApplyURL: "https://reliefweb.int/job/1", Deadline: &deadline,
				AnchorLocation: &domain.Location{Country: "IQ"},
			}, Source: src, Kinds: reg})
			if !c.rejected {
				require.Nil(t, res.Rejected, "%+v", res.Rejected)
				require.Equal(t, c.sourceKind, res.Accepted.Kind)
				return
			}
			require.Nil(t, res.Accepted)
			require.NotNil(t, res.Rejected)
			require.Equal(t, crawlaccept.ReasonProcurementNotice, res.Rejected.Reason)
			require.Equal(t, "job", res.Rejected.Kind)
			require.Equal(t, c.title, res.Rejected.Title)
		})
	}
}

// Text double-encoded by a feed (UTF-8 read as Latin-1, encoded again) is
// repaired at ingest, whatever the source: RemoteOK serves most of its
// descriptions like this.
func TestAccept_RepairsDoubleEncodedText(t *testing.T) {
	t.Parallel()
	res := crawlaccept.Accept(crawlaccept.Input{
		Opp: domain.ExternalOpportunity{
			Kind:           "job",
			Title:          "Social Systems Lead Auditor â\u0080\u0093 North UK",
			IssuingEntity:  "SociÃ©tÃ© GÃ©nÃ©rale de Surveillance",
			Description:    "SGS â\u0080\u0093 the worldâ\u0080\u0099s leading testing,Â inspectionÂ and certification company. Weâ€™re hiring auditors.",
			HowToApply:     "Send your CV â€” we reply within a week.",
			ApplyURL:       "https://remoteok.com/remote-jobs/1",
			ExternalID:     "sgs-1",
			LocationText:   "UK",
			AnchorLocation: &domain.Location{Country: "BR", Region: "SÃ£o Paulo", City: "SÃ£o Paulo"},
			Attributes:     map[string]any{"benefits": "Weâ€™re remote-first"},
		},
		Source: testSource(),
		Kinds:  jobRegistry(t),
	})
	require.Nil(t, res.Rejected, "%+v", res.Rejected)
	got := res.Accepted
	require.Equal(t, "Social Systems Lead Auditor – North UK", got.Title)
	require.Equal(t, "Société Générale de Surveillance", got.IssuingEntity)
	desc, _ := got.Attributes["description"].(string)
	require.Contains(t, desc, "SGS – the world’s leading testing,")
	require.Contains(t, desc, "We’re hiring")
	require.NotContains(t, desc, "Â")
	require.Contains(t, got.HowToApply, "Send your CV — we reply within a week.")
	require.Equal(t, "São Paulo", got.AnchorCity)
	require.Equal(t, "São Paulo", got.AnchorRegion)
	require.Equal(t, "São Paulo", got.Attributes["city"])
	require.Equal(t, "We’re remote-first", got.Attributes["benefits"])
}

// The hard key (a board posting's identity) is built from the title, employer
// and place as the feed sent them, so a listing stored before the repair
// keeps its canonical rather than forking into a second one; only the stored
// text is repaired.
func TestAccept_RepairKeepsTheListingsIdentity(t *testing.T) {
	t.Parallel()
	accept := func(title string) *crawlaccept.Result {
		res := crawlaccept.Accept(crawlaccept.Input{
			Opp: domain.ExternalOpportunity{
				Kind: "job", Title: title, IssuingEntity: "Acme",
				Description: "A long enough description of this opportunity for the verify gate to accept it fully.",
				ApplyURL:    "https://remoteok.com/remote-jobs/2", ExternalID: "eng-2", LocationText: "Worldwide",
			},
			Source: testSource(),
			Kinds:  jobRegistry(t),
		})
		require.Nil(t, res.Rejected, "%+v", res.Rejected)
		return &res
	}
	broken := accept("Engineering Manager â\u0080\u0093 Backend")
	again := accept("Engineering Manager â\u0080\u0093 Backend")
	fixed := accept("Engineering Manager – Backend")
	require.Equal(t, "Engineering Manager – Backend", broken.Accepted.Title)
	require.Equal(t, broken.Accepted.HardKey, again.Accepted.HardKey, "the same feed text keeps its identity")
	require.NotEqual(t, fixed.Accepted.HardKey, broken.Accepted.HardKey, "the identity is the feed's text, not the repaired one")
}
