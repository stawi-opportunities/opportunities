import { createAuthRuntime, type AuthRuntime } from "@stawi/auth-runtime";
import { adminAPIBase, getConfig } from "@/utils/config";
import { guardAdminRuntime } from "@/api/access-denied";

// Module-level singleton — same pattern as ui/app/src/auth/runtime.ts.
// One auth runtime across the SPA so React components and any
// non-React helpers share token + role state.
let instance: AuthRuntime | null = null;

export const opportunitiesAdminAuthScopes = [
  "openid",
  "profile",
  "offline_access",
] as const;

export function authRuntime(): AuthRuntime {
  if (instance) return instance;
  const cfg = getConfig();
  const rt = createAuthRuntime({
    clientId: cfg.oidcClientID,
    installationId: cfg.oidcInstallationID,
    idpBaseUrl: cfg.oidcIssuer,
    // Every call this SPA makes is an /admin/* call on the opportunities api,
    // which the gateway serves at <apiURL>/admin/* (/opportunities/admin/* →
    // the api's /admin/*). The bare api.stawi.org root does not route there.
    apiBaseUrl: adminAPIBase(cfg),
    redirectUri: cfg.oidcRedirectURI,
    // The one post-logout URI registered on the client is the site root.
    logoutRedirectUri: `${window.location.origin}/`,
    scopes: [...opportunitiesAdminAuthScopes],
    skipFedCM: true,
  });
  // A 403 from any admin call switches the console to the no-access page.
  instance = guardAdminRuntime(rt);
  return instance;
}

export async function getRoles(): Promise<string[]> {
  return authRuntime().getRoles();
}

export async function fetchAdminJSON<T = unknown>(path: string): Promise<T> {
  return authRuntime().fetch<T>(path);
}

// =====================================================================
// Response shapes — mirror the JSON returned by apps/api/cmd/*_admin.go.
// =====================================================================

export type SourceTraceResponse = {
  source: {
    id: string;
    type: string;
    base_url: string;
    country: string;
    status: string;
    health_score: number;
    next_crawl_at: string | null;
    last_seen_at: string | null;
  };
  summary: {
    window: string;
    crawl_jobs: number;
    crawl_jobs_failed: number;
    variants_emitted: number;
    variants_published: number;
    variants_rejected: number;
    rejection_reasons: Record<string, number>;
    data_source?: string;
  };
  recent_crawls: Array<{
    crawl_job_id: string;
    scheduled_at: string;
    started_at: string | null;
    finished_at: string | null;
    duration_ms: number;
    status: string;
    jobs_found: number;
    jobs_stored: number;
    error_code?: string;
  }>;
};

// VariantTimelineResponse mirrors pkg/repository.VariantTimeline JSON
// shape served by GET /admin/trace/variants/{id}.
export type VariantTimelineResponse = {
  variant_id: string;
  external_id?: string;
  hard_key?: string;
  source: { id: string; type: string };
  crawl_job?: {
    crawl_job_id: string;
    scheduled_at: string;
    started_at?: string;
    finished_at?: string;
    duration_ms: number;
    status: string;
    jobs_found: number;
    jobs_stored: number;
    error_code?: string;
  };
  stages: Array<{
    stage: string;
    at: string;
    duration_ms?: number;
    canonical_id?: string;
  }>;
  current_stage: string;
  opportunity_slug?: string;
  last_error?: string;
};

export type OpportunityTraceResponse = {
  slug: string;
  variant_count: number;
  variants: Array<{
    variant_id: string;
    source: { id: string; type: string };
    ingested_at: string;
    joined_at: string;
  }>;
};

export type SeedDigestResponse = {
  source_id: string;
  date: string;
  data_source: "postgres";
  crawl_jobs?: number;
  variants_emitted: number;
  variants_rejected: number;
  variants_published: number;
  rejection_reasons: Record<string, number>;
};

/**
 * Crawl engines only. Boards are data: source row + recipe.
 */
export const SOURCE_TYPES = [
  "api",
  "schema_org",
  "sitemap",
  "generic_html",
  "workday",
  "smartrecruiters_api",
  "oracle_orc",
  "pdf_adverts",
] as const;

/** Bundled stock recipes (definitions/stock-recipes) for common public APIs. */
export const STOCK_RECIPES = [
  "remoteok",
  "arbeitnow",
  "jobicy",
  "themuse",
  "himalayas",
] as const;

export type SourceType = (typeof SOURCE_TYPES)[number];

export const SOURCE_STATUSES = [
  "pending",
  "verifying",
  "verified",
  "rejected",
  "active",
  "degraded",
  "paused",
  "blocked",
  "disabled",
] as const;

/** Why automatic discovery proposed a source (domain.DiscoveryEvidence). */
export type DiscoveryEvidence = {
  method: string;
  platform?: string;
  tenant?: string;
  found_via?: string;
  sampled_jobs: number;
  african_jobs: number;
  countries?: Record<string, number>;
  sample_titles?: string[];
  sample_urls?: string[];
  discovered_at: string;
};

/** Operator review of a discovered source: "" when no discovery made it. */
export type DiscoveryReview = "" | "pending" | "accepted" | "dismissed";

export type SourceListItem = {
  id: string;
  discovered_by?: string;
  discovery_review?: DiscoveryReview;
  discovery_evidence?: DiscoveryEvidence;
  type: string;
  name?: string;
  base_url?: string;
  status: string;
  country: string;
  language?: string;
  health_score: number;
  kinds?: string[];
  listing_path?: string;
  crawl_interval_sec?: number;
  needs_tuning?: boolean;
  frontier_enabled?: boolean;
  auto_approve?: boolean;
  extraction_recipe?: string;
  // Adaptive recrawl (Plan D3). Score is 0.0–1.0, 1.0 = crawl at
  // min_interval. next_crawl_at is the scheduler's derived target.
  score?: number;
  next_crawl_at?: string;
  min_interval_minutes?: number;
  max_interval_minutes?: number;
  verification_report?: VerificationReport;
  rejection_reason?: string;
};

