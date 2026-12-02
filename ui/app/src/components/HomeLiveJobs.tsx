import { useMemo } from 'react';
import { useQuery } from '@tanstack/react-query';
import { feed } from '@/api/search';
import { JobRow } from './JobRow';
import type { SearchResult } from '@/types/search';
import { getVisitorLocale } from '@/utils/locale';
import { countryName } from '@/utils/listing';
import { ErrorState, SkeletonRows } from '@/components/ui/States';

const SAMPLE = 8;

/**
 * Home: a live sample of real roles, local first (the feed's tiers), so a
 * visitor can see "is there something here for me" before signing up.
 */
export default function HomeLiveJobs() {
  const detected = useMemo(getVisitorLocale, []);
  const params = useMemo(() => {
    const p: { tier_limit: number; country?: string; lang?: string } = { tier_limit: SAMPLE };
    if (detected.country) p.country = detected.country;
    if (detected.languages.length) p.lang = detected.languages.join(',');
    return p;
  }, [detected.country, detected.languages]);

  const q = useQuery({
    queryKey: ['home-live-jobs', params],
    queryFn: () => feed(params),
    staleTime: 5 * 60_000,
    retry: 1,
  });

  const { jobs, local } = useMemo(() => {
    const seen = new Set<string>();
    const out: SearchResult[] = [];
    let localCountry = '';
    for (const tier of q.data?.tiers ?? []) {
      if (tier.id === 'local' && tier.jobs.length)
        localCountry = tier.country || q.data?.context.country || '';
      for (const j of tier.jobs) {
        if (!seen.has(j.id)) {
          seen.add(j.id);
          out.push(j);
        }
      }
    }
    return { jobs: out.slice(0, SAMPLE), local: localCountry };
  }, [q.data]);

  const heading = local ? `Fresh in ${countryName(local)}` : 'Fresh this morning';

  return (
    <section className="container-page py-14 sm:py-20" aria-labelledby="fresh-h">
      <div className="flex flex-wrap items-end justify-between gap-4">
        <h2 id="fresh-h" className="text-4xl">
          {heading}
        </h2>
        <a href={local ? `/l/${local.toLowerCase()}/` : '/jobs/'} className="link">
          Browse all jobs
        </a>
      </div>
      <div className="mt-6">
        {q.isLoading && <SkeletonRows count={SAMPLE} />}
        {q.isError && (
          <ErrorState
            title="We couldn't load jobs just now"
            action={
              <a href="/jobs/" className="btn-primary">
                Browse all jobs
              </a>
            }
          >
            The full list is still available.
          </ErrorState>
        )}
        {jobs.length > 0 && (
          <ul className="grid lg:grid-cols-2 lg:gap-x-12 [&>li:last-child]:border-b [&>li]:border-t [&>li]:border-b-0">
            {jobs.map((j) => (
              <JobRow key={j.id} result={j} />
            ))}
          </ul>
        )}
      </div>
    </section>
  );
}
