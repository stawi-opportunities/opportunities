# Company profiles

Date: 2026-12-27
Status: implemented

## Problem

A company workspace was only a name on `ats_workspaces`; jobs carried a
free-text `employer_name`. Applicants had no reliable brand context (logo,
description, website, industry, location) to recognise the employer, and no
company record existed in service-profile.

## Design

**Company profile = a service-profile `INSTITUTION` profile.** The ATS
stores only its id on the company workspace (`ats_workspaces.company_profile_id`)
and reuses it for every job and listing of that workspace. Personal
workspaces (free/household posts) keep their optional free-text business name
and have no company profile.

### service-profile contract

Institution profiles are created by platform services with no contact; the
wire contract's required `contact` field carries the caller's non-address
reference, and a non-address on a platform-service institution create is
treated as contactless. Properties (same keys as the institution profile
contract in service-profile `docs/COMPANY_PROFILES.md`):

| Key | Meaning |
|-----|---------|
| `au_name` | display name, 2-100 chars |
| `au_avater_uri` | logo URL, `https://` or `mxc://` |
| `description` | plain-text description, <= 2000 chars |
| `website` | http(s) URL |
| `industry` | industry/sector, <= 100 chars |
| `country` | ISO 3166-1 alpha-2 |
| `city` | city, <= 100 chars |
| `external_ref` | immutable idempotency reference; unique among live profiles |

`Create` returns the existing profile when `external_ref` repeats, so a
retried provisioning call never creates a duplicate. Partial property updates
overlay the latest ledger entries on the profile's creation properties, so a
partial update never loses the fields the profile was created with.

### Logo uploads

Employers can upload a logo file (PNG, JPEG or WebP, at most 512 KiB) or
paste an image URL. `UploadCompanyLogo` validates and stores the bytes;
`UpdateCompanyProfile` fetches an external logo URL safely (http/https, public
addresses only, no private/loopback/link-local/CGNAT destinations, redirects
re-checked, 15s timeout, 512 KiB limit), validates the image and stores it in
service-files as PUBLIC media. The stored public URL is
`<FILES_PUBLIC_BASE_URL>/service_file/<media_id>`; an already-stored URL is
reused without re-fetching. Images must be real PNG/JPEG/WebP files, 16×16 to
4096×4096 and at most 4 MP.

### ATS

- `Workspace.CompanyProfileID` references the institution profile; creation
  provisions it with `external_ref = opportunities-ats:company:<owner>:sha256(nameKey)>`
  and a profile failure rolls back the workspace provision.
- `GetCompanyProfile` lazily provisions a profile for pre-feature workspaces.
- `UpdateCompanyProfile` validates and canonicalises (name via
  `NormalizeWorkspaceName`, https logo, http(s) website, `locale.CountryCode`
  country), updates service-profile, renames the workspace (plus its jobs'
  `employer_name`) when needed, and bumps every open published job's listing
  revision so the public catalog receives the new brand.
- Company jobs derive `employer_name` from the workspace, never from
  free-text supplied on the job. Listing events carry a `company` block
  (`EmployerListingV1.Company`).
- The catalog copies the profile to listing attributes: `company_profile_id`,
  `logo_url`, `company_profile` (description), `company_website`,
  `company_industry`, `company_country`, `company_city`, replacing stale
  values when a field is cleared.
- Public job pages (SSR and React) show an "About <company>" block with the
  logo, industry/location, description and website, and put the logo,
  description and website in the `JobPosting` `hiringOrganization` JSON-LD.
- Hire Settings has a Company profile form for owners and recruiters;
  interviewers can read it. New ATS permissions: `ats_company_view`
  (all roles) and `ats_company_manage` (owners, recruiters, service).

### Permissions

service-ats needs `service_profile` `profile_create` and `profile_update` on
its existing home-partition `partition_only` grant (service-authentication
migration `20261227_03_service_ats_company_profiles.sql`), in addition to the
`profile_view`/`contact_manage` it already holds.
