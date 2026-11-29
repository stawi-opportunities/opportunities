// Public URLs per listing type. Every type has a list page and detail pages
// (/<prefix>/<slug>/) served by its detail shell (static/_redirects). Kept
// free of '@/' imports so the Pages Functions can import it too.

export type ListingKind = 'job' | 'scholarship' | 'tender' | 'deal' | 'funding';

export interface KindRoute {
  kind: ListingKind;
  /** URL segment for list and detail pages: /<prefix>/ and /<prefix>/<slug>/. */
  prefix: string;
  /** Plural label for headings and breadcrumbs. */
  plural: string;
  /** Singular label. */
  singular: string;
}

export const KIND_ROUTES: Record<ListingKind, KindRoute> = {
  job: { kind: 'job', prefix: 'jobs', plural: 'Jobs', singular: 'Job' },
  scholarship: {
    kind: 'scholarship',
    prefix: 'scholarships',
    plural: 'Scholarships',
    singular: 'Scholarship',
  },
  tender: { kind: 'tender', prefix: 'tenders', plural: 'Tenders', singular: 'Tender' },
  deal: { kind: 'deal', prefix: 'deals', plural: 'Deals', singular: 'Deal' },
  funding: {
    kind: 'funding',
    prefix: 'funding',
    plural: 'Funding',
    singular: 'Funding opportunity',
  },
};

/** Route for a kind; unknown or missing kinds are jobs (search rows may omit kind). */
export function kindRoute(kind: string | null | undefined): KindRoute {
  const k = (kind || 'job').toLowerCase() as ListingKind;
  return KIND_ROUTES[k] ?? KIND_ROUTES.job;
}

/** Route for a URL prefix ("scholarships" → scholarship), or undefined. */
export function routeForPrefix(prefix: string): KindRoute | undefined {
  return Object.values(KIND_ROUTES).find((r) => r.prefix === prefix);
}

/** List page for a kind, e.g. /scholarships/. */
export function listHref(kind: string | null | undefined): string {
  return `/${kindRoute(kind).prefix}/`;
}

/** Detail page, e.g. /tenders/<slug>/; undefined without a slug. */
export function opportunityHref(
  kind: string | null | undefined,
  slug: string | null | undefined
): string | undefined {
  if (!slug) return undefined;
  return `/${kindRoute(kind).prefix}/${encodeURIComponent(slug)}/`;
}
