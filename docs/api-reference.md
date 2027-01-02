# API reference

PostgreSQL is authoritative for opportunity search, details, crawl diagnostics,
candidate state, and application state.

Handler implementations under `apps/api/cmd` and `apps/matching` are the source
of truth for request fields and status codes. This page lists the primary
surfaces only.

## Public discovery (`apps/api`)

Gateway prefix (Cloud Run): **`/opportunities`** on `api.stawi.org` (replaces `/jobs`).
After strip_prefix, handlers are relative to the service root:

| Surface | Purpose |
|---------|---------|
| `GET /api/search` | Opportunity search (`search_tsv` GIN index; BM25 via `lakebase_text` when installed, else `ts_rank`) |
| `GET /api/opportunities/{slug}` | Opportunity detail by slug (**canonical**) |
| `GET /api/opportunities/{slug}/related` | Genuinely similar listings (embedding nearest neighbours) and the same employer's other listings; see [Related listings](#related-listings) |
| `GET /api/opportunities/top` | Top listings |
| `GET /api/opportunities/latest` | Latest listings |
| `GET /api/jobs/{slug}` | **Legacy alias** of detail (compat during cutover) |
| `GET /api/companies/{company_id}/jobs` | Open jobs one employer published through Stawi Hire. See [Embed jobs](embed-jobs.md) |
| `GET /embed/jobs.js` | Script that renders that list on an employer site |
| `GET /embed/companies/{company_id}` | The same list as an iframe |
| `GET /livez` | Liveness: no dependency checks (Frame) |
| `GET /readyz` | Readiness: database ping, cached 5 s (Frame) |
| `GET /healthz` | Frame's deprecated alias of `/readyz` |

Every opportunity returned by discovery includes a non-empty `apply_url` when
present in the serving row.

`SEARCH_BACKEND=tsvector` (default; `lakebase_text` is its old name) matches
`q` with `search_tsv @@ plainto_tsquery` on the GIN index. `q` is plain text:
`-word`, quotes, parentheses and `or` carry no query meaning, so a pasted title
such as `Solutions Architect (Pre-sales) - Kansai Region` matches that listing.
`q` is capped at 256 characters (cut at a word boundary); a `q` with no letter
or digit lists without a text match. `IT` (upper case anywhere, or any case as
the first word, so "it support" counts and "is it remote" does not) and `OR`
(upper case, operating theatre) are english stop words, so they match as whole words of the
title instead (`q=IT` alone scans the window's live rows rather than the GIN
index). Relevance order puts an exact title first, then titles containing `q`
verbatim that also match its words, then titles matching its words, then the
rest; within each, `lakebase_bm25` when the extension is present, otherwise
`ts_rank`. Only `q` feeds that title order, not `l`.
`SEARCH_BACKEND=plain` matches with ILIKE, a sequential scan of the live rows,
and is only an escape hatch. `pg_search` is retired.

### Related listings

`GET /api/opportunities/{slug}/related?limit=8&company_limit=6` (also
`/api/jobs/{slug}/related`). `limit` 1..24 (default 8) sizes `similar`;
`company_limit` 1..12 (default 6) sizes `same_company`. A listing that is not
live answers like the detail endpoint (404 hidden or unknown, 410 closed or
expired). Cached like the detail endpoint.

```json
{
  "source_slug": "senior-accountant-acme-nairobi",
  "similar": [
    {"id": "...", "slug": "...", "title": "...", "company": "...", "...": "every search-result field",
     "similarity": 0.81}
  ],
  "same_company": {
    "name": "Acme Ltd",
    "results": [ { "...": "search-result fields" } ]
  },
  "count": 1,
  "results": [ "same array as similar, for clients that predate the split" ]
}
```

- `similar`: the listing's nearest neighbours by embedding (pgvector HNSW,
  cosine), restricted to the same kind and to live listings; never the listing
  itself. Near-identical postings (same title at the same employer) collapse to
  the closest. A neighbour must reach the similarity floor
  (`RELATED_MIN_SIMILARITY`, default 0.55; 0.60 when either listing has no
  specific category) and sit in a compatible category (a nurse is never
  related to a developer). The same employer's listings are left out (an
  employer's boilerplate makes its own listings look alike) and are in
  `same_company`. Order is cosine similarity plus small boosts for the same
  category, seniority and place; `similarity` (0..1) is the raw cosine
  similarity. The list can be shorter than `limit`, or empty: fewer, not worse.
