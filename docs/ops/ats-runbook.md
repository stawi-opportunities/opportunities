# Employer ATS runbook

Service: `apps/ats` (Frame, **Postgres only**) · UI: `ui/ats`  
Layout follows **service-profile**: `cmd` / `config` / `migrations` / `service/{models,repository,business,handlers}` / `tests`.

Design: `docs/superpowers/specs/2026-08-10-employer-ats-design.md`

## Architecture (golang-patterns)

| Layer | Package |
|-------|---------|
| Interaction | `service/handlers` (**Connect RPC** `ats.v1.AtsService`; thin) |
| Business | `service/business` |
| Repository | `service/repository` (`datastore.BaseRepository`) |
| Models | `service/models` (`data.BaseModel`) |

**Setup vs runtime**

- Setup Job: `frame.ShouldRunSetup` → `repository.Migrate` only → exit  
- Runtime: `DATABASE_URL` Postgres pool required; **no** migrate, **no** sqlite  

**Tests:** `apps/ats/tests` — `frametests.FrameBaseTestSuite` + `testpostgres` (Docker).

## Local development

```bash
# Postgres (repo compose or any PG)
export DATABASE_URL=postgres://postgres:postgres@127.0.0.1:5432/ats?sslmode=disable

# One-shot migrate (setup process)
DO_SETUP=true DATABASE_URL=$DATABASE_URL go run ./apps/ats/cmd

# Runtime (dev tenancy headers — calendar required)
# Start service_calendar first (HTTP_ADDR=:8096).
AUTH_REQUIRE_JWT=false DATABASE_URL=$DATABASE_URL \
  CALENDAR_SERVICE_URI=http://127.0.0.1:8096 CALENDAR_SERVICE_DIRECT=true \
  go run ./apps/ats/cmd

# SPA (dev headers when JWT off)
cd ui/ats && VITE_ATS_DEV_HEADERS=true npm run dev
```

Or with existing monorepo infra:

```bash
make infra-up
# create DB/user as needed, then DO_SETUP + run as above
```

Dev auth headers (SPA, only with `VITE_ATS_DEV_HEADERS=true`): `X-Profile-ID`, `X-Tenant-ID`, `X-Partition-ID`.  
Production SPA: `VITE_OIDC_*` + `@stawi/auth-runtime` Bearer via `runtime.fetch`.

### Optional peer env (runtime)

