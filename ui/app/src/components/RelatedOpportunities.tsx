/**
 * Under a detail page: "Similar jobs" and "More from {company}", in the same
 * row style as every list. Similar work comes first; the employer's other
 * listings (often other work: a school's cook and its teachers) follow. One
 * request after the page has rendered (never on the LCP path); each section
 * shows only when it has rows.
 */
import { useQuery } from '@tanstack/react-query';
import { fetchRelated } from '@/api/related';
import type { OpportunitySnapshot } from '@/types/snapshot';
import type { SearchResult } from '@/types/search';
import { JobRow } from '@/components/JobRow';
import { SkeletonRows } from '@/components/ui/States';
import { opportunityHref } from '@/utils/opportunityHref';
import { kindMeta } from '@design/kinds';
import { decodeEntities } from '@/utils/entities';

export function RelatedOpportunities({
  snap,
  limit = 6,
}: {
  snap: OpportunitySnapshot;
  limit?: number;
}) {
  const q = useQuery({
    queryKey: ['related', snap.slug, limit],
    queryFn: ({ signal }) => fetchRelated(snap.slug, limit, signal),
    staleTime: 5 * 60_000,
    enabled: !!snap.slug,
  });
  const meta = kindMeta(snap.kind);
  const similarHeading = `Similar ${meta.label.toLowerCase()}`;
  // The API's employer name, else the listing's own (both entity-decoded).
  const company = q.data?.companyName || decodeEntities(snap.issuing_entity?.trim() ?? '');
  const routable = (rows: SearchResult[] | undefined) =>
    (rows ?? []).filter((r) => opportunityHref(r.kind, r.slug)).slice(0, limit);
  const similar = routable(q.data?.similar);
  const sameCompany = company ? routable(q.data?.sameCompany) : [];

  if (q.isLoading) {
    return (
      <section className="mt-16 border-t border-muted pt-10" aria-label={similarHeading}>
        <h2 className="text-2xl">{similarHeading}</h2>
        <SkeletonRows count={3} label={`Loading ${similarHeading.toLowerCase()}`} />
      </section>
    );
  }
  if (!similar.length && !sameCompany.length) return null;
  return (
    <div className="mt-16 flex flex-col gap-12 border-t border-muted pt-10">
      {similar.length > 0 && (
        <RelatedList
          id="related-heading"
          heading={similarHeading}
          rows={similar}
          kind={snap.kind}
        />
      )}
      {sameCompany.length > 0 && (
        <RelatedList
          id="same-company-heading"
          heading={`More from ${company}`}
          rows={sameCompany}
          kind={snap.kind}
        />
      )}
    </div>
  );
}

function RelatedList({
  id,
  heading,
  rows,
  kind,
}: {
  id: string;
  heading: string;
  rows: SearchResult[];
  kind: string;
}) {
  return (
    <section aria-labelledby={id}>
      <h2 id={id} className="text-2xl">
        {heading}
      </h2>
      <ul className="mt-2">
        {rows.map((r) => (
          <JobRow key={r.slug} result={r} showKind={r.kind !== kind} />
        ))}
      </ul>
    </section>
  );
}
