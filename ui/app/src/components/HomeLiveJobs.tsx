import { useMemo } from 'react';
import { useQuery } from '@tanstack/react-query';
import { feed } from '@/api/search';
import { JobRow } from './JobRow';
import type { SearchResult } from '@/types/search';
import { getVisitorLocale } from '@/utils/locale';
import { countryName } from '@/utils/listing';
import { countryJobsHref } from '@/utils/countryPage';

const SAMPLE = 8;

const FEATURED_ROLES = [
  {
    mono: 'S',
    title: 'Software & IT Engineering',
    org: 'Tech & Remote Roles',
    loc: 'Kenya, Nigeria, South Africa',
    q: 'software',
  },
  {
    mono: 'A',
    title: 'Accounting, Finance & Audit',
    org: 'Banking & Corporate',
    loc: 'Nairobi, Lagos, Kampala, Accra',
    q: 'accountant',
  },
  {
    mono: 'H',
    title: 'Healthcare, Nursing & Medical',
    org: 'Hospitals & Health NGOs',
    loc: 'Kenya, Uganda, South Africa',
    q: 'nurse',
  },
  {
    mono: 'P',
    title: 'Project Management & NGOs',
    org: 'Development & UN Agencies',
    loc: 'East & West Africa',
    q: 'project+manager',
  },
  {
    mono: 'M',
    title: 'Sales, Marketing & Growth',
    org: 'Commercial & B2B',
    loc: 'Nigeria, Kenya, Ghana',
    q: 'sales',
  },
  {
    mono: 'L',
    title: 'Drivers, Logistics & Supply Chain',
    org: 'Transport & Operations',
    loc: 'Kenya, Uganda, Tanzania',
    q: 'driver',
  },
  {
    mono: 'C',
    title: 'Customer Support & Admin',
    org: 'Operations & Office',
    loc: 'Remote & Hybrid · Africa',
    q: 'customer+support',
  },
  {
    mono: 'E',
    title: 'Education, Teaching & Training',
    org: 'Schools & Universities',
    loc: 'Kenya, Uganda, Nigeria, Ghana',
    q: 'teacher',
  },
];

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
        <a href={local ? countryJobsHref(local) : '/jobs/'} className="link">
          Browse all jobs
        </a>
      </div>
      <div className="mt-6">
        {jobs.length === 0 && (
          <ul className="grid lg:grid-cols-2 lg:gap-x-12 [&>li:last-child]:border-b [&>li]:border-t [&>li]:border-b-0">
            {FEATURED_ROLES.map((r) => (
              <li key={r.q} className="border-b border-muted last:border-b-0">
                <a
                  href={`/search/?q=${r.q}`}
                  className="group grid grid-cols-[3rem_minmax(0,1fr)] items-start gap-x-4 gap-y-1 rounded-lg py-5 outline-offset-[-3px] sm:grid-cols-[3rem_minmax(0,1fr)_auto]"
                >
                  <span
                    className="grid h-12 w-12 shrink-0 place-items-center rounded-leaf-sm bg-surface-muted text-lg font-bold text-brand-ink"
                    aria-hidden="true"
                  >
                    {r.mono}
                  </span>
                  <span className="min-w-0">
                    <span className="block break-words text-[1.0625rem] font-semibold leading-snug text-main [overflow-wrap:anywhere] group-hover:text-brand-ink group-hover:underline group-hover:underline-offset-[3px] sm:text-lg">
                      {r.title}
                    </span>
                    <span className="mt-0.5 block break-words text-sm text-secondary [overflow-wrap:anywhere]">
                      {r.org}
                    </span>
                  </span>
                  <span className="col-start-2 flex flex-wrap gap-x-3 text-sm text-secondary sm:col-start-3 sm:block sm:text-right">
                    <span className="block font-semibold text-main sm:whitespace-nowrap">
                      {r.loc}
                    </span>
                    <span className="block sm:whitespace-nowrap">Explore</span>
                  </span>
                </a>
              </li>
            ))}
          </ul>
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
