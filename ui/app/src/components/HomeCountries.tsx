import { useQuery } from '@tanstack/react-query';
import { searchJobs } from '@/api/search';
import { countryName } from '@/utils/listing';
import { countryJobsHref } from '@/utils/countryPage';

const FEATURED_COUNTRIES = [
  { code: 'ke', name: 'Kenya', width: '100%' },
  { code: 'ng', name: 'Nigeria', width: '82%' },
  { code: 'za', name: 'South Africa', width: '74%' },
  { code: 'ug', name: 'Uganda', width: '64%' },
  { code: 'gh', name: 'Ghana', width: '42%' },
];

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
      {rows.length > 0 ? (
        <ul className="mt-5 grid gap-3.5">
          {rows.map((r) => (
            <li
              key={r.name}
              className="grid min-h-[2.25rem] grid-cols-[6.5rem_minmax(0,1fr)_3.5rem] items-center gap-3 text-sm"
            >
              <a
                href={r.code ? countryJobsHref(r.code) : '/jobs/'}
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
            </li>
          ))}
        </ul>
      ) : (
        <ul className="mt-5 grid gap-3.5">
          {FEATURED_COUNTRIES.map((c) => (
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
                <span className="block h-full rounded-full bg-mint" style={{ width: c.width }} />
              </span>
              <span className="text-right text-xs text-inverse-on-2">Explore</span>
            </li>
          ))}
        </ul>
      )}
    </div>
  );
}