export type VerificationReport = {
  started_at?: string;
  completed_at?: string;
  url_valid?: boolean;
  blocklist_clean?: boolean;
  kinds_known?: boolean;
  reachable?: boolean;
  reachable_status?: number;
  /** The site is not on the crawl opt-out list. */
  opt_out_clear?: boolean;
  sample_extracted?: boolean;
  sample_verify_pass?: boolean;
  sample_reasons?: string[];
  sample_title?: string;
  overall_pass?: boolean;
  errors?: string[];
};

/** Full source row from GET /admin/sources/{id}. */
export type AdminSource = SourceListItem & {
  priority?: number;
  config?: string;
  extraction_prompt_extension?: string;
  required_attributes_by_kind?: Record<string, string[]>;
  last_seen_at?: string;
  approved_at?: string;
  approved_by?: string;
  last_stopped_at?: string;
  last_stopped_by?: string;
};

// Response shape for POST /admin/sources/{id}/rescore. The handler
// recomputes the freshness score from the latest crawl_signals view
// and persists the derived next_crawl_at.
export type RescoreResponse = {
  ok: boolean;
  id: string;
  score: number;
  next_crawl_at: string;
};

// Response wrapper for GET /admin/sources — the handler returns
// {sources, total, limit, offset}.
export type SourceListResponse = {
  sources: SourceListItem[];
  total: number;
  limit: number;
  offset: number;
};

// =====================================================================
// Fetch wrappers — one per endpoint.
// =====================================================================

export const getSourceTrace = (id: string, since: string = "24h") =>
  fetchAdminJSON<SourceTraceResponse>(
    `/admin/trace/sources/${encodeURIComponent(id)}?since=${encodeURIComponent(since)}`,
  );

export const getVariantTrace = (id: string) =>
  fetchAdminJSON<VariantTimelineResponse>(
    `/admin/trace/variants/${encodeURIComponent(id)}`,
  );

export const getOpportunityTrace = (slug: string) =>
  fetchAdminJSON<OpportunityTraceResponse>(
    `/admin/trace/opportunities/${encodeURIComponent(slug)}`,
  );

export const getSeedDigest = (id: string, date: string) =>
  fetchAdminJSON<SeedDigestResponse>(
    `/admin/trace/seeds/${encodeURIComponent(id)}/digest?date=${encodeURIComponent(date)}`,
  );

export type ListSourcesParams = {
  limit?: number;
  offset?: number;
  status?: string;
  type?: string;
  country?: string;
  kind?: string;
  /** Discovery review state; "pending" lists discovered sources awaiting review. */
  review?: DiscoveryReview;
  /** Discovery method; a trailing ":" matches a prefix ("ats:"). */
  discoveredBy?: string;
};

export const listSources = async (
  params: ListSourcesParams | number = 100,
  offset: number = 0,
): Promise<SourceListResponse> => {
  // Back-compat: listSources(limit, offset)
  const p: ListSourcesParams =
    typeof params === "number"
      ? { limit: params, offset }
      : { limit: 100, offset: 0, ...params };
  const qs = new URLSearchParams();
  qs.set("limit", String(p.limit ?? 100));
  qs.set("offset", String(p.offset ?? 0));
  if (p.status) qs.set("status", p.status);
  if (p.type) qs.set("type", p.type);
  if (p.country) qs.set("country", p.country);
  if (p.kind) qs.set("kind", p.kind);
  if (p.review) qs.set("review", p.review);
  if (p.discoveredBy) qs.set("discovered_by", p.discoveredBy);
  return fetchAdminJSON<SourceListResponse>(`/admin/sources?${qs.toString()}`);
};

export const listDiscoveredSources = (
  limit = 100,
): Promise<{ sources: AdminSource[]; count: number }> =>
  fetchAdminJSON(`/admin/sources/discovered?limit=${limit}`);

export const getSource = (id: string): Promise<AdminSource> =>
  fetchAdminJSON<AdminSource>(`/admin/sources/${encodeURIComponent(id)}`);

export type CreateSourceRequest = {
  type: string;
  base_url: string;
  name?: string;
  country?: string;
  language?: string;
  kinds?: string[];
  crawl_interval_sec?: number;
  listing_path?: string;
  auto_approve?: boolean;
  priority?: number;
  /** Stock recipe name (definitions/stock-recipes/{name}.json). */
  recipe?: string;
};

export const createSource = (body: CreateSourceRequest): Promise<AdminSource> =>
  authRuntime().fetch<AdminSource>(`/admin/sources`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(body),
  });

export type UpdateSourceRequest = {
  name?: string;
  country?: string;
  language?: string;
  priority?: number;
  crawl_interval_sec?: number;
  kinds?: string[];
  listing_path?: string;
  auto_approve?: boolean;
  extraction_prompt_extension?: string;
  frontier_enabled?: boolean;
};

export const updateSource = (
  id: string,
  body: UpdateSourceRequest,
  reason?: string,
): Promise<AdminSource> =>
  adminSend<AdminSource>(`/admin/sources/${encodeURIComponent(id)}`, "PUT", body, { reason });

export const deleteSource = (
  id: string,
  hard = false,
): Promise<{ ok: boolean; id: string; hard: boolean }> =>
  authRuntime().fetch(
    `/admin/sources/${encodeURIComponent(id)}${hard ? "?hard=true" : ""}`,
    { method: "DELETE" },
  );

// rescoreSource force-recomputes a source's freshness score +
// next_crawl_at from the latest crawl_signals view.
export const rescoreSource = (id: string): Promise<RescoreResponse> =>
  authRuntime().fetch<RescoreResponse>(
    `/admin/sources/${encodeURIComponent(id)}/rescore`,
    { method: "POST" },
  );

export type SourceActionResponse = {
  ok: boolean;
  id?: string;
  status?: string;
  dispatched?: number;
  reason?: string;
  source_id?: string;
};

export const crawlSource = (id: string): Promise<SourceActionResponse> =>
  authRuntime().fetch<SourceActionResponse>(
    `/admin/sources/${encodeURIComponent(id)}/crawl`,
    { method: "POST" },
  );

export const pauseSource = (id: string): Promise<SourceActionResponse> =>
  authRuntime().fetch<SourceActionResponse>(
    `/admin/sources/${encodeURIComponent(id)}/pause`,
    { method: "POST" },
  );

