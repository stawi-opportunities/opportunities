# Data storage map

How data is stored, why each shape exists, and whether it is fit for production.

## Principles

| Kind of data | Store as | Why |
|--------------|----------|-----|
| Current truth (mutable) | Ordinary PostgreSQL table | Updates, leases, soft hide |
| Time-ordered audit / telemetry | Plain PostgreSQL table (append-only, trigger-guarded) | Simple, portable; revisit pg_partman if volume warrants |
| Large opaque blobs | Cloudflare R2 | Cheap, content-addressable or keyed |
| Hot path control (debounce, 24h counters) | Valkey (optional) | Low latency, TTL |
| Control / wake-up signals | NATS JetStream | Not source of truth for work |
| Config as data | Seeds / YAML → PG or R2 | No redeploy for coverage |

---

## System diagram

```text
                    ┌─────────────────────────────────────────┐
                    │  Disk seeds + YAML  │  R2 definitions   │
                    └──────────┬──────────┴─────────┬─────────┘
                               │ boot / admin        │ loader
                               ▼                     ▼
┌──────────────────────────────────────────────────────────────────┐
│                        PostgreSQL + pgvector                       │
│                                                                  │
│  CRAWL          sources, source_recipes, crawl_runs, crawl_jobs  │
│                 url_frontier, host_state                         │
│  INGEST         job_ingest_queue ──► job_ingest_events (AO)      │
│  SERVE          opportunity_identities, opportunity_dedupe_keys, │
│                 opportunities,                                   │
│                 opportunity_sources, companies, flags            │
│  CANDIDATE      candidate_profiles, preferences, match_rules     │
│  MATCH          candidate_match_indexes (HNSW), candidate_matches│
│                 candidate_match_events (AO), match_run_events    │
│                 engagement_events (AO), saved_jobs               │
│  APPLY          applications, notes, attachments, reminders      │
│                 application_events (AO), idempotency_keys        │
│  EMAIL         email_application_signals, email_mailbox_watches  │
│  BILLING        candidate_checkouts (+ profile subscription cols)│
└──────────────────────────────────────────────────────────────────┘
         ▲ claim/lease              │ search / KNN
         │                          ▼
   apps/worker                 apps/api, apps/matching
         ▲
   NATS wake-ups (crawl.requests, url.enqueued, …)
```

---

## 1. Crawl & control plane

| Store | Type | Role | Robustness | Efficiency |
|-------|------|------|------------|------------|
| **`sources`** | OLTP | Registry: type, URL, status, health, recipe JSON, frontier flag | Strong unique `(type, base_url)`; status gates schedules | Hot row; recipe dual-stored with `source_recipes` (TX-synced) |
| **`source_recipes`** | OLTP | Recipe version history | Partial unique one `active` per source | Append history; only active used on hot path |
| **`crawl_runs`** | OLTP | Resumable cursor + lease | Partial unique one active run/source | Single-flight prevents pile-up |
| **`crawl_jobs`** | OLTP ledger | Execution ledger | Idempotency `(key, scheduled_at)`; succeeded/failed rows deleted after 90d (crawl retention sweep) | Time-keyed audit |
| **`url_frontier`** | OLTP queue | Detail URLs under politeness | UK `canonical_url_hash`; SKIP LOCKED | Per-host fairness via `host_state` |
| **`host_state`** | OLTP | Per-host rate window | PK host | Tiny |

**Verdict:** Solid. Queue + lease + append-only history is the right split.

**Retention:** the crawler's in-process sweep (`RETENTION_INTERVAL`, default 1h; `pkg/repository/retention.go`) deletes in batches: `crawl_jobs` succeeded/failed and `crawl_runs` completed/failed after 90d, `url_frontier` done/failed after 90d (a URL re-discovered after that is fetched again), `catalog_commands` done/superseded after 30d (dead commands are kept: they drive the worker's backlog alert). Active, paused, pending and parked rows are never deleted. Scans are bounded by the time-ordered xid primary keys (`id < xid(cutoff)`), so no extra index is needed; the first sweep runs 1–10 min after start, then hourly.

