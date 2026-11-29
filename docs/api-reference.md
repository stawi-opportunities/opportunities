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
| `GET /livez` | Liveness: no dependency checks (Frame) |
| `GET /readyz` | Readiness: database ping, cached 5 s (Frame) |
| `GET /healthz` | Frame's deprecated alias of `/readyz` |

Every opportunity returned by discovery includes a non-empty `apply_url` when
present in the serving row.

`SEARCH_BACKEND=tsvector` (default; `lakebase_text` is its old name) matches
`q` with `search_tsv @@ websearch_to_tsquery` on the GIN index. Ranking uses
`lakebase_bm25` when the extension is present; otherwise `ts_rank`.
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

## Candidate surface (`apps/matching`)

Requires JWT (OIDC). Gateway may strip a `/matching` prefix.

| Surface | Purpose |
|---------|---------|
| `GET /me/subscription` | Plan / paid status |
| `GET /me/opportunities` | Unified feed (matches + saved + applications) |
| `POST /me/chat` | Shared placement chat (prefs + qualifications intake). Body may include `context` (`placement` \| `opportunity`) and `opportunity{…}` for listing side-chat. Always delegates to platform **chat-agent** (`CHAT_AGENT_*` required; no local fallback — 503/502 on misconfig or agent errors). |
| `GET/PUT /me/onboarding` | Onboarding draft + message transcript |
| `PUT /me/cv` | CV → files service + sync placement summary |
| `GET /me/cv` | File-id ref + qualifications from placement summary |
| `POST /billing/checkout` | Start payment |
| `GET /billing/plans` | Plan catalog (public) |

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
