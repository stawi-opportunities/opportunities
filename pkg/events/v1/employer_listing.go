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
}
