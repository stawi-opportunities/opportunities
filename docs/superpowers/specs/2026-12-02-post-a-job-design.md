# Free "post a job" for households and small businesses — Design

**Date:** 2026-12-02
**Status:** Approved by the owner (feature, 2026-12-02); design decided autonomously while the owner is away (decisions recorded below)
**Audience:** households and small businesses in East Africa hiring house helps, cooks, watchmen, salonists, masons, farm workers, shop attendants
**Code:** `apps/ats` (authoring), `pkg/jobqueue` + `apps/worker` (catalog, moderation hold, fan-out), `apps/api` (contact reveal, poster status, approval), `ui/app` (post form, my posts, contact reveal), `ui/admin` (review queue)

---

## Revision 2026-12-03 (owner decision; supersedes §4.1–4.5 where they differ)

> "We don't need to reveal any phone numbers or contacts for jobs on our
> platform. We just notify the employer and they can use our ATS to set up
> meetings and shortlist their most preferred candidates."

- **No contact details.** A post collects no phone or contact method. The
  contact reveal (`GET /opportunities/{slug}/contact`, `listing_contact_reveals`,
  its caps, purge loop and `POSTS_REVEAL_NETWORK_SECRET`) is removed. Public
  text is still checked for phone numbers, emails and links.
- **Verified account.** Posting requires a verified email *or* phone, the same
  rule as creating any Hire workspace. The phone-only rule existed to protect
  the published number; with no number published, the workspace rule is
  enough for traceability. Moderation and limits are unchanged.
- **Personal workspace.** The first post creates the poster's personal Stawi CV
  Hire workspace (`kind = personal`). It has its own tenancy partition and the
  poster as owner, created exactly as a company workspace is. Posts are jobs
  there, so applicants, shortlisting, interviews (service_calendar) and the Hire
  screens work unchanged. Authorization is the existing workspace membership
  and role; no hand-written Keto tuples. Hire refuses to edit, close or publish
  a post (it is managed on the Post a job page), and refuses `CreateJob` in a
  personal workspace.
- **Applications.** Seekers apply through the existing `ApplyToJob` (the
  listing's apply link is the job page's `#apply`), only while the post is
  live in the catalog (asked of matching, which reads the catalog; fails
  closed), so a post held for review or removed takes none. The poster gets a "new
  applicant" message: a new template, sent by email or by SMS/WhatsApp to
  their profile contact through the existing notify path, linking to the
  applicants in Hire.
- **Intake.** A draft is still bound to the sender's number (only they can
  open it), but no number is carried into the post.
- **Schema.** Unused contact columns stay; ATS ones are made nullable. They
  are dropped in a later migration (docs/ops/ats-runbook.md).

## 1. Why

Most hiring in the target market never reaches a job board: a household asks
neighbours for a house help, a salon owner tapes a note to the door. Seekers
who match those jobs (often without a CV) are already on Stawi CV. A free,
two-minute way to post such a job, safe for both sides, grows supply where the
crawl cannot reach and is the reason a CV-less seeker keeps coming back.

## 2. Goals, non-goals, anti-goals

**Goals**

1. A poster signed in with their phone (OTP) posts a job in under two minutes on
   a 360 px phone: job type (shared occupation list), town, pay (optional, with
   period), short description, contact (call and/or WhatsApp), start date. No
   company name required.
2. Every post reuses the existing Stawi CV Hire listing path (ATS job → outbox →
   `EmployerListingV1` → catalog), so posts appear in search and fan out to
   matching seekers exactly like any listing.
3. Safety: per-poster rate limits; the scam hold (`crawlaccept.HoldReason`) on
   every post; first-time posters held until a moderator approves in the
   existing admin UI; trusted posters auto-publish.
4. Phone numbers are never on the public page: a signed-in seeker reveals the
   number, rate-limited and logged.
5. Listings expire (14/21/30 days, default 21); the poster can close or renew.
6. WhatsApp/SMS intake designed; the parts that need no third-party credentials
   are built behind a feature flag.

**Non-goals (v1)**