export const resumeSource = (id: string): Promise<SourceActionResponse> =>
  authRuntime().fetch<SourceActionResponse>(
    `/admin/sources/${encodeURIComponent(id)}/resume`,
    { method: "POST" },
  );

export const stopSource = (id: string): Promise<SourceActionResponse> =>
  authRuntime().fetch<SourceActionResponse>(
    `/admin/sources/${encodeURIComponent(id)}/stop`,
    { method: "POST" },
  );

export const startSource = (id: string): Promise<SourceActionResponse> =>
  authRuntime().fetch<SourceActionResponse>(
    `/admin/sources/${encodeURIComponent(id)}/start`,
    { method: "POST" },
  );

export const verifySource = (id: string): Promise<VerificationReport> =>
  authRuntime().fetch<VerificationReport>(
    `/admin/sources/${encodeURIComponent(id)}/verify`,
    { method: "POST" },
  );

export const approveSource = (id: string): Promise<SourceActionResponse> =>
  authRuntime().fetch<SourceActionResponse>(
    `/admin/sources/${encodeURIComponent(id)}/approve`,
    { method: "POST" },
  );

export const rejectSource = (
  id: string,
  reason?: string,
): Promise<SourceActionResponse> =>
  authRuntime().fetch<SourceActionResponse>(
    `/admin/sources/${encodeURIComponent(id)}/reject`,
    {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ reason: reason || "rejected via admin" }),
    },
  );

// ── Recipes ─────────────────────────────────────────────────────────

export type ActiveRecipeResponse = {
  source_id: string;
  has_recipe: boolean;
  recipe: Record<string, unknown> | null;
  listing_path?: string;
  needs_tuning?: boolean;
};

export type RecipeHistoryRow = {
  id: string;
  version: number;
  status: string;
  pass_rate: number;
  model: string;
  validation_report?: unknown;
  recipe: unknown;
  created_at: string;
};

export type RecipeTestReport = {
  source_id: string;
  mode?: string;
  acquisition?: string;
  threshold?: number;
  structural?: string;
  verified?: boolean;
  pass_rate?: number;
  gate?: string;
  page?: {
    http_status?: number;
    item_count?: number;
    more_pages?: boolean;
    verify_passed?: number;
    error?: string;
    items?: Array<{
      title?: string;
      issuing_entity?: string;
      apply_url?: string;
      kind?: string;
      verify_ok?: boolean;
      missing?: string[];
      hard_key?: string;
    }>;
  };
  validation?: {
    samples: number;
    passed: number;
    pass_rate: number;
    per_sample?: Array<{
      url: string;
      ok: boolean;
      missing?: string[];
      error?: string;
    }>;
  };
  found?: number;
  accepted?: number;
  rejected?: number;
  items?: Array<Record<string, unknown>>;
  rejections?: Array<Record<string, unknown>>;
  message?: string;
};

export const getActiveRecipe = (id: string): Promise<ActiveRecipeResponse> =>
  fetchAdminJSON(`/admin/sources/${encodeURIComponent(id)}/recipe`);

export const listRecipeHistory = (
  id: string,
): Promise<{ source_id: string; versions: RecipeHistoryRow[]; count: number }> =>
  fetchAdminJSON(`/admin/sources/${encodeURIComponent(id)}/recipes`);

export const putRecipe = (
  id: string,
  recipe: unknown,
  activate = true,
): Promise<{ ok: boolean; activated: boolean; recipe?: unknown }> =>
  authRuntime().fetch(`/admin/sources/${encodeURIComponent(id)}/recipe`, {
    method: "PUT",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ recipe, activate }),
  });

export const testRecipe = (
  id: string,
  recipe?: unknown,
  samples = 3,
): Promise<RecipeTestReport> =>
  authRuntime().fetch(`/admin/sources/${encodeURIComponent(id)}/recipe/test`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(recipe ? { recipe, samples } : { samples }),
  });

export const generateRecipe = (
  id: string,
  sampleURLs?: string[],
): Promise<{ ok: boolean; queued: boolean; message?: string }> =>
  authRuntime().fetch(
    `/admin/sources/${encodeURIComponent(id)}/recipe/generate`,
    {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({
        sample_urls: sampleURLs,
        reason: "admin_manual",
      }),
    },
  );

export const rollbackRecipe = (
  id: string,
  version: number,
): Promise<{ ok: boolean; version: number; recipe?: unknown }> =>
  authRuntime().fetch(
    `/admin/sources/${encodeURIComponent(id)}/recipe/rollback`,
    {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ version }),
    },
  );

/** Dry-run extract without enqueueing (recipe if present, else connector). */
export const testSourceExtract = (id: string): Promise<RecipeTestReport> =>
  authRuntime().fetch(`/admin/sources/${encodeURIComponent(id)}/test`, {
    method: "POST",
  });

// ── Crawl runs (resumable slice state machine) ──────────────────────

export type CrawlRunRow = {
  id: string;
  source_id: string;
  status: string;
  cursor?: unknown;
  lease_expires_at?: string;
  started_at?: string;
  updated_at?: string;
  finished_at?: string;
  error_code?: string;
  error_message?: string;
  jobs_found?: number;
  jobs_stored?: number;
  jobs_rejected?: number;
};

export type CrawlRunListResponse = {
  runs: CrawlRunRow[];
  count: number;
};

export const listCrawlRuns = (
  sourceID?: string,
  limit = 50,
): Promise<CrawlRunListResponse> => {
  const params = new URLSearchParams();
  if (sourceID) params.set("source_id", sourceID);
  params.set("limit", String(limit));
  return fetchAdminJSON<CrawlRunListResponse>(
    `/admin/crawl-runs?${params.toString()}`,
  );
};

export const resetCrawlRun = (
  sourceID: string,
): Promise<{ reset: boolean; run_id?: string; reason?: string }> =>
  authRuntime().fetch(`/admin/crawl-runs/${encodeURIComponent(sourceID)}/reset`, {
    method: "POST",
  });

// ── Opportunities (admin browse + sanitize) ─────────────────────────

