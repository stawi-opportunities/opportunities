package eventsv1

// SubjectEmployerListing carries a Stawi CV Hire (ATS) job's public-listing
// state to the catalog: apps/ats publishes one EmployerListingV1 per
// listing change from its outbox; the worker applies it to the
// opportunities table (jobqueue.Store.ApplyEmployerListing).
const SubjectEmployerListing = "svc.opportunities.catalog.employer_listing.v1"

// EmployerListingV1 is the full desired public state of one ATS job at
// Revision. Consumers apply a message only when Revision is newer than the
// one they hold, so redelivery and reordering are harmless.
type EmployerListingV1 struct {
	// JobID is the ATS job id (an xid); it is also the listing's
	// canonical_id, so the public page and the apply call share one id.
	JobID       string `json:"job_id"`
	TenantID    string `json:"tenant_id"`
	PartitionID string `json:"partition_id"`
	Revision    int64  `json:"revision"`
	// Listed is true while the job is open and published; false takes the
	// listing out of public search (Reason says why: unpublished, closed).
	Listed bool   `json:"listed"`
	Reason string `json:"reason,omitempty"`

	Title        string `json:"title"`
	Description  string `json:"description,omitempty"`
	Location     string `json:"location,omitempty"`
	EmployerName string `json:"employer_name,omitempty"`
	// ApplyURLTemplate is the listing's apply link; "{slug}" is replaced by
	// the listing's slug (the catalog assigns it).
	ApplyURLTemplate string `json:"apply_url_template"`
	// PublishedAt is RFC3339.
	PublishedAt string `json:"published_at,omitempty"`

	// Post is set when the job is a free post by a household or small
	// business (ATS origin "post"), not a Hire workspace job. The catalog
	// holds such a listing for review (see PostListingV1) and never shows
	// its contact number publicly.
	Post *PostListingV1 `json:"post,omitempty"`
}

// Contact methods of a post: how seekers reach the poster.
const (
	PostContactCall     = "call"
	PostContactWhatsApp = "whatsapp"
	PostContactBoth     = "both"
)

// Pay periods of a post (attributes.salary_period on the listing).
const (
	PayPeriodHour  = "hour"
	PayPeriodDay   = "day"
	PayPeriodWeek  = "week"
	PayPeriodMonth = "month"
	PayPeriodJob   = "job"
)

// PostListingV1 is what a free post adds to its listing. ContactPhone is
// private: the catalog stores it outside every public column and serves it
// only to a signed-in seeker while the listing is visible.
type PostListingV1 struct {
	// PosterProfileID is the poster (the ATS caller); the catalog uses it
	// for the review hold (trusted posters) and the poster's status view.
	PosterProfileID string `json:"poster_profile_id"`
	// Occupation is the occupation label the poster picked ("House help").
	Occupation string `json:"occupation,omitempty"`
	// Country is ISO 3166-1 alpha-2; City the poster's town.
	Country string `json:"country,omitempty"`
	City    string `json:"city,omitempty"`
	// PayMin/PayMax are whole currency units (0: not given); PayPeriod is
	// one of the PayPeriod* values; PayCurrency ISO 4217.
	PayMin      int64  `json:"pay_min,omitempty"`
	PayMax      int64  `json:"pay_max,omitempty"`
	PayCurrency string `json:"pay_currency,omitempty"`
	PayPeriod   string `json:"pay_period,omitempty"`
	// EmploymentType is full_time, part_time, temporary or casual.
	EmploymentType string `json:"employment_type,omitempty"`
	// StartDate is YYYY-MM-DD ("" = as soon as possible).
	StartDate string `json:"start_date,omitempty"`
	// ExpiresAt is RFC3339: the listing's deadline.
	ExpiresAt string `json:"expires_at"`
	// ContactPhone is E.164 ("+254712345678"); ContactMethod a PostContact*.
	ContactPhone  string `json:"contact_phone"`
	ContactMethod string `json:"contact_method"`
	// HoldReason is the scam hold the poster's text triggered
	// (crawlaccept.HoldReason: fee, mlm, phone_only), "" for none.
	HoldReason string `json:"hold_reason,omitempty"`
	// ContentHash fingerprints the public text (title, description, pay);
	// a changed hash is a content edit the catalog re-checks.
	ContentHash string `json:"content_hash"`
}
