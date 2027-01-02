package main

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/jobqueue"
)

// companyJobsSQL lists one Hire workspace's currently open jobs.
//
// company id is employer_listings.partition_id: the workspace's data
// partition, written when the ATS publishes the job. It does not change
// when the employer renames itself, and it is not the employer name, so
// two companies that share a name stay apart. source_id keeps crawled
// listings (and any other source) out. listed plus the live predicate
// keep unpublished, closed, expired, held and moderator-hidden rows out.
//
// The partition_id index on employer_listings and the primary key of
// opportunities serve the join. limit is one past the page so the caller
// can tell that further rows exist.
var companyJobsSQL = `
SELECT o.canonical_id, o.title,
       COALESCE(o.issuing_entity, ''),
       COALESCE(o.city, ''),
       o.remote,
       COALESCE(o.employment_type, ''),
       COALESCE(o.posted_at, o.first_seen_at),
       o.apply_url
FROM opportunities o
INNER JOIN employer_listings e ON e.job_id = o.canonical_id
WHERE e.partition_id = $1
  AND e.listed = true
  AND o.source_id = $2
  AND o.hidden = false
  AND o.status = 'active'
  AND ` + domain.DeadlineOpenSQL("o.deadline") + `
ORDER BY COALESCE(o.posted_at, o.first_seen_at) DESC, o.canonical_id DESC
LIMIT $3`

// ListCompanyJobs reads the public catalog. limit is capped at embedJobLimit;
// the result's Truncated flag is set when another row exists past it.
func (p *jobsPostgres) ListCompanyJobs(ctx context.Context, companyID string, limit int) (companyJobPage, error) {
	var page companyJobPage
	if p == nil {
		return page, fmt.Errorf("company jobs: no backend")
	}
	if limit < 1 || limit > embedJobLimit {
		limit = embedJobLimit
	}
	db, err := p.sqlDB(ctx, true)
	if err != nil {
		return page, fmt.Errorf("company jobs: %w", err)
	}
	rows, err := db.QueryContext(ctx, companyJobsSQL, companyID, jobqueue.EmployerSourceID, limit+1)
	if err != nil {
		return page, fmt.Errorf("company jobs: %w", err)
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		job, issuer, err := scanCompanyJob(rows)
		if err != nil {
			return page, err
		}
		if page.Company == "" {
			page.Company = issuer
		}
		page.Jobs = append(page.Jobs, job)
	}
	if err := rows.Err(); err != nil {
		return page, fmt.Errorf("company jobs: %w", err)
	}
	if len(page.Jobs) > limit {
		page.Truncated = true
		page.Jobs = page.Jobs[:limit]
	}
	// The public verified-employer badge travels as the boolean listing
	// attribute copied from the ATS verification record; never infer it
	// from anything else.
	if err := db.QueryRowContext(ctx, `SELECT EXISTS (
		SELECT 1 FROM opportunities o
		INNER JOIN employer_listings e ON e.job_id = o.canonical_id
		WHERE e.partition_id = $1
		  AND e.listed = true
		  AND o.source_id = $2
		  AND o.hidden = false
		  AND o.status = 'active'
		  AND `+domain.DeadlineOpenSQL("o.deadline")+`
		  AND o.attributes->>'employer_verified' = 'true')`, companyID, jobqueue.EmployerSourceID).Scan(&page.Verified); err != nil {
		return page, fmt.Errorf("company jobs: verified badge: %w", err)
	}
	return page, nil
}

func scanCompanyJob(rows *sql.Rows) (storedCompanyJob, string, error) {
	var (
		job    storedCompanyJob
		issuer string
		posted time.Time
	)
	if err := rows.Scan(
		&job.ID, &job.Title, &issuer, &job.Location, &job.Remote,
		&job.EmploymentType, &posted, &job.ApplyURL,
	); err != nil {
		return storedCompanyJob{}, "", fmt.Errorf("company jobs: %w", err)
	}
	job.Title = strings.TrimSpace(job.Title)
	job.Location = strings.TrimSpace(job.Location)
	job.ApplyURL = strings.TrimSpace(job.ApplyURL)
	if !posted.IsZero() {
		job.PostedAt = posted.UTC()
	}
	return job, strings.TrimSpace(issuer), nil
}