- Applications/pipeline for posts (the poster is not an ATS user; seekers call or
  WhatsApp). Posts are refused by `ApplyToJob`.
- Payments, featured posts, poster profiles/pages.
- A Swahili UI (the form is copy-catalog driven and Swahili-ready; occupation
  names already show both languages).

**Anti-goals** (would make it a failure even if it works)

- Scrapable phone numbers (in HTML, JSON-LD, the public API or sitemaps).
- A scam ad reaching seekers before a human looked at it.
- A second listing pipeline beside the ATS/catalog one.
- A company/HR-shaped form that a household cannot fill in.

## 3. Approaches considered

| Approach | Trade-off | Verdict |
|---|---|---|
| **A. Posts in the ATS, moderation in the catalog** — the poster's job is an ATS job (origin `post`) in the Stawi CV registry partition; the listing carries post fields; the catalog holds it hidden (`held: …`), and the existing admin hide/unhide is reject/approve | Reuses the ATS outbox/listing publisher, the catalog's hidden/hidden_reason moderation, the admin gate (Keto `service_opportunities#crawl_operate`) and the admin Jobs page unchanged | **Chosen** |
| B. Posts in the ATS, moderation in the ATS (new admin RPCs) | ATS has no Keto authorizer (workspace roles only) and the admin SPA talks to `apps/api`; would need a second moderator authorization path and a second review UI | Rejected |
| C. Auto-create a Hire workspace (tenancy partition) per poster | Full reuse of workspace roles, but one tenancy partition per household, the 200/day workspace cap, and a company name required | Rejected |
| D. A new "classifieds" table/service in `apps/api` | Parallel listing path; explicitly not wanted | Rejected |

## 4. Design

### 4.1 Data and ownership

- A post is an ATS `Job` with `origin = 'post'` plus a 1:1 `ats_posts` row
  (`job_id` unique): poster profile id, occupation, town, country, pay
  (min/max/currency/period), start date, contact phone (E.164) and method
  (`call`, `whatsapp`, `both`), optional business name, `expires_at`, content
  hold reason.
- Rows live in the **workspace registry partition** (the Stawi CV partition, where
  every Stawi CV user's token already points). No new partition, no tenancy call.
  Self-service RPCs act only on rows whose `poster_profile_id` is the caller —
  the same pattern as `ApplyToJob`/`ListMyApplications`. No hand-written Keto
  tuples; no role is granted to posters.
- The contact number must be one of the caller's **verified phones** (the phone
  they signed in with, via the existing `VerifiedContacts` read of their own
  profile). A poster cannot publish somebody else's number; a phone sign-in is
  the only way to post. *(Decision: protects third parties from harassment and
  makes scam posters traceable; email-only users are told to sign in with their
  phone.)*

### 4.2 API (ATS Connect, self-service — no `method_permissions`)

`GetPostingConfig` (feature probe + limits) · `CreatePost` · `ListMyPosts` ·
`GetMyPost` · `UpdateMyPost` · `CloseMyPost` · `RenewMyPost`.

- Posting is enabled only when the registry partition is configured and the
  caller's token is in it; otherwise `GetPostingConfig.enabled=false` and writes
  are `FAILED_PRECONDITION`. The UI hides "Post a job" until `GetPostingConfig`
  answers `enabled=true` (Cloudflare Pages ships the UI before the backend).
- Limits (config, defaults): 3 new posts per poster per 24 h, 10 open posts per
  poster, 500 new posts per day site-wide; checked under one advisory lock.
- Validation: description 20–1000 characters, title ≤ 80, plain text; **no URLs,
  emails or phone numbers in any public field** (job type, title,
  description, town, business name; digits of any script and any separators)
  — contact goes in the contact field, the public text must not leak numbers; pay min ≤ max, period in
  hour/day/week/month/job, currency defaulted from the country; start date
  today … +90 days; duration 14/21/30 (default 21).
- `CreatePost` writes job + post + listing outbox row in one transaction
  (`published` at once; moderation happens in the catalog).