export type AdminOpportunity = {
  canonical_id: string;
  slug: string;
  kind: string;
  source_id?: string;
  title: string;
  description?: string;
  issuing_entity?: string;
  country?: string;
  region?: string;
  city?: string;
  remote: boolean;
  apply_url: string;
  posted_at?: string;
  deadline?: string;
  currency?: string;
  amount_min?: number;
  amount_max?: number;
  employment_type?: string;
  seniority?: string;
  geo_scope?: string;
  status: string;
  hidden: boolean;
  hidden_reason?: string;
  first_seen_at: string;
  last_seen_at: string;
  attributes?: Record<string, unknown>;
  updated_at: string;
  /** A free post by a household or small business (newer api only). */
  is_post?: boolean;
};

/** Source id of listings from Stawi Hire and free posts. */
export const STAWI_HIRE_SOURCE = "stawi-hire";

/** A free post (the api's is_post, or its attribute on an older api). */
export function isPost(o: Pick<AdminOpportunity, "is_post" | "attributes">): boolean {
  return o.is_post === true || o.attributes?.apply_channel === "stawi_post";
}

/** Hidden by the catalog's review hold (not by a moderator). */
export function isHeld(o: Pick<AdminOpportunity, "hidden" | "hidden_reason">): boolean {
  return o.hidden && (o.hidden_reason ?? "").startsWith("held:");
}

export type AdminOpportunityListResponse = {
  opportunities: AdminOpportunity[];
  total: number;
  limit: number;
  offset: number;
};

export type ListOpportunitiesParams = {
  q?: string;
  kind?: string;
  country?: string;
  source_id?: string;
  hidden?: "true" | "false" | "";
  /** Waiting for review (catalog hold); older apis ignore it. */
  held?: "true" | "";
  limit?: number;
  offset?: number;
};

export const listOpportunities = (
  params: ListOpportunitiesParams = {},
): Promise<AdminOpportunityListResponse> => {
  const qs = new URLSearchParams();
  if (params.q) qs.set("q", params.q);
  if (params.kind) qs.set("kind", params.kind);
  if (params.country) qs.set("country", params.country);
  if (params.source_id) qs.set("source_id", params.source_id);
  if (params.hidden) qs.set("hidden", params.hidden);
  if (params.held) qs.set("held", params.held);
  qs.set("limit", String(params.limit ?? 50));
  qs.set("offset", String(params.offset ?? 0));
  return fetchAdminJSON<AdminOpportunityListResponse>(
    `/admin/opportunities?${qs.toString()}`,
  );
};

export const getOpportunity = (slug: string): Promise<AdminOpportunity> =>
  fetchAdminJSON<AdminOpportunity>(
    `/admin/opportunities/${encodeURIComponent(slug)}`,
  );

export type OpportunityPatch = {
  title?: string;
  description?: string;
  issuing_entity?: string;
  apply_url?: string;
  country?: string;
  region?: string;
  city?: string;
  clear_fields?: string[];
  clear_attributes?: string[];
  set_attributes?: Record<string, unknown>;
  hide?: boolean;
  hidden_reason?: string;
};

export const patchOpportunity = (
  slug: string,
  body: OpportunityPatch,
): Promise<AdminOpportunity> =>
  authRuntime().fetch<AdminOpportunity>(
    `/admin/opportunities/${encodeURIComponent(slug)}`,
    {
      method: "PATCH",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(body),
    },
  );

export const hideOpportunity = (
  slug: string,
  reason?: string,
): Promise<{ ok: boolean; slug: string; hidden: boolean }> => {
  const q = reason ? `?reason=${encodeURIComponent(reason)}` : "";
  return authRuntime().fetch(
    `/admin/opportunities/${encodeURIComponent(slug)}${q}`,
    { method: "DELETE" },
  );
};

export const unhideOpportunity = (
  slug: string,
): Promise<{ ok: boolean; slug: string; hidden: boolean }> =>
  authRuntime().fetch(
    `/admin/opportunities/${encodeURIComponent(slug)}/unhide`,
    { method: "POST" },
  );

// ── Ops overview + rejections ───────────────────────────────────────

export type OpsOverview = {
  counts: {
    active_jobs: number;
    hidden_jobs: number;
    sources_active: number;
    sources_paused: number;
    sources_total: number;
    queue_pending: number;
    queue_processing: number;
    queue_dead: number;
    rejected_24h: number;
    published_24h: number;
    crawl_jobs_24h: number;
    crawl_failed_24h: number;
    active_runs: number;
  };
  rejection_reasons: Record<string, number>;
  recent: AdminOpportunity[];
  generated_at: string;
};

export const getOpsOverview = (): Promise<OpsOverview> =>
  fetchAdminJSON<OpsOverview>(`/admin/ops/overview`);

export type RejectionRow = {
  variant_id: string;
  source_id: string;
  occurred_at: string;
  details: Record<string, unknown> | string;
};

export type RejectionListResponse = {
  rejections: RejectionRow[];
  count: number;
};

export const listRejections = (limit = 100): Promise<RejectionListResponse> =>
  fetchAdminJSON<RejectionListResponse>(
    `/admin/variants/rejected?limit=${limit}`,
  );

// =====================================================================
// Crawl control: runtime settings, source health, dry runs, crawl limits,
// catalogue operations and the audit log (apps/api/cmd/crawl_control_admin.go,
// audit_admin.go).
// =====================================================================

/** A failed admin call, decoded from the api's {error:{code,message}} body. */
export class AdminApiError extends Error {
  constructor(
    readonly status: number,
    readonly code: string,
    message: string,
  ) {
    super(message);
    this.name = "AdminApiError";
  }
}

/**
 * parseAdminError turns the auth runtime's "API <status>: <body>" error into
 * status, code and the server's own message. The runtime keeps only the
 * first 200 characters of the body, so a long message may arrive as
 * truncated JSON; the code and message are then read with a pattern.
 */
