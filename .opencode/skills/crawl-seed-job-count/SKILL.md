---
name: Crawl seed job counts
description: Count how many currently listed jobs each crawling seed/source returned (for example, "how many jobs does UgandaJobsonline return?"), using the admin Sources list and the admin opportunities API or Postgres. Use when asked for per-seed or per-source job counts, seed yields, or counts to report on the admin Sources page.
---

# Crawl seed job counts

Report the number of currently listed jobs produced by each crawling seed shown on
the admin **Sources** page (`/sources`, `ui/admin/src/pages/SourceList.tsx`).

## Data model

- **Seeds** are arrays of `SeedEntry` in `seeds/**/*.json` (`source_type`, `base_url`,
  `name`, `country`, …). The crawler's setup Job inserts them into `sources`
  keyed by `(source_type, base_url)`; see `pkg/seeds/loader.go` (`LoadAndInsert`,
  `SeedEntry`). Existing rows are never overwritten.
- The admin Sources page lists rows from `GET /admin/sources` (`apps/api/cmd/sources_admin.go`,
  `handleList`), returning `{ sources, total, limit, offset }`. Each row has
  `id`, `name`, `base_url`, `type`, `status`, `country`.
- **Currently listed jobs** are rows in `opportunities` with
  `hidden = false AND status = 'active'`, linked by `opportunities.source_id = sources.id`
  (multi-source credits also live in `opportunity_sources`). The admin jobs list
  `GET /admin/opportunities?source_id=<id>&hidden=false&limit=1` returns the
  count in `total` (`apps/api/cmd/jobs_admin.go`, `handleList`).

## Workflow

1. **Prefer the admin API** when `ADMIN_API_URL` and an admin OIDC Bearer JWT
   `ADMIN_TOKEN` are available. Run:

   ```sh
   node .opencode/skills/crawl-seed-job-count/scripts/seed-job-counts.mjs
   ```

   It paginates `GET /admin/sources`, then calls
   `GET /admin/opportunities?source_id=<id>&hidden=false&limit=1` once per source
   and prints a table sorted by job count: `Seed | Base URL | Status | Jobs`.
   Use `--name <substring>` to narrow to one seed (e.g. `--name UgandaJobsonline`),
   and `--json` for machine-readable output.

   The Bearer token must carry the `admin` role (`requireAdmin` in
   `apps/api/cmd/admin_gate.go`). Never print or store the token.

2. **Use direct Postgres** when `DATABASE_URL` is available instead of an admin
   token. Run the query in `references/queries.sql` — it joins `sources` to
   `opportunities` and gives exact active, non-hidden counts per seed, including
   zero-job seeds.

3. **If a named seed is not in `sources`**, search `seeds/**/*.json` for its
   `name` or `base_url` first, then join to `sources` by `(source_type, base_url)`.
   Report that it has no active source row (0 listed jobs) rather than omitting it.

4. **Report results** as a compact table of `Seed · Listed jobs`, sorted descending,
   plus the total across seeds. Call out zero-job and `paused` seeds when relevant.
   State clearly that the count is *currently listed* (`hidden = false`,
   `status = 'active'`) jobs, not lifetime crawl totals. Do not change any files
   unless the user asks.

## Example answer shape

```text
Seed                         Listed jobs
UgandaJobsonline             12
The New Vision JOBMart       8
...
Total                        437
```
