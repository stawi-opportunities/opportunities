import { useEffect, useRef } from 'react';
import { useQuery } from '@tanstack/react-query';
import { feed } from '@/api/search';
import { JobRow } from './JobRow';
import { useIsland } from '@/ssr/island';
import { countryInSentence } from '@/utils/listing';
import { countryJobsHref } from '@/utils/countryPage';
import {
  drawFresh,
  FRESH_SLOTS,
  freshParams,
  readSeen,
  seenCookie,
  type FreshDraw,
  type FreshSection,
} from '@/utils/freshJobs';

/** Away from the tab at least this long: the visitor comes back to a new pick. */
export const AWAY_MS = 10 * 60_000;

/** The draw's query key; the server seeds it with the pick it rendered. */
export const freshKey = (country: string | undefined) => ['home-fresh', country ?? ''] as const;

const ROWS = 'grid lg:grid-cols-2 lg:gap-x-12 [&>li]:border-b-0 [&>li]:border-t';

function heading(s: FreshSection, first: boolean, country: string): string {
  if (s.tier === 'local') return `Fresh in ${countryInSentence(country)}`;
  const where = s.tier === 'regional' ? `in ${s.label}` : 'around the world';
  return first ? `Fresh ${where}` : `Also new ${where}`;
}

/** The line under the heading: what these jobs are, and why none are local. */
function note(draw: FreshDraw): string {
  const pick = 'Posted in the last two weeks, with a new pick every visit.';
  const first = draw.sections[0]!.tier;
  if (first === 'local' || !draw.country) return pick;
  return `Nothing new in ${countryInSentence(draw.country)} in the last two weeks, so these are from ${
    first === 'regional' ? 'nearby' : 'elsewhere'
  }.`;
}

/**
 * Home: a handful of recent jobs, a different one every visit, from the
 * visitor's own country first (utils/freshJobs.ts). The server draws the
 * pick into the first HTML (functions/_lib/home.ts) and the island keeps it;
 * it draws itself when the server could not, and again when the visitor
 * returns to the tab after a long absence. The list never changes while
 * someone is looking at it.
 */
export default function HomeLiveJobs() {
  // The country Cloudflare saw the visitor connect from. Without it (a plain
  // static page) the API reads the connection itself.
  const country = useIsland().dataset.country;
  const root = useRef<HTMLElement>(null);
  const q = useQuery({
    queryKey: freshKey(country),
    queryFn: async () =>
      drawFresh(await feed(freshParams(country)), {
        random: Math.random,
        now: Date.now(),
        seen: new Set(readSeen(document.cookie)),
      }),
    staleTime: Infinity,
    gcTime: Infinity,
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
    retry: 1,
  });
  const { data: draw, refetch } = q;

  useEffect(() => {
    if (draw?.sections.length) {
      document.cookie = seenCookie(
        draw,
        readSeen(document.cookie),
        window.location.protocol === 'https:'
      );
    }
  }, [draw]);

  useEffect(() => {
    let left = 0;
    const onChange = () => {
      if (document.visibilityState === 'hidden') {
        left = Date.now();
      } else if (
        left &&
        Date.now() - left >= AWAY_MS &&
        !root.current?.contains(document.activeElement)
      ) {
        void refetch();
      }
    };
    document.addEventListener('visibilitychange', onChange);
    return () => document.removeEventListener('visibilitychange', onChange);
  }, [refetch]);

  const [first, ...rest] = draw?.sections ?? [];
  const local = first?.tier === 'local';

  return (
    <section ref={root} className="container-page py-14 sm:py-20" aria-labelledby="fresh-h">
      <div className="flex flex-wrap items-end justify-between gap-x-8 gap-y-3">
        <h2 id="fresh-h" className="text-4xl">
          {first ? heading(first, true, draw!.country) : 'Fresh jobs'}
        </h2>
        <a href={local ? countryJobsHref(draw!.country) : '/jobs/'} className="link">
          {local ? `All jobs in ${countryInSentence(draw!.country)}` : 'Browse all jobs'}
        </a>
      </div>
      {first ? (
        <>
          <p className="mt-2 text-secondary">{note(draw!)}</p>
          <Rows jobs={first.jobs} now={draw!.at} />
          {rest.map((s) => (
            <div key={s.tier} className="mt-10">
              <h3 className="text-2xl">{heading(s, false, draw!.country)}</h3>
              <Rows jobs={s.jobs} now={draw!.at} />
            </div>
          ))}
        </>
      ) : q.isPending || (q.isError && q.isFetching) ? (
        <Loading />
      ) : (
        <div className="mt-6 rounded-xl bg-surface-muted px-5 py-6 sm:px-6" role="status">
          <p className="text-main">
            {q.isError
              ? 'The newest jobs did not load. Check your connection, then try again.'
              : 'No new jobs in the last two weeks. Older jobs that are still open are in the full list.'}
          </p>
          {q.isError && (
            <button type="button" className="btn-secondary mt-4" onClick={() => void refetch()}>
              Try again
            </button>
          )}
        </div>
      )}
    </section>
  );
}

function Rows({ jobs, now }: { jobs: FreshSection['jobs']; now: number }) {
  return (
    <ul className={`mt-6 ${ROWS}`}>
      {jobs.map((j) => (
        <JobRow key={j.id} result={j} now={now} showPosted />
      ))}
    </ul>
  );
}

/** Grey rows the size of real ones. Same markup as ui/layouts/index.html. */
function Loading() {
  return (
    <div role="status">
      <span className="sr-only">Loading new jobs</span>
      <div className="mt-2 flex h-6 items-center" aria-hidden="true">
        <span className="skeleton h-4 w-72 max-w-full" />
      </div>
      <ul className={`mt-6 ${ROWS}`} aria-hidden="true">
        {Array.from({ length: FRESH_SLOTS }, (_, i) => (
          <li key={i} className="grid grid-cols-[3rem_minmax(0,1fr)] gap-x-4 border-muted py-5">
            <span className="skeleton h-12 w-12 rounded-leaf-sm" />
            <span>
              <span className="skeleton mt-1 block h-5 w-4/5" />
              <span className="skeleton mt-3 block h-4 w-2/5" />
            </span>
          </li>
        ))}
      </ul>
    </div>
  );
}