export function parseAdminError(e: unknown): AdminApiError {
  if (e instanceof AdminApiError) return e;
  const raw = e instanceof Error ? e.message : String(e);
  const m = /^API (\d{3}): ?([\s\S]*)$/.exec(raw);
  if (!m) return new AdminApiError(0, "", raw);
  const status = Number(m[1]);
  const body = m[2] ?? "";
  try {
    const j = JSON.parse(body) as { error?: { code?: string; message?: string } | string; message?: string };
    if (j && typeof j.error === "object" && j.error) {
      return new AdminApiError(status, j.error.code ?? "", j.error.message || body);
    }
    if (typeof j.error === "string") return new AdminApiError(status, "", j.message || j.error);
  } catch {
    // truncated JSON: fall through to the pattern below
  }
  const code = /"code"\s*:\s*"([^"]*)"/.exec(body)?.[1] ?? "";
  const msg = /"message"\s*:\s*"((?:[^"\\]|\\.)*)/.exec(body)?.[1];
  const text = msg !== undefined ? msg.replace(/\\"/g, '"') + (body.endsWith("}") ? "" : "…") : body || `HTTP ${status}`;
  return new AdminApiError(status, code, text);
}

/** A failed hide/unhide (approve/reject) as a sentence for the toast. */
export function moderationErrorText(e: unknown): string {
  const err = parseAdminError(e);
  if (err.code === "employer_unlisted") {
    return "This listing expired or was closed by the poster, so it cannot be approved.";
  }
  if (err.code === "listing_changed") {
    return "Another moderator already reviewed this post. Reload to see what was decided.";
  }
  return err.message;
}

/**
 * withReason places the optional audit reason where the api reads it: a
 * DELETE carries it as `?reason=`, every other method as a top-level
 * `reason` field of the JSON body. A reason already in the body wins.
 */
export function withReason(
  path: string,
  method: string,
  body: unknown,
  reason?: string,
): { path: string; body: unknown } {
  const r = reason?.trim();
  if (!r) return { path, body };
  if (method.toUpperCase() === "DELETE") {
    const sep = path.includes("?") ? "&" : "?";
    return { path: `${path}${sep}reason=${encodeURIComponent(r)}`, body };
  }
  if (body === undefined || body === null) return { path, body: { reason: r } };
  if (typeof body === "object" && !Array.isArray(body)) {
    const b = body as Record<string, unknown>;
    return { path, body: typeof b.reason === "string" && b.reason.trim() ? b : { ...b, reason: r } };
  }
  return { path, body };
}

/** Sends a mutating admin call; the optional reason lands in the audit log. */
async function adminSend<T>(
  rawPath: string,
  method: string,
  rawBody?: unknown,
  opts: { reason?: string; timeoutMs?: number } = {},
): Promise<T> {
  const { path, body } = withReason(rawPath, method, rawBody, opts.reason);
  const headers: Record<string, string> = {};
  if (body !== undefined) headers["Content-Type"] = "application/json";
  try {
    return await authRuntime().fetch<T>(path, {
      method,
      headers,
      body: body === undefined ? undefined : JSON.stringify(body),
      timeoutMs: opts.timeoutMs,
    });
  } catch (e) {
    throw parseAdminError(e);
  }
}

async function adminGet<T>(path: string): Promise<T> {
  try {
    return await authRuntime().fetch<T>(path);
  } catch (e) {
    throw parseAdminError(e);
  }
}

// ── Runtime settings ───────────────────────────────────────────────────

export type SettingType = "enum" | "int" | "float" | "duration" | "bool";

/** Mirrors crawlsettings.Def. */
export type SettingDef = {
  key: string;
  group: string;
  label: string;
  description: string;
  type: SettingType;
  default: string;
  env: string;
  enum?: string[];
  min?: string;
  max?: string;
  consumers: string[];
  apply: "live" | "restart";
  confirm: boolean;
};

/** One component's report of the value it runs with, across its pods. */
export type EffectiveReport = {
  value: string;
  reported_at: string;
  stale: boolean;
  /** Pods of this component that reported recently. */
  instances?: number;
  /** Fresh reports from this component's pods carry different values. */
  disagree?: boolean;
  /** The distinct values its pods report. */
  values?: string[];
};

/** Mirrors crawlsettings.View: the Def plus its admin override, if any. */
export type SettingView = SettingDef & {
  override: string | null;
  version: number;
  updated_by?: string;
  updated_at?: string;
  /**
   * What each consumer last reported it runs with. For a live setting that is
   * what it resolved on its last refresh (override, its env, or the default);
   * for a restart setting it is the value the process loaded at start-up.
   */
  effective?: Record<string, EffectiveReport>;
  /**
   * When a write needs confirm=true even though the setting is not a bulk
   * switch: "below the default", "above the default" or "0 (no limit)" for a
   * breaker the server will not let be loosened silently. The server decides;
   * this is only a hint.
   */
  confirm_when?: string;
};

export type SettingsResponse = { settings: SettingView[]; refresh_interval: string };

export type SettingRow = {
  id: string;
  key: string;
  value: string;
  version: number;
  updated_by: string;
  updated_at: string;
};

export const listSettings = () => adminGet<SettingsResponse>(`/admin/settings`);

export const setSetting = (
  key: string,
  body: { value: string; expected_version: number; confirm?: boolean; reason?: string },
) => adminSend<SettingRow>(`/admin/settings/${encodeURIComponent(key)}`, "PUT", body);

export const resetSetting = (
  key: string,
  opts: { expected_version: number; confirm?: boolean; reason?: string },
) => {
  const qs = new URLSearchParams({ expected_version: String(opts.expected_version) });
  if (opts.confirm) qs.set("confirm", "true");
  if (opts.reason?.trim()) qs.set("reason", opts.reason.trim());
  return adminSend<{ ok: boolean; key: string }>(
    `/admin/settings/${encodeURIComponent(key)}?${qs.toString()}`,
    "DELETE",
  );
};

// ── Source health ──────────────────────────────────────────────────────

export type SourceHealth = {
  source_id: string;
  last_run_id?: string;
  last_run_status: string;
  last_run_at: string | null;
  last_completed_at?: string | null;
  last_error_code: string;
  last_error_message: string;
  last_truncated: string;
  last_found: number;
  last_emitted: number;
  last_rejected?: number;
  runs_7d: number;
  failed_7d: number;
  found_7d: number;
  emitted_7d: number;
  active_listings: number | null;
};

export type SourcesHealthResponse = {
  health: Record<string, SourceHealth>;
  listings_available: boolean;
};

export const getSourcesHealth = (ids: string[]) =>
  adminGet<SourcesHealthResponse>(
    `/admin/sources/health?ids=${ids.map(encodeURIComponent).join(",")}`,
  );

// ── Dry-run verify ─────────────────────────────────────────────────────

