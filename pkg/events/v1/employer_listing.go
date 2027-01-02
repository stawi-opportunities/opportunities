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
	// Company is the employer's company profile (service-profile institution
	// profile), when the job is in a company workspace. The catalog copies
	// its brand details into the listing attributes for the job page.
	Company *CompanyListingV1 `json:"company,omitempty"`
	// ApplyURLTemplate is the listing's apply link; "{slug}" is replaced by
	// the listing's slug (the catalog assigns it).
	ApplyURLTemplate string `json:"apply_url_template"`
	// PublishedAt is RFC3339.
	PublishedAt string `json:"published_at,omitempty"`

	// Post is set when the job is a free post by a household or small
	// business (ATS origin "post", in the poster's personal workspace). The
	// catalog holds such a listing for review (see PostListingV1).
	Post *PostListingV1 `json:"post,omitempty"`
}

// CompanyListingV1 is the public brand of an employer (a company
// workspace's profile-service institution profile). Name travels as the
// listing's EmployerName; these details render on the job page.
type CompanyListingV1 struct {
	ProfileID   string `json:"profile_id,omitempty"`
	LogoURL     string `json:"logo_url,omitempty"`
	Description string `json:"description,omitempty"`
	Website     string `json:"website,omitempty"`
	Industry    string `json:"industry,omitempty"`
	Country     string `json:"country,omitempty"`
	City        string `json:"city,omitempty"`
	// Verified is the employer's current Stawi CV verification status
	// (docs/ops/employer-verification.md). It becomes the listing's public
	// attributes.employer_verified badge; revocation sends false and the
	// badge disappears. Never set from anything but the ATS verification
	// record.
	Verified bool `json:"verified,omitempty"`
}

// Pay periods of a post (attributes.salary_period on the listing).
const (
	PayPeriodHour  = "hour"
	PayPeriodDay   = "day"
	PayPeriodWeek  = "week"
	PayPeriodMonth = "month"
	PayPeriodJob   = "job"
)

// PostListingV1 is what a free post adds to its listing. A post carries no
// contact details: seekers apply on the site (ApplyToJob) and the poster
// manages applicants in Stawi CV Hire. (Messages from before this change
// may still carry contact_phone/contact_method; they are ignored.)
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
	// HoldReason is the content hold the poster's text triggered
	// (crawlaccept.HoldReason: fee, mlm, phone_only, gender, age, tribe,
	// religion), "" for none.
	HoldReason string `json:"hold_reason,omitempty"`
	// ContentHash fingerprints the public text (title, description, pay);
	// a changed hash is a content edit the catalog re-checks.
	ContentHash string `json:"content_hash"`
}