- `same_company`: the employer's other live listings (any kind), newest first,
  without the listing itself. Employers match on a normalised name (case,
  punctuation, a leading "The" and legal forms such as Ltd, Inc, LLC, PLC,
  GmbH are ignored; `opportunities.company_key`). Placeholder employers
  ("Confidential", "Our client", "Undisclosed", a recruitment agency, ...) and
  listings without an employer get `{"name": null, "results": []}`. `name` is
  the source listing's own spelling.
- A listing without an embedding (not embedded yet, or a kind that is not
  embedded) gets a text-search `similar` list without `similarity`;
  `same_company` is unaffected.
- Cost: one database statement per request (the listing, its neighbours and
  its employer's listings together).

List rows (search, feed, categories, top, latest, related) carry a plain-text
`snippet`, never the description; the detail endpoint returns the full body.
A search's match count and the facets of a kind are cached for
`AGGREGATE_CACHE_TTL` (default 60s; 0 disables).

Anonymous reads send `Cache-Control: public, max-age=…, s-maxage=…,
stale-while-revalidate=…` so Cloudflare can serve repeats; a request carrying
`Authorization` or a cookie gets `private, no-store`, and a 5xx or 429
`no-store`. The feed without `?country=` picks its local tier from
`CF-IPCountry`, so that response gets no `s-maxage` (Cloudflare ignores
`Vary`); clients that want it edge-cached pass `country` explicitly.

The company embed (`/api/companies/{company_id}/jobs`, `/embed/jobs.js`,
`/embed/companies/{company_id}`) uses the listing cache. Those three routes
alone send `Access-Control-Allow-Origin: *` without credentials, and the
iframe document alone sends `Content-Security-Policy: frame-ancestors *`.
Other routes are unchanged. Details and the snippet are in
[embed-jobs.md](embed-jobs.md).

## Public transparency (`apps/matching`)

Gateway prefix: **`/matching`** on `api.stawi.org` (matching itself serves
the bare route).

| Surface | Purpose |
|---------|---------|
| `GET /transparency` | Public. Serves only the latest stored daily transparency snapshot, or `{"published":false}` when none has been published yet. Contains aggregate counts/rates only — no candidate, application, employer, listing or mailbox identifiers, and no suppressed raw values. |

Response when published:

```json
{
  "published": true,
  "snapshot": {
    "snapshot_date": "2027-01-02",
    "generated_at": "2027-01-02T03:00:00Z",
    "window_days": 30,
    "window_start": "2026-12-03T03:00:00Z",
    "window_end": "2027-01-02T03:00:00Z",
    "suppression_threshold": 5,
    "interviews": {
      "ats_confirmed": {"value": 10, "suppressed": false},
      "two_source_verified": {"value": 6, "suppressed": false},
      "email_only": {"value": 5, "suppressed": false}
    },
    "hires": {
      "ats_confirmed": {"value": 8, "suppressed": false},
      "two_source_verified": {"value": 5, "suppressed": false},
      "email_only": {"value": 0, "suppressed": false}
    },
    "median_time_to_interview_days": {"value": 5.5, "suppressed": false},
    "refunds": {
      "rate": {"value": 0.5, "suppressed": false},
      "refunded": {"value": 5, "suppressed": false},
      "paid_checkouts": {"value": 10, "suppressed": false}
    },
    "scam_listings_removed": {"value": 7, "suppressed": false}
  }
}
```

A withheld cell is `{"suppressed":true}` with no `value`; zero is published
as `"value":0`. `ats_confirmed` includes `two_source_verified` and is withheld
if either underlying component is below the threshold. `email_only` is never
included in the verified figures. Definitions, exact source tables and
suppression rules are in [ops/transparency.md](ops/transparency.md).

Admin/Trustage endpoint (`RequireAdmin`, service auth in production):

| Surface | Purpose |
|---------|---------|
| `POST /_admin/transparency/snapshot` | Daily Trustage schedule (`definitions/trustage/transparency-snapshot.json`, `0 3 * * *` UTC). Computes the trailing-window aggregate, applies suppression, upserts today's snapshot row and returns the published snapshot. Idempotent per UTC day. |

## Candidate surface (`apps/matching`)

Requires JWT (OIDC). Gateway may strip a `/matching` prefix.

| Surface | Purpose |
|---------|---------|
| `GET /me/subscription` | Plan / paid status |
| `GET /me/opportunities` | Unified feed (matches + saved + applications) |
| `GET /me/match-feedback?ids=a,b` | The seeker's own votes on these listings (≤100 ids; `{"items":{id:{vote,reason,reason_text,updated_at}}}`) |
| `PUT /me/match-feedback/{opportunity_id}` | Record a vote: `{"vote":"good"\|"not_for_me","reason":"wrong_level"\|"wrong_field"\|"wrong_location"\|"pay"\|"already_applied"\|"other","reason_text":"≤140 chars, other only","source":"shortlist"\|"listing"}`. Last vote wins. `not_for_me` hides the listing from the shortlist and digests at once. Response carries `avoid_countries` / `avoid_changed` (location nudge, see [matching pipeline](ops/matching-pipeline.md#match-feedback)). 404 `listing_not_found`, 400 `invalid_feedback` |
| `DELETE /me/match-feedback/{opportunity_id}` | Clear the vote (undo) |
| `GET /me/location-nudge` | The location nudge in force: `{"countries":["DE"],"until":"…"}` (`[]` when none; stated countries never listed) |
| `DELETE /me/location-nudge` | Reset it: earlier wrong-location votes stop counting, the shortlist is matched again (`{"countries":[],"rematched":true}`) |
| `GET /me/hire-story-consent` | The seeker's current consent statement/version and verified hired outcomes they may share a hire story for (latest consent record per outcome). No-store. |
| `PUT /me/hire-story-consent/{application_id}` | Record explicit written consent for one verified hired outcome: `{"granted":true,"consent_version":"…","display_mode":"anonymous"\|"initials"\|"first_name","allowed_fields":["job_title"\|"employer"]}`. Same version/preferences are idempotent; a different version appends a new consent and withdraws the old one. `{"granted":false}` withdraws. 409 `consent_version_mismatch`, `not_eligible`, `consent_not_active`; 404 for another seeker's application. |
| `DELETE /me/hire-story-consent/{application_id}` | Withdraw consent for that application immediately; any published story is removed at once and the consent record keeps its withdrawal timestamp. |
| `GET /public/hire-stories` | Public (no auth), `Cache-Control: no-store`: only sealed stories whose consent record exists and is still active, with display name, allowed job title/employer, outcome and publication time. No candidate, application, consent or employer-private fields. Admin publish is `POST /_admin/hire-stories/publish` with `{"consent_id":"…"}` (requires an active consent record). |
| `POST /me/chat` | Shared placement chat (prefs + qualifications intake). Body may include `context` (`placement` \| `opportunity`) and `opportunity{…}` for listing side-chat. Always delegates to platform **chat-agent** (`CHAT_AGENT_*` required; no local fallback — 503/502 on misconfig or agent errors). |
| `GET/PUT /me/onboarding` | Onboarding draft + message transcript |
| `PUT /me/cv` | CV → files service + sync placement summary; AI sectioning queued (see below) |
| `GET /me/cv` | File-id ref + qualifications + the latest upload's sectioning state |
| `GET /me/cv/fixes` | The latest CV's priority fixes (from the cv-improved event): `present`, `pending` (the latest upload's fixes are still being worked out; fixes for an older CV are never sent), `paid`, `cv_version`, `total`, `locked_count`, `fixes[]` (`id`, `title`, `impact`, `category`, `why`, `suggestions`, `rewrite`). Without an active plan only the first fix is sent; the rest are counted in `locked_count`. 502 `tier_lookup_failed` |
| `POST /billing/checkout` | Start payment: `{"plan_id","currency"?}`. `currency` `"USD"` pays by card in USD where the caller's country offers it; empty is the local price. Answers `amount_minor`, `amount`, `currency` (what is charged). Switching currency closes the open checkout in the other one. 400 `currency_not_offered`, 409 `payment_in_progress` (the other-currency checkout is already paid) |
| `GET /billing/plans` | Plan catalog (public), priced for the caller's `CF-IPCountry`: `currency`, and per plan (and `ats_report`) `price` and `prices` (`amount_minor`, `currency`, `display`, `methods`; default first, then card in USD where offered). `methods` are the ones the pages may name: live-only methods (NG `mobile_money`) are left out, though checkout sessions ask for them. USD fields (`amount`, `usd_cents`) unchanged |
| `POST /me/tools/ats-report` | Start the CV report checkout: optional `{"currency":"USD"}` as above; answers `amount_minor`, `currency`, `display` |

### CV upload and sectioning

`PUT /me/cv` (multipart `file`; `POST /candidates/cv/upload` is the legacy
form with `cv`) extracts the text, stores the file, rebuilds the placement
summary and saves the text into the chat draft. AI sectioning runs on the
cv-extract queue, so the upload answers at once:

- **202:** `structure_status: "processing"`, `structure_job_id`, `fully_processed: false`,
  `extracted_text`, `placement_ready`, `placement_summary`, `missing`, file refs.
  No `profile_fields`: the merge has not happened yet.
- **413** `document_too_large`: the file or its decoded content is over the limits.
- **422** `text_extraction_failed` / `empty_cv`: unreadable. These do not use up an upload, but count as attempts.
- **422** `unsupported_document`: a password-protected or pre-Word 97 `.doc` (Word 97-2003 `.doc` files are read).
- **429** `rate_limited`: at most `CV_UPLOAD_RATE_LIMIT` (5) uploads per
  `CV_UPLOAD_RATE_WINDOW` (10m) per candidate. `Retry-After` header, and `retry_after_seconds` in the problem body.
- **429** `rate_limited` also when a candidate exceeds `CV_UPLOAD_ATTEMPT_LIMIT` (20) attempts per window,
  counted before parsing, unreadable files included.
- **503** `structure_unavailable` / `enqueue_failed` / `parser_busy` (no PDF parser slot within 30 s).

Errors are `application/problem+json` (`title` is the code) on `/me/cv` and
`{"error","code"}` JSON on the legacy endpoint.

`GET /me/cv` then reports the latest upload that reached the queue:

| Field | Meaning |
|-------|---------|
| `structure_status` | `processing` (queued or running) \| `done` \| `failed`; absent before any async upload |
| `structure_job_id` | the sectioning job |
| `fully_processed` | `true` once done |
| `filled_fields` | profile fields the merge filled (done) |
| `profile_fields` | the merged profile hub (done only); hydrate from these |
| `structure_error` | `structure_failed` \| `profile_missing` \| `superseded` \| `timeout` |

Clients poll `GET /me/cv` until `structure_job_id` equals the upload's job and
its status is no longer `processing`. A job whose consumer stops
heartbeating for 10 minutes, or that is never picked up within 24 hours,
becomes `failed`/`timeout`; a later successful delivery overwrites that.

## Crawl admin

| Service | Surface | Purpose |
|---------|---------|---------|
| crawler | `POST /admin/sources/{id}/crawl` | Dispatch one crawl (Trustage) |
| crawler | `GET /admin/crawl/status` | Queue depth, oldest age, pause |
| api | `/admin/*` sources, frontier, trace | Operator control plane |

Admin routes on API require an authenticated principal with the `admin` role
when JWT middleware is wired. Matching Trustage jobs use `X-Admin-Token`
(`ADMIN_SHARED_SECRET`).

## Extract contract (product-facing)

Clients should assume opportunities were produced by **structured extract**
(API, schema.org JobPosting, recipe, or spec connector) and accepted by
`pkg/crawlaccept`. There is no crawl-time AI stub path that invents listings.