export type DryRunVerdict = "ok" | "no_listings" | "refused" | "failed";

export type DryRunReport = {
  mode: "recipe" | "connector" | string;
  verdict: DryRunVerdict;
  refused?: string;
  detail?: string;
  pages: Array<{ index: number; status?: number; items: number; error?: string }>;
  found: number;
  accepted: number;
  rejected: number;
  reject_reasons: Record<string, number>;
  completeness: Record<string, number>;
  truncated?: string;
  samples: Array<{
    kind: string;
    title: string;
    issuing_entity: string;
    country: string;
    location: string;
    remote: boolean;
    posted_at?: string;
    deadline?: string;
    apply_url: string;
    description: string;
  }>;
};

export type DryRunOptions = {
  pages: number;
  /** A JSON recipe to try instead of the active one. */
  recipe?: unknown;
  stock_recipe?: string;
};

export type DryRunNewRequest = DryRunOptions & {
  type: string;
  base_url: string;
  listing_path?: string;
  country?: string;
  language?: string;
  kinds?: string[];
};

/** One dry run can take up to the server's 100s budget. */
const DRY_RUN_TIMEOUT_MS = 115_000;

export const dryRunNewSource = (body: DryRunNewRequest) =>
  adminSend<DryRunReport>(`/admin/sources/dry-run`, "POST", body, { timeoutMs: DRY_RUN_TIMEOUT_MS });

export const dryRunSource = (id: string, body: DryRunOptions) =>
  adminSend<DryRunReport>(`/admin/sources/${encodeURIComponent(id)}/dry-run`, "POST", body, {
    timeoutMs: DRY_RUN_TIMEOUT_MS,
  });

// ── Crawl limits ───────────────────────────────────────────────────────

export type CrawlLimits = { delay_ms: number; max_pages: number };

export const setCrawlLimits = (
  id: string,
  body: { delay_ms?: number; max_pages?: number },
  reason?: string,
) =>
  adminSend<{ ok: boolean; source_id: string; crawl_limits: CrawlLimits }>(
    `/admin/sources/${encodeURIComponent(id)}/crawl-limits`,
    "PUT",
    body,
    { reason },
  );

/** Lifecycle actions that take an optional audit reason. */
export type SourceLifecycleAction = "pause" | "resume" | "stop" | "start" | "approve" | "verify" | "crawl";

export const sourceLifecycle = (id: string, action: SourceLifecycleAction, reason?: string) =>
  adminSend<SourceActionResponse | VerificationReport>(
    `/admin/sources/${encodeURIComponent(id)}/${action}`,
    "POST",
    undefined,
    { reason },
  );

export const rejectSourceWithReason = (id: string, reason: string) =>
  adminSend<SourceActionResponse>(`/admin/sources/${encodeURIComponent(id)}/reject`, "POST", {
    reason: reason.trim() || "rejected via admin",
  });

/** Soft delete only: the admin UI never offers a hard delete. */
export const softDeleteSource = (id: string, reason?: string) =>
  adminSend<{ ok: boolean; id: string; hard: boolean }>(
    `/admin/sources/${encodeURIComponent(id)}`,
    "DELETE",
    undefined,
    { reason },
  );

/** PUT the recipe with activate=false: the server validates and stores nothing. */
export const validateRecipe = (id: string, recipe: unknown) =>
  adminSend<{ ok: boolean; validated: boolean; activated: boolean; recipe?: unknown }>(
    `/admin/sources/${encodeURIComponent(id)}/recipe`,
    "PUT",
    { recipe, activate: false },
  );

export const activateRecipe = (id: string, recipe: unknown, reason?: string) =>
  adminSend<{ ok: boolean; activated: boolean; recipe?: unknown }>(
    `/admin/sources/${encodeURIComponent(id)}/recipe`,
    "PUT",
    { recipe, activate: true },
    { reason },
  );

export const rollbackRecipeTo = (id: string, version: number, reason?: string) =>
  adminSend<{ ok: boolean; version: number; recipe?: unknown }>(
    `/admin/sources/${encodeURIComponent(id)}/recipe/rollback`,
    "POST",
    { version },
    { reason },
  );

// ── Catalogue operations ───────────────────────────────────────────────

/** Mirrors jobqueue.CatalogCommandView. */
export type CatalogCommand = {
  id: string;
  kind: string;
  source_id: string;
  status: string;
  outcome: string;
  reason: string;
  run_id: string;
  jobs_emitted: number;
  force: boolean;
  attempt: number;
  last_error: string | null;
  cutoff_at: string | null;
  created_at: string;
  processed_at: string | null;
};

export const listCatalogCommands = (status = "dead", kind = "reconcile_source", limit = 100) =>
  adminGet<{ commands: CatalogCommand[] }>(
    `/admin/ops/catalog-commands?${new URLSearchParams({ status, kind, limit: String(limit) }).toString()}`,
  );

export const releaseCatalogCommand = (id: string, reason: string) =>
  adminSend<{ ok: boolean; command: CatalogCommand }>(
    `/admin/ops/catalog-commands/${encodeURIComponent(id)}/release`,
    "POST",
    { confirm: true, reason },
  );

export type ExpiryPreview = {
  mode: string;
  /** jobqueue.ExpiryPolicy: Go field names, durations in nanoseconds. */
  policy: Record<string, string | number>;
  sources: Array<{
    source_id: string;
    stale_before: string;
    active: number;
    would_expire: number;
    parked: boolean;
    skipped: boolean;
  }>;
  partial_error?: string;
};

export const getExpiryPreview = () => adminGet<ExpiryPreview>(`/admin/ops/expiry/preview`);

export const releaseExpiry = (sourceID: string, reason: string) =>
  adminSend<{ ok: boolean; result: Record<string, unknown> }>(
    `/admin/ops/expiry/${encodeURIComponent(sourceID)}/release`,
    "POST",
    { confirm: true, reason },
  );

/**
 * A source the crawl opt-out list closed to the crawler past the
 * closed-source grace (expiry.closed_grace). Its listings stay public until
 * an operator releases the park.
 */
export type ClosedPark = {
  source_id: string;
  /** Why the source is closed, e.g. opted_out. */
  waiting_state: string;
  waiting_since: string;
  active: number;
  would_hide: number;
  parked_at: string;
};

