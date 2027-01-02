# Employer verification (P2-05)

Verified-employer badges tell seekers that Stawi CV checked a small, fixed
set of real signals on a company workspace. The checks are deterministic and
explainable: there is no model, no manual allow-list and no inferred claim.
The criteria below are the **current implementation (criteria version 1)**;
the exact thresholds are proposed defaults and can be tuned without changing
the public badge wording.

## Checks (criteria version 1)

A company workspace is **verified** only when all five checks pass:

| Code | Check | Real signal used |
|---|---|---|
| `verified_contact` | The workspace has a verified email or phone contact on record. | `ats_workspaces.contact_verified_at`, recorded when `CreateWorkspace` accepts the caller's verified email/phone contact (`EmailVerifier.VerifiedContacts`). A legacy workspace with no timestamp can record it when its owner, in their own request, proves a verified contact. |
| `company_name` | The company profile has a real, plain-text name. | The institution profile's name passes the same normalisation as workspace names (2–100 characters, no links, markup or control characters). |
| `company_website` | The company profile has a public http(s) website. | The stored website parses as an absolute `http`/`https` URL with a dotted public host name and no userinfo. |
| `posting_history` | The workspace has created at least one job. | Non-deleted rows in `ats_jobs` for the workspace partition. |
| `moderation_clear` | No confirmed scam flag and no moderator-removed listing for the workspace. | `GET /_internal/employers/standing` on matching reads the catalog: resolved scam flags whose resolution was `hide`, and Hire listings hidden with a moderation/scam reason (`moderation:%`, `flag_resolved_hide%`, `scam flag threshold`). Employer unlist/close/expiry reasons are not removals. |

If the catalog standing lookup is not configured, unreachable or errors, the
evaluation fails (no badge is granted and an existing confirmed status is left
alone rather than overwritten with an unverified result). The badge is never
granted on an assumption that a missing lookup is clean.

### What the badge does not claim

The badge does **not** claim that an employer:

- is registered or licensed as a business (no registry lookup is made);
- owns the website/domain or the email address (only that the workspace has a
  verified sign-in contact and a syntactically public website URL);
- has paid, will respond, or has no other unflagged bad listings;
- has been reviewed by a human. The checks are automated and deterministic.

The public badge shows the label **“Verified employer”** next to the employer
name on the job page (server-rendered and in the React island), and as
`verified: true` on the public company embed (`GET /api/companies/{id}/jobs`
and `/embed/companies/{id}`), sourced from the same listing attribute. The
About-the-company block remains the employer-written brand text.

## Persistence and privacy

`ats_employer_verifications` (ATS registry partition, one row per workspace,
unique `workspace_id`) stores:

- `status`: `unverified` | `verified` | `revoked`;
- `evidence_json`: only the criteria version and the five `{code, passed}`
  check outcomes (no contact details, emails, phones, website values, listing
  ids or moderator notes);
- `evaluated_at`, `verified_at`;
- `revoked_at`, `revoked_by` (operator profile id), `revocation_reason`.

No database locks are used: writes are conditional updates on the row's
optimistic version plus the unique `workspace_id` index, and re-evaluation
is idempotent (same status, stable `verified_at`, one row).

The employer-facing `CompanyProfile` RPC exposes only `verified`,
`verification_status` and `verified_at`. It never returns the evidence,
moderator actor or revocation reason. Public listing consumers receive only
the boolean `attributes.employer_verified` (from the listing event's
`company.verified`); private fields never enter the catalog attributes or the
public API (`apps/api` `publicAttributes`).

## Evaluation and refresh

Evaluation runs on demand, synchronously and idempotently:

- `UpdateCompanyProfile` / `UploadCompanyLogo` re-evaluate the workspace after
  saving the profile, then refresh its listed jobs so the public badge follows
  the new state.
- `PublishJob` evaluates before building the listing event, so a qualifying
  employer's first listing carries the badge; if the status changed, the
  workspace's other listed jobs are refreshed too.
- Operators/moderators can call
  `POST /_admin/employers/verification/refresh` on the ATS service
  (`?workspace_id=<id>` for one workspace, or a bounded batch,
  `?limit=100`, oldest first). It is admin/moderator authenticated
  (`httpmw.RequireAdmin`; roles `admin`, `moderator`) and writes no audit row
  for automatic evaluation; it returns each evaluated workspace's status and
  whether it changed.
- There is **no** new in-process ticker or goroutine. If periodic refresh is
  wanted later, it must be a Trustage schedule calling a Connect/admin pass,
  registered idempotently on setup.

## Revocation path

Moderators/operators revoke a badge with:

```http
POST /_admin/employers/{workspaceId}/verification/revoke
Content-Type: application/json

{"reason": "why the badge is being revoked"}
```

- Authentication: the ATS admin gate (`httpmw.RequireAdmin`): verified JWT
  with an `admin` or `moderator` role (or configured admin token/service
  caller in deployments that enable them). Unauthenticated callers get 401;
  non-admin/moderator callers get 403.
- `reason` is required (400 when blank) and is stored on the verification row
  and in the append-only `admin_audit_log` row (action
  `employer_verification.revoke`, resource `employer_verification`, resource
  id = workspace id, actor = verified operator profile). The change and audit
  entry commit in one transaction; if the audit row cannot be written the
  revocation fails.
- The status becomes `revoked` with `revoked_at`, `revoked_by` and
  `revocation_reason`. Revocation is **sticky**: later evaluations and profile
  saves keep the workspace revoked and never restore the badge automatically.
- The ATS immediately republishes every open, listed job of the workspace with
  `company.verified=false`; the catalog applies the newer revision and the
  public badge disappears. The endpoint is idempotent (a repeat returns the
  revoked row and writes no second audit row), and a retry also re-runs the
  listing refresh if the first call failed mid-way.

## Tests

- `apps/ats/tests/employer_verification_test.go`: qualification, check
  evidence, public listing flag without private fields, constituent failure
  (website removed), moderation standing, idempotent refresh, auth-gated
  audited revocation, sticky revocation and employer visibility.
- `apps/ats/service/business/employer_verification_internal_test.go`:
  website URL rules.
- `apps/matching/service/http/v1/employer_standing_integration_test.go`:
  catalog standing counts and workspace isolation.
- `pkg/jobqueue/employer_post_integration_test.go`: public
  `attributes.employer_verified` follows `company.verified` and clears on a
  later unverified event.
- `apps/api/cmd/embed_test.go` and `embed_integration_test.go`: the public
  company embed JSON and frame expose `verified` only from the public listing
  attribute.
- `ui/e2e/unit/job-page.test.ts` and `ui/e2e/tests/job.spec.ts`: seeker badge
  on the job page (SSR and hydrate) only when the public flag is true.
- `ui/e2e/unit/hire-wire.test.ts` and `ui/e2e/tests/hire-workspaces.spec.ts`:
  Hire wire mapping and the employer's Settings status panel.

## Limitations

- Existing workspaces evaluated before this feature have no
  `contact_verified_at`; they qualify once their owner saves/reopens the
  company profile (or an operator refresh runs after the owner has proved a
  verified contact).
- Catalog standing is read through matching's internal endpoint; ATS and
  matching must share the configured service-caller credentials. A deployment
  without that link fails closed (no badges).
- The checks are deliberately narrow and do not replace scam moderation,
  employer identity checks or legal registration verification.
