import { useQuery } from '@tanstack/react-query';
import { listCategories } from '@/api/search';
import { useI18n } from '@/i18n/I18nProvider';
import { categoryLabel } from '@/utils/format';
import { KIND_ROUTES, kindRoute, type ListingKind } from '@/utils/opportunityHref';
import type { CategoryEntry } from '@/types/search';

/** ?kind= narrows the index to one listing type (scholarships, tenders, ...). */
function readKind(): ListingKind | undefined {
  if (typeof window === 'undefined') return undefined;
  const k = new URLSearchParams(window.location.search).get('kind');
  return k && k in KIND_ROUTES ? (k as ListingKind) : undefined;
}

/** Category page URL, keeping the listing-type filter when there is one. */
export function categoryHref(key: string, kind?: ListingKind): string {
  const base = `/categories/${encodeURIComponent(key)}/`;
  return kind ? `${base}?kind=${kind}` : base;
}

export function entryLabel(c: CategoryEntry): string {
  return c.label?.trim() || categoryLabel(c.key);
}

export default function CategoryIndex() {
  const { t } = useI18n();
  const kind = readKind();
  const q = useQuery({
    queryKey: ['categories', kind ?? 'all'] as const,
    queryFn: () => listCategories(kind),
    staleTime: 5 * 60_000,
    retry: 1,
  });
  const cats = (q.data?.categories ?? []).filter((c) => c.key && c.count > 0);
  const noun = kind ? kindRoute(kind).plural.toLowerCase() : 'listings';

  return (
    <div className="mx-auto max-w-5xl px-4 py-10 sm:px-6 lg:px-8">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <h1 className="text-2xl font-bold text-main">{t('category.browseByCategory')}</h1>
        <a href="/search/" className="btn-primary">
          Search
        </a>
      </div>

      <nav aria-label="Listing type" className="mt-6 flex flex-wrap gap-2">
        {[undefined, ...Object.values(KIND_ROUTES).map((r) => r.kind)].map((k) => (
          <a
            key={k ?? 'all'}
            href={k ? `/categories/?kind=${k}` : '/categories/'}
            aria-current={k === kind ? 'page' : undefined}
            className="rounded-full border border-muted px-3 py-1.5 text-sm text-secondary hover:text-main aria-[current=page]:border-accent-500 aria-[current=page]:bg-accent-500/10 aria-[current=page]:text-accent-700 dark:aria-[current=page]:text-accent-300"
          >
            {k ? kindRoute(k).plural : 'All'}
          </a>
        ))}
      </nav>

      {q.isLoading && (
        <div className="mt-8 grid grid-cols-2 gap-3 sm:grid-cols-3 md:grid-cols-4">
          {Array.from({ length: 8 }).map((_, i) => (
            <div key={i} className="h-16 animate-pulse rounded-lg bg-surface-muted" />
          ))}
        </div>
      )}

      {q.isError && (
        <p className="mt-10 text-center text-sm text-secondary" role="alert">
          {t('error.categoryLoad')}{' '}
          <button type="button" onClick={() => q.refetch()} className="font-medium underline">
            {t('cta.retry')}
          </button>
        </p>
      )}

      {!q.isLoading && !q.isError && cats.length > 0 && (
        <ul className="mt-8 grid grid-cols-2 gap-3 sm:grid-cols-3 md:grid-cols-4">
          {cats.map((c) => (
            <li key={c.key}>
              <a
                href={categoryHref(c.key, kind)}
                className="block h-full rounded-lg border border-muted bg-surface p-4 transition-colors hover:border-accent-500/50"
              >
                <div className="font-medium text-main">{entryLabel(c)}</div>
                <div className="mt-1 text-xs text-secondary">
                  {c.count.toLocaleString()} {c.count === 1 ? noun.replace(/s$/, '') : noun}
                </div>
              </a>
            </li>
          ))}
        </ul>
      )}

      {!q.isLoading && !q.isError && cats.length === 0 && (
        <p className="mt-10 text-center text-sm text-secondary">
          No categories yet.{' '}
          <a href="/search/" className="font-medium text-accent-700 underline dark:text-accent-300">
            Search listings
          </a>
        </p>
      )}
    </div>
  );
}