export const listClosedParks = () => adminGet<{ parks: ClosedPark[] }>(`/admin/ops/expiry/closed`);

/** jobqueue.SourceExpiry, encoded in snake_case by the api. */
export type ClosedReleaseResult = {
  expired?: number;
  stale_before?: string;
  [k: string]: unknown;
};

export const releaseClosedSource = (sourceID: string, reason: string) =>
  adminSend<{ ok: boolean; result: ClosedReleaseResult }>(
    `/admin/ops/expiry/closed/${encodeURIComponent(sourceID)}/release`,
    "POST",
    { confirm: true, reason },
  );

/** How many listings a closed-source release hid. */
export const closedReleaseHidden = (r: ClosedReleaseResult | undefined): number => Number(r?.expired ?? 0);

const CLOSED_RELEASE_REFUSALS: Record<string, string> = {
  release_busy: "An expiry sweep is running on this source; nothing was released. Retry in a minute.",
  release_too_large: "This source has more than 10000 stale listings; nothing was released. Contact engineering.",
  park_stale: "The source's latest crawl is no longer closed; nothing was released.",
  not_parked: "This source was already released or is not parked.",
};

const CLOSED_RELEASE_FALLBACKS: Record<string, string> = {
  worker_policy_unknown: "The worker has not reported its expiry settings recently; nothing was released. Check that the worker is running.",
  worker_policy_disagrees: "Worker pods report different expiry settings; nothing was released. Retry once the rollout settles.",
  audit_unavailable: "The audit record could not be written, so nothing was released. Retry.",
};

/**
 * closedReleaseMessage explains a failed closed-source release. The four
 * release refusals have fixed wording; the worker-policy and audit refusals
 * keep the server's own message, which names the cause.
 */
export function closedReleaseMessage(e: unknown): string {
  const err = parseAdminError(e);
  const refusal = CLOSED_RELEASE_REFUSALS[err.code];
  if (refusal) return refusal;
  // parseAdminError falls back to the raw body (or "HTTP <status>") when the
  // envelope carries no message; neither is worth showing.
  const m = err.message.trim();
  const server = m && m !== `HTTP ${err.status}` && !m.startsWith("{") ? m : "";
  return server || CLOSED_RELEASE_FALLBACKS[err.code] || "The release failed; nothing was released.";
}

export type HowToApplyBacklog = {
  backlog: { pending: number; stale: number; legacy: number };
  total: number;
  given_up: number;
};

export const getHowToApply = () => adminGet<HowToApplyBacklog>(`/admin/ops/how-to-apply`);

export const retryGivenUp = (limit: number, reason: string) =>
  adminSend<{ ok: boolean; requeued: number }>(`/admin/ops/how-to-apply/retry-given-up`, "POST", {
    limit,
    confirm: true,
    reason,
  });

export type RefanoutMode = "refanout" | "retire" | "unretire";

export type RefanoutParams = {
  mode: RefanoutMode;
  kind?: string;
  limit?: number;
  posted_since?: string;
  seen_since?: string;
  after_id?: string;
};

/** Mirrors matching's refanOutResponse. */
export type RefanoutResponse = {
  ok: boolean;
  dry_run: boolean;
  scanned: number;
  published: number;
  next_after_id: string;
  done: boolean;
  cancelled?: boolean;
  error?: string;
  retire?: boolean;
  evaluated?: number;
  retired?: number;
  would_retire?: number;
  skipped?: number;
  cap_hit?: boolean;
  truncated?: boolean;
  time_budget_hit?: boolean;
  unretire?: boolean;
  unretired?: number;
  would_unretire?: number;
  parked_overflow?: number;
  would_park_overflow?: number;
};

/** The query string for one re-fan call (dry run or confirmed apply). */
export function refanoutQuery(p: RefanoutParams, dryRun: boolean): string {
  const qs = new URLSearchParams();
  if (p.kind?.trim()) qs.set("kind", p.kind.trim());
  if (p.limit && p.limit > 0) qs.set("limit", String(p.limit));
  if (p.posted_since?.trim()) qs.set("posted_since", p.posted_since.trim());
  if (p.seen_since?.trim()) qs.set("seen_since", p.seen_since.trim());
  if (p.after_id?.trim()) qs.set("after_id", p.after_id.trim());
  if (p.mode === "retire") qs.set("retire", "true");
  if (p.mode === "unretire") qs.set("unretire", "true");
  if (dryRun) qs.set("dry_run", "true");
  else qs.set("confirm", "true");
  return qs.toString();
}

export const refanout = (p: RefanoutParams, dryRun: boolean) =>
  adminSend<RefanoutResponse>(`/admin/ops/refanout?${refanoutQuery(p, dryRun)}`, "POST", undefined, {
    timeoutMs: 45_000,
  });

// ── Audit log ──────────────────────────────────────────────────────────

/** Mirrors adminaudit.Entry. */
export type AuditEntry = {
  id: string;
  created_at: string;
  actor_id: string;
  action: string;
  resource_type: string;
  resource_id: string;
  before?: unknown;
  after?: unknown;
  reason: string;
};

export type AuditFilter = {
  resource_type?: string;
  resource_id?: string;
  actor?: string;
  action?: string;
  before?: string;
  before_id?: string;
  limit?: number;
};

export const listAudit = (f: AuditFilter = {}) => {
  const qs = new URLSearchParams();
  for (const k of ["resource_type", "resource_id", "actor", "action", "before", "before_id"] as const) {
    const v = f[k]?.trim();
    if (v) qs.set(k, v);
  }
  qs.set("limit", String(f.limit ?? 50));
  return adminGet<{ entries: AuditEntry[]; next_before: string; next_before_id?: string }>(`/admin/audit?${qs.toString()}`);
};

// ── Payer-name review ─────────────────────────────────────────────────
// Names a person's payments were made under, flagged by service-profile
// for an account-integrity review. Admin only: never shown elsewhere.

export type PayerReviewStatus = "review" | "cleared" | "all";

export type PayerName = {
  name: string;
  provider: string;
  first_seen: string;
  last_seen: string;
  count: number;
  matches_profile: boolean;
};