**Watch:** `crawl_signals` MV is still not refreshed by anything (`refresh_crawl_signals` exists; no schedule calls it).

---

## 2. Ingest pipeline

| Store | Type | Role | Robustness | Efficiency |
|-------|------|------|------------|------------|
| **`job_ingest_queue`** | Mutable queue | Durable work after extract | UK `idempotency_key` + `variant_id`; claim + lease indexes; crawl retention sweep deletes processed after 30d, dead/rejected after 90d | Pending has **no TTL** (correct for durability); capacity gates stop crawl |
| **`job_ingest_events`** | Append-only | Append-only audit | Append-only trigger (`ingest_events_guard`): no UPDATE/TRUNCATE; DELETE only for rows >90d inside the retention sweep (`SET LOCAL stawi.retention_sweep='on'`) | Sweep bounded by xid `event_id` |

**Idempotency:** `crawlJobID:hardKey` or `frontier:urlID:hardKey` — safe redelivery.

**Verdict:** Most robust durable handoff pattern in the stack. Prefer this over putting job payloads only on NATS.

---

## 3. Canonical opportunities (serving)

| Store | Type | Role | Robustness | Efficiency |
|-------|------|------|------------|------------|
| **`opportunity_identities`** | OLTP | `hard_key` (one board posting) → `canonical_id` | PK hard_key; index canonical (several boards' postings share one) | O(1) merge |
| **`opportunity_dedupe_keys`** | OLTP | Cross-source key (kind, employer, title, place, country) → owning `canonical_id` | PK dedupe_key; `hard_key` of the registering posting (retired when its listing changes) | First sighting on a second board joins a live canonical |
| **`opportunities`** | OLTP + vector | Serving row | Apply URL CHECK; partial facet indexes; **HNSW on embedding** (gorm model) | HNSW required for KNN scale |
| **`opportunity_sources`** | OLTP | Lineage / multi-source | PK `(canonical, source, external)`; active flag | Full-crawl recon hides stale |
| **`companies`** | OLTP | Issuer rollup | UK slug | Lightweight |
| **`opportunity_flags`** | OLTP | User reports | UK (slug, reporter) | Low volume |

**Identity:** `BuildHardKey(company, title, location, postingID)` with postingID preferring board external_id + apply-URL identity.

**Verdict:** Correct “current state + lineage” model.  
**Growth:** No hard delete of hidden jobs — intentional soft retention; listings are hidden by reconciliation and the worker's hourly retention expiry sweep (`docs/ops/crawl-pipeline.md`, "Taking closed listings down"). At multi-million rows, plan archival of long-hidden opportunities.

---

## 4. Candidates

| Store | Type | Role | Robustness | Efficiency |
|-------|------|------|------------|------------|
| **`candidate_profiles`** | OLTP | Profile, plan, CV pointers, report cache | Soft-delete BaseModel | Wide row — acceptable for 1:1 profile |
| **R2 archive** | Blob | Raw CV bytes | Content-hash keys | Good; keep hashes on profile for change detection |
| **`candidate_applications`** | OLTP | **Legacy** still AutoMigrated | Dual with `applications` | **Debt — stop writing; drop after cutover** |
| **`email_mailbox_watches`** | OLTP queue | Per-connection event cursor + lease for the email-insight worker | UK (candidate, connection); lease prevents replica overlap; cursor advances only after success | One small row per connected mailbox |
| **`email_application_signals`** | OLTP | Derived application updates with confidence/excerpt/provenance (no bodies/tokens) | UK (candidate, connection, mailbox message) makes redelivery idempotent | Small rows; mailbox Service owns full content |

**Verdict:** Profile + R2 pointer is right. Retire legacy `candidate_applications` when safe.

---

## 5. Matching

| Store | Type | Role | Robustness | Efficiency |
|-------|------|------|------------|------------|
| **`candidate_match_indexes`** | OLTP + **HNSW** | Fan-out vectors + caps | HNSW WHERE enabled | Correct ANN for fan-out |
| **`candidate_matches`** | OLTP | Current pairs | UK pair; score/status indexes | Score-monotonic upsert protects terminals |
| **`candidate_preferences` / `match_rules`** | OLTP | Prefs / rules JSON | PK candidate | Small |
| **`candidate_match_events`** | Append-only | Ledger | Trigger-guarded; no automatic retention | Daily cap counts directly from the table — good |
| **`match_run_events`** | Append-only | Run telemetry | Trigger-guarded; no automatic retention | Ops only |
| **`engagement_events`** | Append-only | Beacons | Trigger-guarded; no automatic retention | Good |
| **`candidate_saved_jobs`** | OLTP | Stars | Composite PK | Fine |
| **`candidate_match_feedback`** | OLTP | Good / not-for-me votes (last wins) | Composite PK; **forced RLS** per candidate ([matching pipeline](matching-pipeline.md#match-feedback)); `reason_text` cleared after 12 months (hourly sweep) | Small; `updated_at` index for metrics/export windows |

**Valkey debounce** (`matching:debounce:{id}`): multi-pod; SETNX preferred over Exists+Set when tightening races.

**Verdict:** Strong. Index vs events split is textbook.

---

## 6. Applications

| Store | Type | Role | Robustness | Efficiency |
|-------|------|------|------------|------------|
| **`applications`** | OLTP | Tracker state machine | UK pair | Correct |
| **notes / reminders / attachments** | OLTP | Subresources | Soft-delete notes/attachments | Fine |
| **`application_events`** | Append-only | Audit | Trigger-guarded; **no retention** (legal/audit) | OK if intentional |
| **`idempotency_keys`** | OLTP | HTTP replay | TTL columns; need purge job scheduled | Schedule Purge if not already |
| **R2 attachments** | Blob | Files | Prefixed keys; soft-delete may orphan blobs | Add lifecycle or GC |

**Verdict:** Good CRM shape. GC for R2 soft-deletes is the main gap.

---

## 7. Billing

| Store | Type | Role |
|-------|------|------|
| **`candidate_checkouts`** | OLTP | Prompt ledger + status |
| **`candidate_profiles`** fields | OLTP | `subscription`, `plan_id`, `subscription_id` |

External payment/billing services are SoT for rails; local row is product entitlement cache. Reconciler Trustage job closes webhook gaps.

**Verdict:** Appropriate for delegated payments.

---

## 8. Non-Postgres

| System | What | SoT? | Notes |
|--------|------|------|-------|
| **R2** | CVs, attachments, definition YAML | Blobs + config | Definitions cached in-process |
| **NATS** | Crawl control, CV queues, notify envelopes | **No** for job rows | Postgres queues are SoT for ingest/frontier |
| **Valkey** | Debounce, view/apply counters | No | View totals keys lack TTL → unbounded slug cardinality |
| **Trustage** | Cron definitions | External | JSON under `definitions/trustage/` |
| **OpenObserve / OTel** | Analytics / metrics | External | |

---

## 9. Efficiency scorecard

| Layer | Score | Comment |
|-------|-------|---------|
| Ingest queue + worker TX | **Excellent** | Lease, SKIP LOCKED, idempotent, single TX merge |
| Append-only event tables | **Good** | Append-only guards; no automatic retention — revisit pg_partman if volume warrants |
| Identity merge | **Good** | hard_key per board posting; apply-URL identity reduces collisions; cross-source dedupe key joins the same listing from other boards |
| Opportunity serving indexes | **Good** | Facet partials + HNSW for embeddings |
| Candidate match index | **Excellent** | HNSW + caps denormalized |
| Recipe dual-write | **OK** | TX-protected; document as intentional |
| Unbounded serving growth | **Acceptable** | Monitor; plan archive for long-hidden |
| Legacy dual applications tables | **Poor** | Remove when unused |
| Valkey total counters | **OK at small scale** | Prefer TTLd or PG aggregates later |
| Attachment blob GC | **Gap** | Soft-delete orphans |

---

## 10. Schema ownership and capability SQL

The gorm models own the schema: tables, columns (including the pgvector and generated `search_tsv` columns), indexes (including HNSW and partial indexes) and CHECK constraints. A fresh database sets itself up from them through AutoMigrate; `tests/schema` pins the result. The capability SQL in `apps/*/migrations/0001` holds only what gorm cannot express:

1. **`opportunities` HNSW** on non-null embeddings (active rows) — required for efficient reverse KNN / search. Declared on the model.  
2. **Append-only guards on event ledgers** — no UPDATE/DELETE/TRUNCATE. Automatic retention was dropped with TimescaleDB. The crawl ledger `job_ingest_events` is pruned after 90d by the crawler's retention sweep through its own guard (`ingest_events_guard`, crawl capability SQL); matching's ledgers keep the strict shared `append_only_guard` and still need a janitor or pg_partman when volume warrants.

The capability SQL is idempotent (`CREATE OR REPLACE`, `IF NOT EXISTS`).

---

## 11. Recommended next storage work (priority)

| P | Item | Why |
|---|------|-----|
| P1 | Confirm `refresh_crawl_signals` on a schedule | Adaptive freshness / admin health |
| P1 | Drop or stop migrating `candidate_applications` | Dual schema risk |
| P2 | R2 lifecycle for soft-deleted application attachments | Cost + privacy |
| P2 | Valkey: TTL or migrate view totals to PG aggregates | Unbounded keys |
| P2 | Archive/hide-delete path for opportunities not seen in N months | Disk |
| P3 | Debounce SETNX | Multi-pod races |

---

## 12. Mental model

1. **Control** — sources + Trustage + NATS wake-ups  
2. **Work** — `crawl_runs` / `job_ingest_queue` / `url_frontier` (leased, durable)  
3. **Truth** — `opportunities` + lineage + identities  
4. **People** — `candidate_profiles` + R2 CVs  
5. **Relevance** — vector indexes + `candidate_matches` + event logs  
6. **CRM** — `applications` + attachment blobs  
7. **Money** — checkouts + profile subscription fields  

Each level uses the right durability class. The main efficiency wins left are **ANN on jobs** (done in migration), **event-table retention** (janitor or pg_partman when volume warrants), and **janitors** for legacy tables / blobs / counters.

---

## Candidate erasure scope

Deleting a job seeker's data (account erasure) must cover every row keyed
by their match key (platform profile id) or candidate id:

| Store | Key | How |
|-------|-----|-----|
| `candidate_profiles` | `id` / `profile_id` | Delete the row (CV file in the files service and contacts in ProfileService go with it) |
| `candidate_match_indexes`, `candidate_preferences`, `match_rules`, `candidate_placement_profiles` | `candidate_id` | Delete |
| `candidate_matches`, `match_notification_receipts`, `match_alert_outbox` | `candidate_id` | Delete |
| `candidate_saved_jobs` | `candidate_id` | Delete |
| **`candidate_match_feedback`** | `candidate_id` | `matching.FeedbackStore.EraseCandidate` — it binds the candidate (forced RLS: the read-only service scope cannot delete, and an unbound DELETE removes nothing) |
| `applications`, `application_events` | `candidate_id` | Delete the applications; the append-only audit is kept only as long as the legal hold requires |
| `candidate_match_events`, `engagement_events` | `candidate_id` | Append-only ledgers: no automatic retention today; erasure needs a guarded delete like the crawl retention sweep's |

**Feedback retention.** A vote and its reason are kept while the account
exists (they drive the shortlist, the location nudge and the eval set). The
seeker's own words (`reason_text`, "Other", ≤140 chars) are cleared 12
months after the vote last changed (`matching.ReasonTextRetention`, by the
hourly `POST /_admin/matches/feedback/sweep`); the eval export never reads
them.
