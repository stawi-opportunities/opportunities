import { useQuery } from '@tanstack/react-query';
import { listCategories } from '@/api/search';
import type { CategoryEntry } from '@/types/search';
import { KINDS } from '@design/kinds';
import { pageLiveKinds } from '@/liveKinds';
import { categoryLabel } from '@/utils/format';

/**
 * Live categories for every listing type (GET /api/categories), with how
 * many listings each has. ?kind= narrows to one type (and is carried into
 * the links); every category opens /categories/<key>/, any key works.
 */
export default function CategoryDirectory() {
  const kindParam =
    typeof window !== 'undefined' ? new URLSearchParams(window.location.search).get('kind') : null;
  const only = KINDS.find((k) => k.kind === kindParam)?.kind;
  const q = useQuery({
    queryKey: ['categories', only ?? 'all'],
    queryFn: () => listCategories(only),
    staleTime: 10 * 60_000,
  });

  const groups = (only ? KINDS.filter((k) => k.kind === only) : KINDS)
    .map((k) => ({
      meta: k,
      items: (q.data?.categories ?? [])
        .map((c) => ({ c, n: countFor(c, k.kind) }))
        .filter((x) => x.n > 0)
        .sort((a, b) => b.n - a.n),
    }))
    .filter((g) => g.items.length > 0);
  // A listing type is offered only while it has live listings (jobs always):
  // as the page was marked (liveKinds.ts), else from the counts loaded here.
  const marked = pageLiveKinds();
  const listed = new Set(
    marked ??
      (q.data?.categories ?? []).flatMap((c) =>
        KINDS.filter((k) => countFor(c, k.kind) > 0).map((k) => k.kind)
      )
  );
  const kindChips = KINDS.filter((k) => k.kind === 'job' || k.kind === only || listed.has(k.kind));

  return (
    <div className="mt-14" data-testid="category-directory">
      <nav aria-label="Listing type" className="flex flex-wrap gap-2">
        <a className="chip" href="/categories/" aria-current={!only ? 'page' : undefined}>
          All types
        </a>
        {kindChips.map((k) => (
          <a
            key={k.kind}
            className="chip"
            href={`/categories/?kind=${k.kind}`}
            aria-current={only === k.kind ? 'page' : undefined}
          >
            {k.label}
          </a>
        ))}
      </nav>
      {q.isError && (
        <p className="callout mt-6">The live category list is unavailable right now.</p>
      )}
      <div className="mt-8 flex flex-col gap-12">
        {groups.map(({ meta, items }) => (
          <section key={meta.kind} aria-labelledby={`cat-${meta.kind}`}>
            <h2 id={`cat-${meta.kind}`} className="text-2xl">
              {meta.label} by category
            </h2>
            <ul className="mt-5 flex flex-wrap gap-2">
              {items.map(({ c, n }) => (
                <li key={c.key}>
                  <a className="chip" href={hrefFor(c.key, meta.kind)}>
                    {meta.kind === 'job' ? categoryLabel(c.key) : c.label || c.key}
                    <span className="text-secondary">
                      {n.toLocaleString()}{' '}
                      <span className="sr-only">
                        {n === 1 ? meta.singular : meta.label.toLowerCase()}
                      </span>
                    </span>
                  </a>
                </li>
              ))}
            </ul>
          </section>
        ))}
      </div>
    </div>
  );
}

function countFor(c: CategoryEntry, kind: string): number {
  if (c.kinds) return c.kinds[kind] ?? 0;
  // Older API: one count, jobs only.
  return kind === 'job' ? c.count : 0;
}

export function hrefFor(key: string, kind: string): string {
  const base = `/categories/${encodeURIComponent(key)}/`;
  return kind === 'job' ? base : `${base}?kind=${encodeURIComponent(kind)}`;
}
