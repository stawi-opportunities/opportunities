// Public detail URL for a listing. The public product is jobs-only: the
// other kinds' list routes 301 to /search/ (static/_redirects), so links to
// them are dead ends. Until the owner decides whether those kinds return,
// they get no link at all.

/** Kinds whose detail pages are linked on the public site. */
export const LINKED_KINDS: ReadonlySet<string> = new Set(['job']);

export function isLinkedKind(kind: string | null | undefined): boolean {
  return LINKED_KINDS.has((kind || 'job').toLowerCase());
}

/** `/jobs/<slug>/` for a job, undefined for unlinked kinds or a missing slug. */
export function opportunityHref(
  kind: string | null | undefined,
  slug: string | null | undefined
): string | undefined {
  if (!slug || !isLinkedKind(kind)) return undefined;
  return `/jobs/${encodeURIComponent(slug)}/`;
}
