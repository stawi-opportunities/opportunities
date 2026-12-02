import { useQuery } from '@tanstack/react-query';
import { searchJobs } from '@/api/search';
import { countryName } from '@/utils/listing';

/**
 * Home: open jobs by country (Shamba's country panel), from the search
 * facets. Each bar is the share of the busiest country. The static panel
 * reserves the same rows, so the counts arrive without moving anything.
 */
export default function HomeCountries() {
  const q = useQuery({
    queryKey: ['home-countries'],
    queryFn: () => searchJobs({ limit: 1 }),
    staleTime: 10 * 60_000,
    retry: 1,
  });

  const merged = new Map<string, { code: string; name: string; count: number }>();
  for (const f of q.data?.facets.country ?? []) {
    const name = countryName(f.key);
    const k = name.toLowerCase();
    const cur = merged.get(k);
    if (cur) cur.count += f.count;
    else
      merged.set(k, {
        code: /^[A-Za-z]{2}$/.test(f.key) ? f.key.toUpperCase() : '',
        name,
        count: f.count,
      });
  }
  const rows = [...merged.values()].sort((a, b) => b.count - a.count).slice(0, 5);
  const max = rows[0]?.count ?? 1;
  const total = q.data?.total;

  return (
    <div>
      <p className="text-sm text-inverse-on-2" aria-live="polite">
        {total
          ? `${total.toLocaleString()} open jobs, checked this morning.`
          : 'Open jobs, checked every morning.'}
      </p>
      <ul className="mt-5 grid gap-3.5">
        {(rows.length ? rows : Array.from({ length: 5 }, () => null)).map((r, i) => (
          <li
            key={r?.name ?? i}
            className="grid min-h-[2.25rem] grid-cols-[6.5rem_minmax(0,1fr)_3.5rem] items-center gap-3 text-sm"
          >
            {r ? (
              <>
                <a
                  href={r.code ? `/search/?country=${r.code}` : '/jobs/'}
                  className="truncate font-semibold text-inverse-on underline-offset-[3px] hover:underline"
                >
                  {r.name}
                </a>
                <span className="h-3 rounded-full bg-white/10" aria-hidden="true">
                  <span
                    className="block h-full rounded-full bg-mint"
                    style={{ width: `${Math.max(4, (r.count / max) * 100)}%` }}
                  />
                </span>
                <span className="text-right tabular-nums text-inverse-on">
                  {r.count.toLocaleString()}
                </span>
              </>
            ) : (
              <>
                <span className="h-3.5 w-20 rounded bg-white/10" />
                <span className="h-3 rounded-full bg-white/10" />
                <span className="ml-auto h-3.5 w-8 rounded bg-white/10" />
              </>
            )}
          </li>
        ))}
      </ul>
    </div>
  );
}
