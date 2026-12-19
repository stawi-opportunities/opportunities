// Mirrors pkg/repository/job.go SearchResult and pkg/repository/facets.go.

export interface SearchResult {
  id: string;
  slug: string;
  title: string;
  apply_url: string;
  company: string;
  /** Alias used by some list endpoints (same as company). */
  issuing_entity?: string;
  location_text: string;
  country: string;
  remote_type: string;
  category: string;
  /** Opportunity kind: job, scholarship, tender, deal, funding. */
  kind?: string;
  salary_min: number;
  salary_max: number;
  currency: string;
  posted_at: string | null;
  /** The source gave no date: posted_at is when the listing was first seen
   *  (the fresh feed only). */
  first_seen?: boolean;
  /** Application / closing / expiry deadline (primary user-facing date). */
  deadline: string | null;
  quality_score: number;
  snippet: string;
  is_featured: boolean;
  views_24h?: number;
  applies_24h?: number;
}

export interface FacetEntry {
  key: string;
  count: number;
}

export interface Facets {
  category: FacetEntry[];
  remote_type: FacetEntry[];
  employment_type: FacetEntry[];
  seniority: FacetEntry[];
  country: FacetEntry[];
}

export interface SearchResponse {
  query: string;
  results: SearchResult[];
  has_more: boolean;
  cursor_next: string;
  /** Total matching rows (for page X of Y). */
  total?: number;
  limit?: number;
  offset?: number;
  facets: Facets;
  sort: 'relevance' | 'recent' | 'closing_soon' | 'quality' | 'salary_high';
}

export interface SearchParams {
  /** Job title, keywords, or company (Indeed-style "what"). */
  q?: string;
  /** City, country, or remote (Indeed-style "where"); folded into full-text search. */
  l?: string;
  /** Listing type filter (job, scholarship, tender, deal, funding). */
  kind?: string;
  category?: string;
  remote_type?: string;
  employment_type?: string;
  seniority?: string;
  country?: string;
  sort?: 'relevance' | 'recent' | 'closing_soon' | 'quality' | 'salary_high';
  limit?: number;
  offset?: number;
  cursor?: string;
  /**
   * Visitor's African country (listingState.nearBucket) for the default
   * listing, which the API orders by it, then Africa. Set by the server from
   * CF-IPCountry (data-near on the mount); sent only with the default listing.
   */
  near?: string;
}

/** Combine what + where for the jobs API (full-text matches title and location). */
export function searchQueryText(params: Pick<SearchParams, 'q' | 'l'>): string | undefined {
  const parts = [params.q, params.l].map((s) => s?.trim()).filter(Boolean) as string[];
  return parts.length ? parts.join(' ') : undefined;
}

export interface LatestJobsResponse {
  results: SearchResult[];
}

// Mirrors GET /api/stats (apps/api/cmd/endpoints.go jobStatsHandler).
export interface StatsSummary {
  total_jobs: number;
  total_companies: number;
  countries: number;
  /** Live listings per kind (job, scholarship, ...); an empty kind is absent. */
  kinds?: Record<string, number>;
}

/** One category of GET /api/categories, across every listing type. */
export interface CategoryEntry {
  key: string;
  label: string;
  count: number;
  /** Live listings per kind: { job: 120, scholarship: 4 }. */
  kinds?: Record<string, number>;
}

export interface CategoryListResponse {
  categories: CategoryEntry[];
}

export interface CategoryJobsResponse {
  category: string;
  results: SearchResult[];
  has_more: boolean;
  cursor_next: string;
}

// Mirrors apps/api/cmd/tiered.go:tieredResponseTier.
export type FeedTierID = 'preferred' | 'local' | 'regional' | 'global';

export interface FeedTier {
  id: FeedTierID;
  label: string;
  jobs: SearchResult[];
  cursor: string;
  has_more: boolean;
  /** Echoes the filter scope used by the server so the "Load more"
   *  request targets exactly the same slice of the catalog. */
  country?: string;
  countries?: string[];
  language?: string;
}

export interface FeedContext {
  country: string;
  languages: string[];
  region: string;
}

export interface FeedResponse {
  context: FeedContext;
  tiers: FeedTier[];
  facets: Facets;
  sort: 'relevance' | 'recent' | 'closing_soon' | 'quality' | 'salary_high';
}

export interface FeedParams extends SearchParams {
  /** Comma-separated ISO-3166 country codes the user has told us
   *  they prefer (CandidateProfile.preferred_countries). */
  boost_countries?: string;
  /** Comma-separated BCP-47 base language tags (en / sw / fr ...). */
  boost_languages?: string;
  /** Overrides CF-IPCountry when supplied (debug / preview). */
  country?: string;
  /** Comma-separated base language tags; overrides Accept-Language. */
  lang?: string;
  /** Max jobs per tier (default 25). */
  tier_limit?: number;
  /** 1: pools of recent jobs for the home page (utils/freshJobs.ts). */
  fresh?: 1;
}

export interface TierPageResponse {
  jobs: SearchResult[];
  cursor_next: string;
  has_more: boolean;
}

export interface TierPageParams extends SearchParams {
  country?: string;
  countries?: string; // comma-separated
  language?: string;
  exclude_countries?: string; // comma-separated
}
