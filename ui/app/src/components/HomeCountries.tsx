import { useQuery } from '@tanstack/react-query';
import { searchJobs } from '@/api/search';
import { countryJobsHref } from '@/utils/countryPage';

/**
 * The home page's countries, in the order ui/layouts/index.html renders
 * them before this island mounts. The strip always shows these African
 * hubs: the live counts fill in beside them, and no country is swapped in
 * or out (a global top five put the US and Germany here and dropped Uganda
 * and Ghana the moment the island replaced the server markup).
 */
export const HOME_COUNTRIES = [
  { code: 'KE', name: 'Kenya', width: '100%' },
  { code: 'NG', name: 'Nigeria', width: '82%' },
  { code: 'ZA', name: 'South Africa', width: '74%' },
  { code: 'UG', name: 'Uganda', width: '64%' },
  { code: 'GH', name: 'Ghana', width: '42%' },
] as const;

/**
 * Live count per hub code, summing the spellings a facet may carry: the
 * code in any case, or the country's name ("Kenya").
 */
export function countryCounts(facet: { key: string; count: number }[] | undefined) {
  const out = new Map<string, number>();
  for (const f of facet ?? []) {
    const key = f.key.trim();
    const hub = HOME_COUNTRIES.find(
      (c) => c.code === key.toUpperCase() || c.name.toLowerCase() === key.toLowerCase()
    );
    if (hub) out.set(hub.code, (out.get(hub.code) ?? 0) + f.count);
  }
  return out;
}

export default function HomeCountries() {
  const q = useQuery({
    queryKey: ['home-countries'],
    queryFn: () => searchJobs({ limit: 1 }),
    staleTime: 10 * 60_000,
    retry: 1,
  });

  const counts = countryCounts(q.data?.facets.country);
  const live = HOME_COUNTRIES.some((c) => (counts.get(c.code) ?? 0) > 0);
  const max = Math.max(1, ...HOME_COUNTRIES.map((c) => counts.get(c.code) ?? 0));
  const total = q.data?.total;

  return (
    <div>
      <p className="text-sm text-inverse-on-2" aria-live="polite">
        {total
          ? `${total.toLocaleString()} open jobs, checked this morning.`
          : 'Open jobs, checked every morning.'}
      </p>
      <ul className="mt-5 grid gap-3.5">
        {HOME_COUNTRIES.map((c) => {
          const n = counts.get(c.code) ?? 0;
          return (
            <li
              key={c.code}
              className="grid min-h-[2.25rem] grid-cols-[6.5rem_minmax(0,1fr)_3.5rem] items-center gap-3 text-sm"
            >
              <a
                href={countryJobsHref(c.code)}
                className="truncate font-semibold text-inverse-on underline-offset-[3px] hover:underline"
              >
                {c.name}
              </a>
              <span className="h-3 rounded-full bg-white/10" aria-hidden="true">
                <span
                  className="block h-full rounded-full bg-mint"
                  style={{
                    width: live ? (n > 0 ? `${Math.max(4, (n / max) * 100)}%` : '0%') : c.width,
                  }}
                />
              </span>
              {live && n > 0 ? (
                <span className="text-right tabular-nums text-inverse-on">
                  {n.toLocaleString()}
                </span>
              ) : (
                <span className="text-right text-xs text-inverse-on-2">Explore</span>
              )}
            </li>
          );
        })}
      </ul>
    </div>
  );
}
