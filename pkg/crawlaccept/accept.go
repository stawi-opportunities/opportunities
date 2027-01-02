// Package crawlaccept is the single place a crawled ExternalOpportunity
// becomes either a durable ingest payload or a structured rejection.
//
// Both apps/crawler (source-level extract) and apps/frontier-worker call
// Accept so "what counts as a storable job" cannot drift between paths.
package crawlaccept

import (
	"maps"
	"strings"
	"time"

	"github.com/rs/xid"

	"github.com/stawi-opportunities/opportunities/pkg/crawlpolicy"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	eventsv1 "github.com/stawi-opportunities/opportunities/pkg/events/v1"
	"github.com/stawi-opportunities/opportunities/pkg/normalize"
	"github.com/stawi-opportunities/opportunities/pkg/opportunity"
)

// BoardDefaultDeadlineAttr is the ingest attribute marking a listing from
// a board that stamps crawl-day + 30 deadlines. The worker moves it onto
// jobqueue.Canonical; it is never stored.
const BoardDefaultDeadlineAttr = "board_default_deadline"

// ReservedDestinationAttr is the attribute destination enrichment owns
// (pkg/destination); ingest never carries it.
const ReservedDestinationAttr = "destination"

// Input is one extracted record plus the source context needed to gate it.
type Input struct {
	Opp    domain.ExternalOpportunity
	Source *domain.Source
	// Kinds is the opportunity registry (nil → skip Verify; not for prod).
	Kinds *opportunity.Registry
	// Normalizer is optional; when nil, ExternalToVariant is used.
	Normalizer *normalize.Normalizer
	// Now overrides the scrape timestamp (tests).
	Now func() time.Time
}

// Result is either an accepted ingest envelope payload or a rejection.
type Result struct {
	// Accepted is non-nil when the record may be enqueued.
	Accepted *eventsv1.VariantIngestedV1
	// Rejected is set when Verify failed. Callers write audit rows.
	Rejected *Reject
}

// ReasonProcurementNotice rejects a "job" whose title is a procurement
// notice (opportunity.IsProcurementNotice).
const ReasonProcurementNotice = "procurement_notice"

// Reject carries structured rejection info for telemetry + ledgers.
type Reject struct {
	Kind    string
	Title   string
	Reason  string // low-cardinality: mismatch | missing_<field> | unknown
	Missing []string
	Detail  string // human-readable mismatch or missing list
}

