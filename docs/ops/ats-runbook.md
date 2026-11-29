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
| `ATS_OUTBOX_POLL_SECONDS` | Outbox drain interval (default 15) |
| `CALENDAR_SERVICE_URI` | **Required** — `service_calendar` base URL (only scheduling plane) |
| `CALENDAR_SERVICE_DIRECT` | `true` for local HTTP without OAuth mesh |

There is **no** SeedDemo RPC or auto-seed. Create jobs and candidates through the real API.

## Workspaces

Every employer works in a **workspace**: a parentless tenancy partition of the Stawi CV tenant (`HIRE_WORKSPACE_TENANT_ID`). The ATS service account creates it with tenancy `CreatePartition`. Membership and roles live in the ATS tables `ats_workspaces`, `ats_workspace_members` and `ats_workspace_invites`.
- **Roles:** owner, recruiter and interviewer. Each maps onto a proto role binding: ROLE_OWNER, ROLE_OPERATOR and ROLE_MEMBER.
- **Calls:** every employer RPC sends `X-Workspace-Id`. `handlers.WorkspaceInterceptor` then:
  1. checks the caller's membership server-side;
  2. checks the role against the RPC's `method_permissions`;
  3. binds the request to the workspace's partition (security claims, Frame tenancy/RLS claims and context tenancy).

  Keto is not consulted: a Hire user's token is for the Stawi CV partition.
- **Self-service RPCs (no header):** `CreateWorkspace` (limits: 3 a day, 10 owned), `ListMyWorkspaces` and `AcceptInvite`.
- **Invites:** a single-use 256-bit token with a 7-day expiry. Only its sha256 is stored. The link is `{PUBLIC_SITE_URL}/ats/invite?token=…`, emailed to the address under the Stawi CV partition.
- **Setup:** adopts pre-workspace rows in `HIRE_LEGACY_PARTITION_ID` into a "Legacy workspace". The earliest job creator becomes owner; other job creators become recruiters.

| Env | Purpose |
|-----|---------|
| `TENANCY_SERVICE_URI` | **Required with JWT.** service-tenancy for `CreatePartition` (needs `service_tenancy` `partition_manage`/`partition_view` for `service_ats`) |
| `HIRE_WORKSPACE_TENANT_ID` | Tenant of the workspace partitions (prod `d7gi6lkpf2t67dlsqre0`) |
| `HIRE_LEGACY_PARTITION_ID` | Shared pre-workspace partition to adopt (prod `d7gi6lkpf2t67dlsqreg`); empty skips |
| `MESSAGE_TEMPLATE_ATS_WORKSPACE_INVITE` | Invite template (ensured by matching's setup) |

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
   - Connect interceptors: JWT + claims + **FunctionAccess** (`ATS_ENFORCE_PERMISSIONS` default on)  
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