- `RenewMyPost`: when the post is open with ≤ 7 days left, or expired within the
  last 60 days → `expires_at = now + duration`, reopened if expired.
- An ATS background loop closes posts past `expires_at` (listing reason
  `expired`).
- `ApplyToJob` refuses posts (`GetListed` filters `origin = 'workspace'`).

### 4.3 Listing event

`EmployerListingV1` gains an optional `post` object (poster profile id,
occupation, country, city, pay, employment type, start date, expires_at,
contact phone + method, content hold reason, content hash). The description sent
to the catalog appends the occupation's other names from `pkg/roles`
(e.g. "House help · Mfanyakazi wa nyumbani") so search and embeddings match the
Swahili and English names. The phone travels only on the internal queue.

### 4.4 Catalog: moderation hold, trust, contact, fan-out

- `employer_listings` gains private columns: `poster_profile_id`,
  `contact_phone`, `contact_method`, `content_hash`, `approved_at`,
  `embed_pending`.
- Post listings are written with `country`, `city`, `deadline = expires_at`,
  salary columns + `attributes.salary_period`, `employment_type`, a category
  from `opportunity.ClassifyCategory`, and attributes `apply_channel:
  "stawi_post"`, `employer_verified: false`. No phone in any public column.
- Visibility decision (computed under the existing per-job advisory lock):
  1. a moderator's hide (any reason not `held:` / employer) always stays;
  2. a content hold (`fee`, `mlm`, `phone_only`) on a new post or a content
     change → hidden `held: suspected scam (<reason>)`;
  3. a new post from a poster who is not trusted → hidden `held: new poster
     review`;
  4. a post held by the scam check stays held until a moderator releases it,
     even when the poster edits the text;
  5. otherwise visible (edits of an approved post stay visible unless 2 holds).
- **Trusted poster** = at least `POSTS_TRUSTED_AFTER_APPROVALS` (default 1)
  approved posts and no post a moderator removed. `0` disables auto-publish
  (every post held).
- **Approve** = the existing admin *Unhide* on the listing: it now also stamps
  `employer_listings.approved_at` and marks the listing for embedding.
  **Reject** = the existing admin *Hide* with a reason. Both already audited.
- **Fan-out**: the worker embeds an employer listing only when it is visible.
  Listings that become visible later (approval) are picked up by a worker sweep
  of `embed_pending` rows (every 30 s), so an approved post reaches matching
  seekers (CV-less seekers included) through the normal embed → fan-out path.
  This also fixes the existing gap where a moderator-hidden Hire job was
  embedded and fanned out on republish.
- Expired/closed posts are hidden (`employer listing expired` /
  `employer closed the job`) like Hire jobs.

### 4.5 Contact reveal and poster status (`apps/api`, signed-in users)

- `GET /opportunities/{slug}/contact` (candidate JWT): the number and method
  only when the post is visible and active; 30 distinct listings per seeker per
  24 h per account and 300 per network (IPv4 address / IPv6 /64, hashed)
  (`listing_contact_reveals`, logged); 404 otherwise. Response is
  `Cache-Control: no-store`.
- `GET /posts/status?ids=…` (candidate JWT): for the caller's own posts — slug,
  state (`in_review`, `live`, `removed`, `closed`, `expired`, `pending` when the
  catalog has not applied it yet), and how many seekers revealed the number.

### 4.6 Structured data

JSON-LD `JobPosting` is emitted only when Google's required properties exist.
`hiringOrganization` is the optional business name; a household post without one
gets **no JSON-LD** (the existing `buildJobPosting` already returns null without
a company). `validThrough` = `expires_at`; `baseSalary` when pay has a period.

### 4.7 UI

- `ui/app` island `/post-job/`: one screen, mobile-first (360 px), big tap
  targets: occupation grid (shared with onboarding, English + Swahili names),
  town, pay + period (optional), description, contact method + phone (the
  verified phone, prefilled), start date (Now / pick a date), duration. Sign-in
  gate (phone OTP via the existing auth runtime). After submit: "In review" (or
  "Live") with share link. `/post-job/mine/`-equivalent list section: status,
  expiry, Close / Renew / Edit.