// Accept prepares, verifies, normalizes, and packs one opportunity.
// It never talks to the network or the queue — pure decision + shape.
func Accept(in Input) Result {
	if in.Source == nil {
		return Result{Rejected: &Reject{Reason: "unknown", Detail: "source required"}}
	}
	opp := in.Opp
	Prepare(&opp, in.Source)

	kind := opp.Kind
	// A procurement notice (request for quotation, RFP, invitation to bid,
	// ...) is an organisation buying, not hiring: boards such as ReliefWeb
	// list them as jobs. It never becomes a job, whatever the source says.
	if (kind == "" || kind == "job") && opportunity.IsProcurementNotice(opp.Title) {
		return Result{Rejected: &Reject{
			Kind:   "job",
			Title:  opp.Title,
			Reason: ReasonProcurementNotice,
			Detail: "title is a procurement notice (request for quotation or proposal, invitation to bid, expression of interest, call for tender)",
		}}
	}
	if in.Kinds != nil {
		if res := opportunity.Verify(&opp, in.Source, in.Kinds); !res.OK {
			return Result{Rejected: &Reject{
				Kind:    kind,
				Title:   opp.Title,
				Reason:  RejectionReason(res),
				Missing: res.Missing,
				Detail:  rejectDetail(res),
			}}
		}
	}

	now := time.Now().UTC()
	if in.Now != nil {
		now = in.Now().UTC()
	}

	// Country fallback for normalize: extracted anchor wins (Prepare
	// already filled blanks from source); pass source country as the
	// final fallback parameter.
	srcCountry := strings.TrimSpace(in.Source.Country)
	var variant normalize.JobVariant
	if in.Normalizer != nil {
		variant = in.Normalizer.Normalize(
			&opp, in.Source.ID, srcCountry, string(in.Source.Type), in.Source.Language, now,
		)
	} else {
		variant = normalize.ExternalToVariant(
			opp, in.Source.ID, srcCountry, string(in.Source.Type), in.Source.Language, now,
		)
	}
	if kind == "" {
		kind = "job"
	}
	// The identity (variant.HardKey) is built; now the display text.
	variant.Title = domain.RepairMojibake(variant.Title)
	variant.Company = domain.RepairMojibake(variant.Company)
	variant.LocationText = domain.RepairMojibake(variant.LocationText)
	variant.City = domain.RepairMojibake(variant.City)
	variant.Region = domain.RepairMojibake(variant.Region)

	attrs := maps.Clone(opp.Attributes)
	if attrs == nil {
		attrs = map[string]any{}
	}
	// Free-text attributes a connector supplied, as the catalog backfill
	// repairs them (catalogfix), so a re-crawl does not break them again.
	for k, v := range attrs {
		if str, ok := v.(string); ok {
			attrs[k] = domain.RepairMojibake(str)
		}
	}
	attrs["description"] = variant.Description
	// Never put how_to_apply into Attributes — attributes are returned on the
	// public jobs API. The paywalled body rides on the envelope field only.
	delete(attrs, "how_to_apply")
	// attributes.destination is the destination enrichment's provenance and
	// field hold (pkg/destination). The catalogue upsert merges attributes
	// with ||, so a connector (or LLM extraction) supplying the key would
	// overwrite the hold, or forge one: it is reserved.
	delete(attrs, ReservedDestinationAttr)
	delete(attrs, ModerationAttr)
	attrs["language"] = variant.Language
	attrs["remote_type"] = variant.RemoteType
	attrs["employment_type"] = variant.EmploymentType
	attrs["location_text"] = variant.LocationText
	attrs["content_hash"] = variant.ContentHash
	// Categories are stored as slugs of the kind's taxonomy
	// (opportunity.CategorySlug), the keys the public category pages,
	// filters and facets use. Extracted labels (often the board's own) are
	// mapped into the taxonomy (opportunity.NormalizeCategory); a listing
	// with none that fits is classified from its title and the kind's
	// descriptive attributes. A
	// listing no rule matches gets none, not "other", so the key stays absent
	// for a better classifier to fill.
	cats := make([]string, 0, len(opp.Categories))
	seen := map[string]bool{}
	var labels []string
	for _, c := range opp.Categories {
		if l := strings.TrimSpace(c); l != "" {
			labels = append(labels, l)
		}
		if s := opportunity.NormalizeCategory(kind, c); s != "" && !seen[s] {
			seen[s] = true
			cats = append(cats, s)
		}
	}
	// The board's own labels are kept beside the taxonomy, so the mapping
	// can be revisited without a re-crawl.
	if len(labels) > 0 {
		attrs[opportunity.SourceCategoriesAttr] = labels
	}
	if len(cats) == 0 {
		if c := opportunity.ClassifyCategory(kind, opportunity.CategoryTexts(kind, domain.DecodeEntities(domain.RepairMojibake(opp.Title)), opp.Attributes)...); c != "" {
			cats = append(cats, c)
		}
	}
	if len(cats) > 0 {
		attrs["categories"] = cats
	}
	if variant.Region != "" {
		attrs["region"] = variant.Region
	}
	if variant.City != "" {
		attrs["city"] = variant.City
	}
	if variant.PostedAt != nil {
		attrs["posted_at"] = variant.PostedAt.Format(time.RFC3339)
	}
	// Boards that stamp crawl day + 30 on listings stating no deadline:
	// that date is not a deadline. The marker tells the catalog merge to
	// clear such a date stored by earlier ingest (jobqueue Complete).
	deadline := variant.Deadline
	if domain.StampsBoardDefaultDeadline(in.Source.BaseURL) {
		attrs[BoardDefaultDeadlineAttr] = true
		if opp.Deadline != nil && normalize.IsBoardDefaultDeadline(*opp.Deadline, opp.PostedAt, now) {
			deadline = ""
		}
	}
	if deadline != "" {
		attrs["deadline"] = deadline
	}
	// The source's reuse terms (no redistribution, link-back), by the
	// source's own base URL: what the listing's apply URL points at never
	// decides them.
	if terms := crawlpolicy.SourceTerms(in.Source.BaseURL); terms != "" {
		attrs[crawlpolicy.SourceTermsAttr] = terms
	} else {
		delete(attrs, crawlpolicy.SourceTermsAttr) // a connector cannot claim terms
	}
	if variant.Seniority != "" {
		attrs["seniority"] = variant.Seniority
	}

	assessment, holdReason := assessForPublish(kind, in.Source, variant.Company, opp.Title, variant.Description)
	if holdReason != "" || assessment.Score > 0 || assessment.Verdict != ScamVerdictClean {
		attrs[ModerationAttr] = ScamAssessmentAttribute(assessment, now)
	}

	payload := &eventsv1.VariantIngestedV1{
		VariantID:     xid.New().String(),
		SourceID:      in.Source.ID,
		ExternalID:    variant.ExternalID,
		HardKey:       variant.HardKey,
		Kind:          kind,
		Stage:         string(domain.StageRaw),
		Title:         variant.Title,
		ApplyURL:      variant.ApplyURL,
		SourceURL:     variant.SourceURL,
		HowToApply:    variant.HowToApply,
		IssuingEntity: variant.Company,
		AnchorCountry: variant.Country,
		AnchorRegion:  variant.Region,
		AnchorCity:    variant.City,
		Remote:        variant.RemoteType == "remote",
		Currency:      variant.Currency,
		AmountMin:     variant.SalaryMin,
		AmountMax:     variant.SalaryMax,
		Attributes:    attrs,
		ScrapedAt:     now,
		HoldReason:    holdReason,
	}
	return Result{Accepted: payload}
}