| Env | Purpose |
|-----|---------|
| `NOTIFICATION_SERVICE_URI` | Interview email/ICS delivery |
| `MESSAGE_TEMPLATE_ATS_INTERVIEW_SCHEDULED` | Notify template name |
| `NOTIFICATION_SENDER_TENANT_ID` / `NOTIFICATION_SENDER_PARTITION_ID` | **Required with `NOTIFICATION_SERVICE_URI`.** The Stawi CV product partition candidate mail is sent under; its `support_contacts.email` (hello@stawicv.com) is the From address |
| `MESSAGE_TEMPLATE_ATS_APPLICATION_UPDATED` | Application-status template (received, rejected, hired) |
| `PUBLIC_SITE_URL` | Deep links in email (`/dashboard/#applications`) and the listing apply link (`/jobs/<slug>/#apply`) |
| `EMPLOYER_LISTING_QUEUE_URL` | **Required with JWT.** Publishes job listing changes (subject `svc.opportunities.catalog.employer_listing.v1`); the worker consumes the same stream and applies them to the public catalog |
| `MATCHING_SERVICE_URI` | opportunities-matching: consented talent (`GET /_internal/talent`) with this app's token (requested audiences include `/matching`) |
| `ATS_MATCHING_DATABASE_URL`, `ATS_PRODUCT_DATABASE_URL` | Ignored (warned): no direct access to matching's or the catalog's database |
| `ATS_OUTBOX_POLL_SECONDS` | Legacy in-process drain interval; ignored. The Trustage `ats-outbox-drain.json` schedule controls outbox cadence |
| `POST_PAYMENT_RECONCILE_SECONDS` | Legacy in-process sweep interval; ignored. The Trustage `ats-post-payments-reconcile.json` schedule controls cadence |
| `CALENDAR_SERVICE_URI` | **Required** — `service_calendar` base URL (only scheduling plane) |
| `CALENDAR_SERVICE_DIRECT` | `true` for local HTTP without OAuth mesh |
| `HIRE_SERVICE_CALLERS` | Comma-separated internal service names allowed on `GET /_internal/hires` (default `service_tradeflow`). The caller also needs the `/ats` audience. |
| `ADMIN_SHARED_SECRET` | Optional (≥16 bytes when set) admin shared secret for `/_admin/*` (operator `POST /_admin/posts/refund` and the Trustage sweep endpoints), passed as `X-Admin-Token` or Bearer. Use with `TRUSTAGE_WORKFLOW_AUTH=admin_token`; prefer Trustage service auth |
| `ADMIN_SERVICE_CALLERS` | Comma-separated internal service names allowed on `/_admin/*` with a verified service token carrying the `internal` role and the `/ats` audience (default `service_trustage`, Trustage's tenancy service account). Empty accepts no service tokens |

There is **no** SeedDemo RPC or auto-seed. Create jobs and candidates through the real API.

## Scheduled sweeps and outbox drains (Trustage)

ATS has **no in-process periodic tickers**. Every periodic job is a bounded
`POST /_admin/...` endpoint driven by a Trustage workflow in
`definitions/trustage/ats-*.json` (schedules in UTC; the crawler migration Job
syncs every top-level definition in that directory). Overlapping runs are safe
through leases, unique keys, optimistic versions and claimed activations; each
endpoint returns a JSON summary and answers **502** on failure so Trustage
retries.

| Definition | Cron (UTC) | Endpoint | Work |
|------------|------------|----------|------|
| `ats-workspace-sweep.json` | `*/5 * * * *` | `POST /_admin/workspaces/sweep` | Remove partitions/reservations of abandoned workspace creates (bounded batch) |
| `ats-post-expiry-sweep.json` | `*/5 * * * *` | `POST /_admin/posts/expiry-sweep` | Purge expired message drafts, close expired posts, purge abandoned unpaid posts, queue expiring-post reminders (bounded batches) |
| `ats-post-payments-reconcile.json` | `* * * * *` | `POST /_admin/posts/payments/reconcile` | Confirm posting checkouts the poster never returned to poll and apply their credits |
| `ats-post-refunds-sweep.json` | `*/10 * * * *` | `POST /_admin/posts/refunds/sweep` | Complete failed-application refunds and apply full refunds reported by the checkout |
| `ats-outbox-drain.json` | `* * * * *` | `POST /_admin/outbox/drain` | One bounded drain of notification outbox rows (email/ICS, listings, intake replies, expiry reminders) and application stage-outbox rows, with retries/backoff |

The outbox drain replaces the old frame-managed 15-second loop (and its
in-process ticker). Interview-booking emails are still sent inline immediately
when notification is configured; queued/retried messages and stage-change
events are picked up by the one-minute Trustage pass. Remaining delivery
semantics (leases, attempt ceilings, redaction, per-row retries and dedupe
keys) are unchanged.

**Auth and exposure.** `/_admin/*` is authenticated by
`httpmw.RequireAdmin`: an admin-role JWT, a valid `ADMIN_SHARED_SECRET`, or a
Trustage service token (`service_name` in `ADMIN_SERVICE_CALLERS`, `internal`
role, `/ats` audience). With none configured the routes fail closed (401).
These routes are **not** routed by the public gateway HTTPRoute; keep them
cluster-internal.

**Trustage rollout dependency.** Add `opportunities-ats.<namespace>.svc` to
Trustage's `TRUSTAGE_SERVICE_AUTH_HOSTS` and `/ats` to Trustage's OAuth2 token
audiences before the definitions run with `auth: {mode: service}`. The ATS
service token is issued for this app's own `OAUTH2_RESOURCE_AUDIENCE`; set
`ADMIN_SERVICE_CALLERS=service_trustage` (default). If service auth is not
available, set `TRUSTAGE_WORKFLOW_AUTH=admin_token` with the crawler
`ADMIN_TOKEN` and the ATS `ADMIN_SHARED_SECRET` to the same value. Re-run the
crawler migration Job after changing definitions or the admin secret so the
new workflow versions are synced.

## Workspaces

Every employer works in a **workspace**: its own tenancy partition in the Stawi CV tenant (`HIRE_WORKSPACE_TENANT_ID`), a child of the **Stawi CV Hire container** partition (`HIRE_WORKSPACE_CONTAINER_PARTITION_ID`: no parent, no members, no auto access). The ATS service account creates it with tenancy `CreatePartition`, acting in the container; service_ats's tenancy, calendar and notification grants cover the container's descendants only (service-authentication #979). Membership and roles live in the ATS registry tables `ats_workspaces`, `ats_workspace_members` and `ats_workspace_invites`, in the Stawi CV partition (`HIRE_WORKSPACE_REGISTRY_PARTITION_ID`); a workspace's own data lives in its partition.
- **Roles:** owner, recruiter and interviewer. Each maps onto a proto role binding: ROLE_OWNER, ROLE_OPERATOR and ROLE_MEMBER.
- **Calls:** every employer RPC sends `X-Workspace-Id`. `handlers.WorkspaceInterceptor` then:
  1. checks the caller's membership server-side;
  2. checks the role against the RPC's `method_permissions`;
  3. binds the request to the workspace's partition (security claims, Frame tenancy/RLS claims and context tenancy).

  Keto is not consulted: a Hire user's token is for the Stawi CV partition.
- **Self-service RPCs (no header):** `CreateWorkspace` (needs a verified email; 3 a day, 10 owned, `HIRE_WORKSPACE_DAILY_CAP` across everyone), `ListMyWorkspaces`, `AcceptInvite`, and the candidate's `ApplyToJob`, `ListMyApplications`, `ListMyInterviews`, `ListMyInterviewSlots`, `BookMyInterview`. Any other RPC without `method_permissions` is refused.
- **Invites:** a single-use 256-bit token with a 7-day expiry. Only its sha256 is stored. The link is `{PUBLIC_SITE_URL}/ats/invite?token=…`, emailed to the address under the Stawi CV partition, and works only for that address (a verified email of the person accepting, read from service-profile). Invites grant recruiter or interviewer; owners are promoted from the team list. 20 a day per workspace, 40 per inviting person; one pending invite per address. The link is removed from the outbox row once the email is delivered.
- **Message recipients.** service-notification delivers only to a profile or a profile-service contact id; it ignores a bare email or phone (`ContactLink.Detail`, logged there as "recipient contact id is empty"). An invite (to an email address) and an intake reply to a sender without a contact id (to a phone number) are sent to the address's contact. The outbox worker looks it up, or creates it, with service-profile `CreateContact` using the ATS's service account (`contact_manage`, service-authentication `20261210_02`). It creates contacts only, never profiles. If no contact can be resolved, the message is not sent and not marked sent. The worker logs `ats: message not sent: no profile or contact to send it to`, counts it in `ats.notification.recipient_unresolved` (by `kind` and `reason`: `no_resolver`, `lookup_failed`, or `no_address` when nothing names a recipient). It retries the message up to the outbox's attempt limit, except `no_address`, which is dropped. `notify.Send` refuses a message that only has an email or phone (`notify.ErrNoContact`).
- **Abandoned creates:** the Trustage-scheduled `POST /_admin/workspaces/sweep` (every 5 minutes) removes the partition of a create that never finished, then its reservation. Overlapping runs are safe (tenancy NotFound counts as removed).
- **Data from before workspaces:** rows written before workspaces (all employers shared the Stawi CV partition) are not reachable from any workspace. Before deploying, count them read-only (below); prod was reported to have none.

  ```sql
  BEGIN READ ONLY; <RLS bind, tests/lib/rls.sh>;
  SELECT 'jobs', count(*), count(*) FILTER (WHERE visibility = 'published') FROM ats_jobs WHERE partition_id = 'd7gi6lkpf2t67dlsqreg' AND deleted_at IS NULL;
  SELECT 'applications', count(*) FROM ats_applications WHERE partition_id = 'd7gi6lkpf2t67dlsqreg' AND deleted_at IS NULL;
  SELECT 'interviews', count(*) FROM ats_interviews WHERE partition_id = 'd7gi6lkpf2t67dlsqreg' AND deleted_at IS NULL;
  COMMIT;
  ```

| Env | Purpose |
|-----|---------|
| `TENANCY_SERVICE_URI` | **Required with JWT.** service-tenancy for `CreatePartition`/`RemovePartition` (`service_tenancy` `partition_manage` on the container's descendants) |
| `PROFILE_SERVICE_URI` | **Required with JWT.** service-profile, called with the **ATS service account** (`service-ats`: profile audience, `service_profile` `profile_view` and `contact_manage` on its home partition, the platform root, from service-authentication `20261210_02`, plus `profile_create` and `profile_update` from `20261227_03_service_ats_company_profiles.sql` for company profiles). A caller's app token has no profile audience and is never forwarded; the ATS reads only the caller's own profile, with no tenancy headers (profiles are homed in the platform root). The verified emails are the token's sign-in contact (`contact_id`, OTP- or provider-verified) plus contacts reported verified |
| `FILE_SERVICE_URI` | **Required with JWT.** service-files, called with the ATS service account to store company logos as PUBLIC media (`service_file` `content_upload` on its home partition; service-authentication `20261227_04_service_ats_company_logo_files.sql`; `/files` audience). |
| `FILES_PUBLIC_BASE_URL` | Public base of files media (default `https://api.stawi.org/files/v1/public/media`): a stored company logo URL is `<base>/service_file/<media_id>`. |
| `HIRE_WORKSPACE_TENANT_ID` | Tenant of the workspace partitions (prod `d7gi6lkpf2t67dlsqre0`, dev `d7gi6lkpf2t67dlsqrh0`) |
| `HIRE_WORKSPACE_CONTAINER_PARTITION_ID` | The Stawi CV Hire container (prod `dc6fbhjfukkp5dr673hg`, dev `dc6g9mbfukksmegu491g`) |
| `HIRE_WORKSPACE_REGISTRY_PARTITION_ID` | The Stawi CV partition: workspace registry (prod `d7gi6lkpf2t67dlsqreg`, dev `d7gi6lkpf2t67dlsqrhg`) |
| `HIRE_WORKSPACE_DAILY_CAP` | New workspaces a day across everyone (default 200) |
| `MESSAGE_TEMPLATE_ATS_WORKSPACE_INVITE` | Invite template (ensured by matching's setup) |
| `MESSAGE_TEMPLATE_ATS_INTERVIEW_PROPOSED` | "Pick a time" template (ensured by matching's setup) |

## Tradeflow hire import

`GET /_internal/hires?profile_id=<owner_profile_id>` returns hired candidates across the active company/personal Hire workspaces owned by that profile, with workspace name, job title, candidate `profile_id` and profile name/phone/email resolved from `service-profile` (deleted applicants are omitted). It is an internal route: not routed by the public HTTPRoute, gated by `RequireServiceCaller` (verified internal service token with `service_name` in `HIRE_SERVICE_CALLERS`, default `service_tradeflow`, and the ATS resource audience). Tradeflow's `service-tradeflow` account holds the `/ats` audience; Tradeflow exposes `GET /sync/hires` to its authenticated mobile user and uses the validated token profile id for this lookup.

## Company profile

Each company workspace has one **service-profile institution profile** (id in
`ats_workspaces.company_profile_id`) reused by every job and listing of the
workspace. It holds the name (`au_name`), logo (`au_avater_uri`), description,
website, industry, country and city. API: `GetCompanyProfile` (all workspace
roles) and `UpdateCompanyProfile` (owner, recruiter, service). The Hire
**Settings → Company profile** form edits it.

- **Provisioning.** `CreateWorkspace` creates the profile with an idempotent
  `external_ref` derived from owner + workspace name key; a profile failure
  removes the new partition and reservation. Existing workspaces get their
  name-only profile on first `GetCompanyProfile`.
- **Listing brand.** A company job's `employer_name` is its workspace name,
  never free text on the job. Listing events carry `CompanyListingV1`
  (`profile_id`, logo, description, website, industry, country, city); the
  catalog stores them as `attributes.company_profile_id`, `logo_url`,
  `company_profile`, `company_website`, `company_industry`,
  `company_country`, `company_city`. The public job page renders an
  "About <company>" block and puts logo, description and website in
  `hiringOrganization` JSON-LD.
- **Updates.** `UpdateCompanyProfile` updates service-profile, renames the
  workspace and its jobs' `employer_name` when the name changed, and bumps
  every open published job's listing revision so the catalog refreshes.
- **Logo uploads.** `UploadCompanyLogo` accepts PNG/JPEG/WebP bytes up to
  512 KiB (16×16 to 4096×4096, ≤ 4 MP), stores them as PUBLIC media through
  service-files and saves the durable public URL. A logo URL pasted into
  `UpdateCompanyProfile` is fetched by the backend with an SSRF-safe client
  (http/https, public IPs/ports 80/443 only, redirects re-checked, 15 s
  timeout, 512 KiB limit), validated and uploaded the same way; URLs already
  under our files public base are not re-fetched. Env: `FILE_SERVICE_URI`
  (service-files) and `FILES_PUBLIC_BASE_URL` (default
  `https://api.stawi.org/files/v1/public/media`).
- **Permissions.** service-ats calls service-profile with its own service
  account and needs `service_profile` `profile_view` + `contact_manage`
  (`20261210_02`) and `profile_create` + `profile_update`
  (service-authentication `20261227_03_service_ats_company_profiles.sql`).
  For logo media it needs the `/files` audience and `service_file`
  `content_upload` on its home partition (`20261227_04_service_ats_company_logo_files.sql`).
  New ATS permissions: `ats_company_view` (every role) and
  `ats_company_manage` (owner, recruiter, service); the permissions Job
  re-registers them.

## Employer path

1. **Publish.** `PublishJob` marks the job published and writes, in the same transaction, an outbox row holding the job's full listing state at a new `listing_revision`. The drain publishes it (`EmployerListingV1`). The worker applies it with `jobqueue.Store.ApplyEmployerListing`:
   - The row is in `opportunities` with `canonical_id` = job id, source `stawi-hire`, and attributes `employer_verified`, `apply_channel: stawi_hire` and `ats_job_id`.
   - Only a newer revision is applied, so redelivery and reordering are harmless.
   - A moderator's hide survives a republish.
2. **Unlist or close.** `UnpublishJob`, `CloseJob`, or an `UpdateJob` that closes or drafts a published job records an unlisted state. The listing is hidden (reason `employer unlisted` or `employer closed the job`) and leaves public search.
3. **Apply.** The candidate calls `ApplyToJob(job_id = listing id, consent: true)` with their own Stawi CV token. This is self-service, with no `service_ats` role. The application is written in the employer's partition, idempotently: one active application per profile and job. The limit is 20 applications per candidate per hour. `ListMyApplications` lists the caller's applications across every employer.
4. **Suggested candidates.** `ListTalent` and `AddTalent` call matching, which returns only profiles opted in through `PUT /me/employer-discovery`. `AddTalent` re-checks the consent.
5. **Mail.** Candidate mail is the interview invite and the application received, rejected and hired updates. All of it goes through the outbox under the Stawi CV partition (`NOTIFICATION_SENDER_*`).
6. **Calendar.** Calls to service_calendar carry the employer's tenancy (`X-Tenant-Id` / `X-Partition-Id`), so each employer's resources and bookings stay in its workspace.

## Job posts (households and small businesses)

Design: `docs/superpowers/specs/2026-12-02-post-a-job-design.md` (revised 2026-12-03: no contact numbers; applications and Hire).

- Self-service RPCs (no workspace header, no `service_ats` role): `GetPostingConfig`, `CreatePost`, `ListMyPosts`, `GetMyPost`, `UpdateMyPost`, `CloseMyPost`, `RenewMyPost`, `BuyPostPack`, `GetPostPayment`, `ClaimPostDraft`. Posting is open to Stawi CV tokens (registry partition) with a verified email or phone, the same rule as creating any workspace.
- **Personal workspace.** The first post creates the poster's personal Hire workspace (`ats_workspaces.kind = 'personal'`, name "My job posts", one per owner). It gets its own tenancy partition under the Hire container, exactly as a company workspace does (`CreatePartition`, owner role, no hand-written tuples). Each post is an ATS job (`origin = 'post'`) plus an `ats_posts` row in that partition. Personal workspaces have their own site-wide daily cap (`POSTS_GLOBAL_DAILY_CAP`), separate from companies' `HIRE_WORKSPACE_DAILY_CAP`.
- **No contact details.** A post collects no phone or contact method. Its job type, title, description, town and business name may not contain phone numbers, emails or links.
- **Applications.** Seekers apply on the job's page through `ApplyToJob`, as for Hire jobs. The site's onboarding gate applies. A post takes applications only while it is live in the catalog, not while held for review and not once a moderator removed it. The ATS asks matching (`GET /_internal/listings/live`, the same service-caller allowlist as talent) and fails closed: without `MATCHING_SERVICE_URI`, posts take no applications. The poster gets a "new applicant" message (`MESSAGE_TEMPLATE_ATS_APPLICANT_NEW`: email, or SMS/WhatsApp for a phone-only account, by their profile contact) with a link to `/ats/pipeline/?job=<id>&workspace=<id>`.
- **In Hire.** The poster is the owner of the personal workspace. They shortlist, reject, hire and schedule interviews (service_calendar) in Stawi CV Hire like any employer, and see only their own workspace. A post's content and listing are changed only through the post RPCs. Hire's `UpdateJob`, `CloseJob`, `PublishJob` and `UnpublishJob` refuse a post (FAILED_PRECONDITION), and `CreateJob` is refused in a personal workspace.
- **Limits.** `POSTS_PER_POSTER_DAILY` (3), `POSTS_OPEN_MAX` (10), `POSTS_GLOBAL_DAILY_CAP` (500), and 10 edits per post per day. Renewing an expired post counts against the running limit. Posting is **off by default**; set `POSTS_ENABLED=true` in the deploy. While it is off, `GetPostingConfig.enabled=false` and the UI hides every entry point.
- **Catalog.** Every change goes to the catalog as an `EmployerListingV1` with a `post` object, from the workspace's partition. The catalog holds a first post (`held: new poster review`) or a post whose text looks like a scam (`held: suspected scam (fee|mlm|phone_only)`). Moderators approve with **Unhide** and reject with **Hide** on the admin Jobs page.
- **Expiry.** The Trustage-scheduled `POST /_admin/posts/expiry-sweep` (every 5 minutes; `definitions/trustage/ats-post-expiry-sweep.json`) closes posts past `expires_at` across all personal workspaces (listing reason `expired`), purges expired message drafts and abandoned unpaid posts, and messages each poster whose post ends within 48 hours (`MESSAGE_TEMPLATE_POST_EXPIRING`, by profile; once per end time) with `/post-job/?extend=<id>`. Days can be added to a running post at any time, to one awaiting payment, or up to 60 days after expiry.

### Paid posts (owner decision 2026-12-03)

- **Prices** are `ui/data/plans.json` → `posting` (the pricing page and FAQ render it; `pkg/billing` parses it and charges it): a price per job for each length (14 days USD 7; a month USD 13, sold up to 3 months), and a buyer picks jobs × length and pays once: the price is jobs × periods × the one-period price, no volume discount, up to `maxPosts` jobs a payment. Product ids: `post_<days>d[_x<jobs>]`, e.g. `post_30d`, `post_90d`, `post_30d_x3`, `post_14d_x5`. The free first post stays 7 days and 7 days is not sold; earlier purchases (`post_7d`, packs) are still granted and refunded by their id. Change a price by editing that file (one PR; `pkg/billing` tests check it).
- **Free post.** A poster's first post is free for `freePostDays` (7): once per person, enforced in `ats_post_free_claims` (unique SHA-256 of `profile:`, each verified `email:`/`phone:` and the sign-in `contact:`). Any other post, length or extension is paid.
- **Flow.** `CreatePost` puts a post up at once when it is the free post or an unused credit (`ats_post_credits`) of that length pays for it. Otherwise the post is stored `closed_reason = 'unpaid'` (off the board) with `pending_prompt_id`, and the response carries the hosted checkout (`pay.stawi.org`, same gateway and payment methods as the seeker products). `RenewMyPost` buys days (credit at once, else checkout), `BuyPostPack` buys jobs × length alone (one checkout; one credit per job, each good for the whole length). A message post that needs paying also gets the checkout link on WhatsApp/SMS (`MESSAGE_TEMPLATE_POST_INTAKE_PAY`).
- **Payment.** The checkout ledger is `pkg/billing`'s `candidate_checkouts` table in the ATS database (`candidate_id` = poster profile id). `GetPostPayment` (the return page) and the Trustage-scheduled `POST /_admin/posts/payments/reconcile` (every minute; `definitions/trustage/ats-post-payments-reconcile.json`) poll the checkout; `pkg/billing`'s Activator claims the activation and the ATS grants the credits and spends one on the waiting post: up from payment for its days, or days added to a running post's end. A failed payment leaves the post waiting (pay again with `RenewMyPost`); a failed checkout that settles late still grants its credit.
- **Config.** `CHECKOUT_SERVICE_URI`, `CHECKOUT_INTERNAL_TOKEN`, `CHECKOUT_PUBLIC_BASE_URL` (the same values as opportunities-matching). Unset: only the free post can be posted; paid choices answer UNAVAILABLE.
- **Limits.** Posts awaiting payment count only against `WaitingPerPoster` (3), not the daily or site-wide caps, and a post the limits would refuse is refused before any checkout opens. Posts still awaiting payment 7 days after they were made are deleted by the Trustage-scheduled post-expiry sweep (a payment that settles later still grants its credit).
- **Refunds** (refund policy, 14 days). The Trustage-scheduled `POST /_admin/posts/refunds/sweep` (every 10 minutes; `definitions/trustage/ats-post-refunds-sweep.json`) asks the checkout about paid posting checkouts of the last 30 days (`GET /internal/v1/sessions?order_ref=…&include=refunds`) and applies a **full** refund itself; a partial refund is logged for an operator once per amount (`candidate_checkouts.partial_refund_seen`). An operator can also record one: `POST /_admin/posts/refund {"payment_id":"chk_…"}` (admin-role token; `"force": true` for a paid checkout whose activation is stuck — still refused, 409, while an activation holds a live claim). Either way: the ledger row becomes `refunded` first (nothing is granted after), unused credits are withdrawn, then each spent credit is undone in the transaction of its post change: a post it put up comes down (`refunded`); days it added to a running post are taken off (the post comes down if its earlier end has passed). A post that went back up since on another payment (a later run) is left alone; only the credit is withdrawn. `refund_applied_at` is set only when every step succeeded: a refund that failed part way (`refund_applied_at IS NULL` on a `refunded` row) is completed by the next sweep, or by recording it again. Idempotent; a payment still being applied answers 409 (retry in a minute). A credit bought by the checkout a waiting post is paying with is reserved for that post: if that checkout's activation exhausts its retries, its credits stay unusable until the post is purged (a week after its latest checkout) or the payment is refunded — check `CountStuckActivations` / `activation_error` and re-run or refund it.
- **WhatsApp reminder.** A phone-only poster gets the expiry reminder as the Meta template `stawi_post_expiring` (owner checklist 8.4); it must be approved before paid posts go on.
- **Schema left for a later migration.** `ats_posts.contact_phone` and `contact_method` are now nullable and unused. `employer_listings.contact_phone` and `contact_method` (default `''`) are no longer written, and the `listing_contact_reveals` table is no longer used. Drop them in a later release once no image that writes them is running:

  ```sql
  ALTER TABLE ats_posts DROP COLUMN contact_phone, DROP COLUMN contact_method;  -- ATS database
  ALTER TABLE employer_listings DROP COLUMN contact_phone, DROP COLUMN contact_method;  -- product database
  DROP TABLE listing_contact_reveals;  -- product database
  ```

  `GET /opportunities/{slug}/contact`, its caps, `POSTS_CONTACT_REVEALS_PER_DAY`, `POSTS_CONTACT_REVEALS_PER_NETWORK_DAY` and `POSTS_REVEAL_NETWORK_SECRET` are gone; that secret is not needed.

### Job posts by WhatsApp or SMS (`POSTS_INTAKE_ENABLED`, off by default)

People send the Stawi CV number one message with labelled lines (English or Swahili):

```
KAZI: Mpishi            JOB: Cook
MJI: Nakuru             TOWN: Nakuru
MSHAHARA: 15000 kwa mwezi   PAY: 15000 a month
KUANZA: sasa            START: now
MAWASILIANO: whatsapp   CONTACT: call / whatsapp / both
MAELEZO: ...            DETAILS: ...
```

1. service-notification receives the message, through Meta's webhook (`/notification/whatsapp/receive/notification/{routeID}`) or the SMS gateway. It publishes the message to the queue of the Stawi CV **rx route** as a binary `notificationv1.Notification`.
2. The ATS subscribes to that queue (`POSTS_INTAKE_QUEUE_URL`, handler `handlers.IntakeHandler`) and parses the message (`pkg/postintake`).
3. A complete message becomes an `ats_post_drafts` row: the sender's number and a hashed token, valid 24 hours. Only someone signed in with that number can open it. It is personal to the first profile that opens it, not single-use: that profile may reopen it while it is valid. Drafts are deleted 7 days after they expire. A reply carrying `https://stawicv.com/post-job/?draft=<token>` is queued in the outbox and sent on the same channel, in the message's language. An incomplete message that used at least one label gets a how-to reply instead. The limits are 3 a day per number and 500 a day overall. A message with no label (a bare "hi") gets no reply.
4. The poster opens the link and signs in with the same phone number. `ClaimPostDraft` prefills the form; nothing is published until they submit it with `CreatePost`, which then goes through the normal review hold. The sender's number only proves who may open the draft: it is never carried into the post, and a `CONTACT`/`MAWASILIANO` line is ignored.

Limits: 5 drafts per number per day, 1000 a day site-wide. The redelivery of a message makes no second draft. The reply templates (`MESSAGE_TEMPLATE_POST_INTAKE_LINK`, `_HELP`, English and Swahili, `sms` and `whatsapp` bodies) and the paid posting templates (`MESSAGE_TEMPLATE_POST_INTAKE_PAY`, `MESSAGE_TEMPLATE_POST_EXPIRING`) are saved by the opportunities-matching setup Job (`notify.SyncCatalog`), like every other `template.opportunities.*` template; the ATS only sends them. If the names are overridden, set the same `MESSAGE_TEMPLATE_POST_*` values on matching's setup Job. Missing templates: re-run that setup Job.

**Platform change required first (service-notification).** Inbound WhatsApp and SMS integrations put the sender's number in `Source.Detail`. But `QueueIn` stores the notification through `models.NotificationFromAPI`, which keeps only the profile and contact ids, and `ToAPI` rebuilds `Source` without the detail. As service-notification is today, the message the ATS receives has no sender, and the ATS drops it with an info log. service-notification must keep the sender's contact detail on inbound notifications and publish it. Then add a contract test that runs a webhook-shaped notification through `NotificationFromAPI` and `ToAPI`. Until then, leave `POSTS_INTAKE_ENABLED=false`.

Give the rx route's queue a max-deliver or dead-letter limit. A database error is retried; a configuration fault is acknowledged and logged as an error.

`POSTS_INTAKE_PARTITION_ID` (optional) drops messages that service-notification tags with another partition.

WhatsApp replies are free-form text. Meta accepts them only within 24 hours of the poster's message, so they rely on the outbox draining promptly.

**Owner setup before turning it on:**
- A WhatsApp Business Account and Meta app with a dedicated number, Meta business verification, a permanent system-user access token, the phone number id, the app secret and a webhook verify token. These are stored on a service-notification WhatsApp route (settings service) for the Stawi CV partition, with Meta's callback pointed at that route.
- An `rx` WhatsApp route (and optionally an Africa's Talking SMS rx route on a shortcode or keyword) whose queue URI the ATS consumes (`POSTS_INTAKE_QUEUE_URL`).
- Replies are sent inside the 24-hour window the poster's own message opened, so no Meta-approved template is needed for them.

## Makefile

```bash
make run-ats          # requires DATABASE_URL; AUTH_REQUIRE_JWT=false
go test ./apps/ats/... -count=1   # testcontainers Postgres
```

## Production

1. Cloud Run **setup Job**: `argv=["setup"]` / `DO_SETUP=true`  
   - Migrates schema  
   - Registers **`service_ats`** permission namespace from proto (`frame.WithPermissionRegistration`)  
2. Runtime: Postgres only, `AUTH_REQUIRE_JWT=true`, OIDC  
   - Connect interceptors: JWT + claims + **WorkspaceInterceptor** (workspace membership and role from the ATS registry; Keto is not consulted). `ATS_ENFORCE_PERMISSIONS` is ignored.  
   - **ProjectionPublisher** (ATS board + optional product dual-write)  
   - **SQLMatchingTalent** (or empty when tables absent)  
   - **LedgerBillingEmitter** (`result_hire_{job}_{app}`)  
   - **NotificationNotifier** + **OutboxWorker** drain  
   - **Idempotency-Key** on side-effecting RPCs  
3. Deploy: SPA audience path for product API; SA name `service-ats` ↔ namespace `service_ats`  
4. Grant partition roles (OWNER/ADMIN/OPERATOR/MEMBER/VIEWER) so Keto `granted_*` tuples resolve  

### Permission map (summary)

| Permission | Roles (typical) |
|------------|-----------------|
| `ats_dashboard_view` | owner, admin, operator, member, viewer |
| `ats_job_manage` / `ats_publish` | owner, admin, operator |
| `ats_application_manage` | owner, admin, operator, member |
| `ats_hire` | owner, admin, operator |
| `ats_interview_manage` | owner, admin, operator, member |
| `ats_ai_use` | owner, admin, operator, member |

Declared in `apps/ats/proto/ats/v1/ats.proto` via `common.v1.service_permissions` + `method_permissions`.

## API (Connect)

Proto: `apps/ats/proto/ats/v1/ats.proto`  
Generated: `apps/ats/gen/ats/v1` (+ `atsv1connect`)  
Regenerate: `cd apps/ats/proto && buf generate`

Procedures (JSON Connect):

```
POST /ats.v1.AtsService/GetDashboard
POST /ats.v1.AtsService/ListJobs
POST /ats.v1.AtsService/CreateJob
…
```

SPA uses `Connect-Protocol-Version: 1` + JSON body. Agents use generated `atsv1connect.NewAtsServiceClient`.

Publish to `buf.build` when ready for Flutter/TS generated clients across products.

## Deploy

See [ats-deploy-checklist.md](ats-deploy-checklist.md) for SA, setup Job, gateway, and smoke steps.

Local Postgres + ATS containers (optional):

```bash
make infra-up
docker compose -f deploy/docker-compose.yml --profile ats run --rm ats-setup
docker compose -f deploy/docker-compose.yml --profile ats up ats
```