export type PayerReview = {
  profile_id: string;
  handle: string;
  profile_name: string;
  status: string;
  reasons: string[];
  names: PayerName[];
  shared_contact_profiles: number;
  shared_name_profiles: number;
  evaluated_at?: string;
  cleared_by?: string;
  cleared_at?: string;
};

export type PayerReviewList = {
  items: PayerReview[];
  status: PayerReviewStatus;
  page: number;
  count: number;
  has_more: boolean;
};

export const listPayerReviews = (status: PayerReviewStatus = "review", page = 0, count = 50) => {
  const qs = new URLSearchParams({ status, page: String(page), count: String(count) });
  return adminGet<PayerReviewList>(`/admin/payer-reviews?${qs.toString()}`);
};

export const clearPayerReview = (profileId: string, reason?: string) =>
  adminSend<{ profile_id: string; status: string }>(
    `/admin/payer-reviews/${encodeURIComponent(profileId)}/clear`,
    "POST",
    undefined,
    { reason },
  );

/** A payer-review reason as an operator reads it. */
export function payerReasonLabel(reason: string): string {
  switch (reason) {
    case "profile_name_mismatch":
      return "Payer name differs from profile";
    case "many_payer_names":
      return "Many payer names";
    case "shared_payer_contact":
      return "Payer number shared with other profiles";
    case "shared_payer_name":
      return "Payer name shared with other profiles";
    default:
      return reason.replace(/_/g, " ");
  }
}

// ── Crawl opt-out list ─────────────────────────────────────────────────

/** How an opt-out names a site (crawlpolicy.OptOutKind). */
export type OptOutKind = "domain" | "brand" | "url_prefix";

/** One site that asked us to stop crawling it (optout.Entry). */
export type OptOut = {
  id: string;
  kind: OptOutKind;
  value: string;
  reason: string;
  requested_at: string;
  added_by: string;
  created_at: string;
};

export const listOptOuts = () => adminGet<{ items: OptOut[]; kinds: OptOutKind[] }>(`/admin/opt-outs`);

/**
 * Adds a site to the opt-out list. The reason (who asked, and how) is
 * required: it is stored on the entry and in the audit log. Every source on
 * the site is stopped at once.
 */
export const addOptOut = (o: { kind: OptOutKind; value: string; requested_at?: string }, reason: string) =>
  adminSend<{ entry: OptOut; stopped_sources: string[] }>(`/admin/opt-outs`, "POST", o, { reason });

/** Takes a site off the list (a reason is required); its stopped sources stay stopped. */
export const removeOptOut = (id: string, reason: string) =>
  adminSend<{ ok: boolean; id: string }>(`/admin/opt-outs/${encodeURIComponent(id)}`, "DELETE", undefined, { reason });

/** An opt-out kind as an operator reads it. */
export function optOutKindLabel(kind: string): string {
  switch (kind) {
    case "domain":
      return "Domain (and subdomains)";
    case "brand":
      return "Brand (every country domain)";
    case "url_prefix":
      return "URL prefix (one site on a shared host)";
    default:
      return kind;
  }
}

// ── Managed-plan workbench ────────────────────────────────────────────

export type ManagedQueueFilter = "needs_fulfilment" | "fulfilled" | "all";

export type ManagedPlanState = {
  id: string;
  status: string;
  period_end?: string;
  cancel_at_period_end: boolean;
};

export type ManagedActor = {
  type: string;
  id: string;
  recorded_at: string;
};

export type ManagedApplicationSummary = {
  application_id: string;
  opportunity_id: string;
  job_title?: string;
  employer_name?: string;
  job_url?: string;
  job_source?: string;
  channel?: string;
  status: string;
  stage: string;
  outcome?: string;
  outcome_verification?: string;
  submitted_at?: string;
  created_at: string;
  updated_at: string;
  recorded_by?: ManagedActor;
};

export type ManagedSubscriber = {
  candidate_id: string;
  profile_id?: string;
  display_name?: string;
  plan: ManagedPlanState;
  managed_since: string;
  sla_age_seconds: number;
  sla_target_seconds: number;
  sla_overdue: boolean;
  status: "needs_fulfilment" | "fulfilled";
  application_progress: {
    total: number;
    active: number;
    terminal: number;
    staff_recorded: number;
    applications: ManagedApplicationSummary[];
  };
};

export type ManagedQueueResponse = {
  items: ManagedSubscriber[];
  filter: ManagedQueueFilter;
  count: number;
  has_more: boolean;
  generated_at: string;
};

export type ManagedApplicationInput = {
  opportunity_id?: string;
  job_title: string;
  employer_name?: string;
  job_url?: string;
  job_source?: string;
  channel?: "online" | "phone" | "in_person";
  applied_at?: string;
  idempotency_key?: string;
};

export type ManagedApplicationResult = {
  application_id: string;
  opportunity_id: string;
  candidate_id: string;
  created: boolean;
  recorded_by: ManagedActor;
};

export type ManagedOutcomeInput = {
  stage: string;
  occurred_at?: string;
  idempotency_key?: string;
};

export type ManagedOutcomeResult = {
  application_id: string;
  candidate_id: string;
  stage: string;
  outcome: string;
  verification: string;
  updated: boolean;
  recorded: boolean;
  recorded_by: ManagedActor;
};

export const listManagedQueue = (status: ManagedQueueFilter = "needs_fulfilment", limit = 100, offset = 0) => {
  const qs = new URLSearchParams({ status, limit: String(limit), offset: String(offset) });
  return adminGet<ManagedQueueResponse>(`/admin/managed/queue?${qs.toString()}`);
};

export const recordManagedApplication = (candidateId: string, body: ManagedApplicationInput, reason?: string) =>
  adminSend<ManagedApplicationResult>(
    `/admin/managed/subscribers/${encodeURIComponent(candidateId)}/applications`,
    "POST",
    body,
    { reason },
  );

export const recordManagedOutcome = (
  candidateId: string,
  applicationId: string,
  body: ManagedOutcomeInput,
  reason?: string,
) =>
  adminSend<ManagedOutcomeResult>(
    `/admin/managed/subscribers/${encodeURIComponent(candidateId)}/applications/${encodeURIComponent(applicationId)}/outcomes`,
    "POST",
    body,
    { reason },
  );