// Prepare mutates opp in place with the standard pre-Verify fallbacks
// every path must apply so Verify sees complete records.
func Prepare(opp *domain.ExternalOpportunity, src *domain.Source) {
	if opp == nil || src == nil {
		return
	}
	// Text a feed decoded as Latin-1 and encoded again ("Weâ€™re"), from any
	// source, is repaired (domain.RepairMojibake). The description and the
	// application steps here; the title, employer and place after the hard
	// key is built from them as the feed sent them (Accept), so a listing
	// stored before this repair keeps its identity instead of forking.
	opp.Description = domain.RepairMojibake(opp.Description)
	opp.HowToApply = domain.RepairMojibake(opp.HowToApply)
	// Apply URL chain: explicit → source_url → never invent base_url here
	// (base_url as apply_url is almost always wrong for multi-job boards).
	if strings.TrimSpace(opp.ApplyURL) == "" {
		opp.ApplyURL = strings.TrimSpace(opp.SourceURL)
	}
	// Kind: connector tag, else source's first declared kind.
	if strings.TrimSpace(opp.Kind) == "" && len(src.Kinds) > 0 {
		opp.Kind = src.Kinds[0]
	}
	if strings.TrimSpace(opp.Kind) == "" {
		opp.Kind = "job"
	}
	// Country, as ISO-3166 alpha-2: the extracted country, else one the
	// location text names, else the source's (normalize.ResolveCountry).
	// Resolved before the source fill below, so the source's country does
	// not pass for an extracted one.
	country := normalize.ResolveCountry(opp.AnchorLocation, opp.LocationText, src.Country)
	// Fill a blank country from the source and build a blank location text
	// from the structured location, with the values as extracted: that text
	// is part of the listing's hard key, so normalising the country must not
	// change it (it would fork every such listing into a new canonical).
	if src.Country != "" {
		if opp.AnchorLocation == nil {
			opp.AnchorLocation = &domain.Location{Country: src.Country}
		} else if strings.TrimSpace(opp.AnchorLocation.Country) == "" {
			opp.AnchorLocation.Country = src.Country
		}
	}
	if strings.TrimSpace(opp.LocationText) == "" && opp.AnchorLocation != nil {
		parts := make([]string, 0, 3)
		for _, p := range []string{opp.AnchorLocation.City, opp.AnchorLocation.Region, opp.AnchorLocation.Country} {
			if s := strings.TrimSpace(p); s != "" {
				parts = append(parts, s)
			}
		}
		opp.LocationText = strings.Join(parts, ", ")
	}
	if country != "" {
		if opp.AnchorLocation == nil {
			opp.AnchorLocation = &domain.Location{}
		}
		opp.AnchorLocation.Country = country
	}
}

// RejectionReason categorises a VerifyResult into a low-cardinality label.
func RejectionReason(r opportunity.VerifyResult) string {
	if r.Mismatch != "" {
		return "mismatch"
	}
	if len(r.Missing) > 0 {
		return "missing_" + r.Missing[0]
	}
	return "unknown"
}

func rejectDetail(r opportunity.VerifyResult) string {
	if r.Mismatch != "" {
		return r.Mismatch
	}
	if len(r.Missing) > 0 {
		return "missing: " + strings.Join(r.Missing, ",")
	}
	return "rejected"
}