- Job page for `apply_channel = stawi_post`: "Show phone number" (sign-in
  required) calls the reveal endpoint; tel: and wa.me links; never rendered
  server-side.
- Entry points hidden until `GetPostingConfig` answers `enabled`.
- `ui/admin` Jobs page: a "Posts to review" filter (`source_id=stawi-hire`,
  hidden, `held:` reason) using the existing hide/unhide actions.

### 4.8 WhatsApp / SMS intake (design; partial build)

Inbound messages come through **service-notification** (it already terminates
Meta's WhatsApp webhook and Africa's Talking SMS and publishes inbound messages
to an rx route's queue). Flow: poster sends a structured message
(`KAZI: …`, `MJI: …`, `MSHAHARA: …`, `SIMU: call|whatsapp`, `MAELEZO: …`, or the
English keys) → ATS intake consumer parses it into a **draft** keyed to the
sender's number → replies with a one-time link `/post-job/?draft=<token>` → the
poster signs in with that same phone, reviews the prefilled form and submits
(normal `CreatePost`). Built now, behind `POSTS_INTAKE_ENABLED=false`: the
parser, drafts (`ats_post_drafts`, 24 h, hashed token), `ClaimPostDraft` RPC,
message templates (EN/SW), and the inbound handler on a configurable queue.
Owner setup needed: see §8.

*As built:* the consumer subscribes to the rx route's queue (the platform's
inbound path) rather than exposing a second Meta webhook: service-notification
already terminates and verifies Meta's webhook (`X-Hub-Signature-256`) and the
SMS gateway's. **Before enabling**, service-notification must keep the
sender's number on inbound notifications (today `NotificationFromAPI`/`ToAPI`
drop `Source.Detail`); see docs/ops/ats-runbook.md. Parser: `pkg/postintake`. Replies go through the ATS outbox to
the sender's number on the channel the message came in on.

## 5. Constraints

- Cloudflare Pages deploys `main` at once: every UI entry point degrades until
  the backend answers.
- Schema through gorm models / AutoMigrate only.
- Frame v3 everywhere; setup/runtime split unchanged (no new setup steps beyond
  AutoMigrate of new models).

## 6. Testing

- ATS: unit (validation, phone normalisation, limits, renew windows), integration
  with testcontainers Postgres (create/list/update/close/renew, limits under
  concurrency, expiry sweep, listing outbox payload, ApplyToJob refuses posts).
- Catalog: integration (hold decisions table, trust, approval stamp, embed
  pending sweep, contact reveal limits, status).
- API: handler tests for reveal/status auth and limits.
- UI: vitest for form logic; Playwright at 360 px: sign in → post → in review;
  reveal on a post page; feature hidden when the probe fails.

## 7. Decisions made without the owner (please review)

1. Moderation lives in the catalog; approve/reject are the existing admin
   unhide/hide (Approach A).
2. Only a phone-verified poster can post, and the contact number must be that
   verified phone.
3. Trusted after 1 approved post and no removals (`POSTS_TRUSTED_AFTER_APPROVALS`);
   content holds always apply.
4. Default listing life 21 days; choices 14/21/30; renew in the last 7 days or
   up to 60 days after expiry.
5. Posts take no in-site applications; seekers call/WhatsApp.
6. Reveal limit 30 listings per seeker per day.
7. No phone numbers/URLs allowed in the description (rejected with a clear
   message, not silently stripped).

## 8. Owner actions (external)

- Web flow: deploy, then set `POSTS_ENABLED=true` on the ATS (off by default).
  `HIRE_WORKSPACE_REGISTRY_PARTITION_ID` is already required by the ATS.
- WhatsApp intake: a WhatsApp Business Account + Meta app, a dedicated phone
  number, Meta business verification, a permanent system-user access token,
  phone number id, app secret, webhook verify token — stored on a
  service-notification WhatsApp route (settings service) with an `rx` route whose
  queue the ATS consumes; approved Meta message templates for the reply.
- SMS intake: an Africa's Talking shortcode/keyword or long number with an rx
  route.
