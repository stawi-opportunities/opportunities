import { useEffect, useId, useMemo, useState } from 'react';
import clsx from 'clsx';
import { boardLinks, clean, countryFromPlace } from '@/utils/externalBoards';
import { getVisitorLocale } from '@/utils/locale';
import { useVisitorCountry } from '@/utils/visitorCountry';
import { countryInSentence } from '@/utils/listing';
import { trackExternalBoardClick, type ExternalBoardPlacement } from '@/analytics/posthog';

export interface ExternalBoardLinksProps {
  /** What the seeker is looking for; empty links to each board's jobs page. */
  q?: string;
  /** Town or region the seeker typed or prefers. */
  town?: string;
  /** ISO-2 countries (search filter, preferences). Empty: the visitor's country, once known. */
  countries?: string[];
  placement: ExternalBoardPlacement;
  className?: string;
}

/**
 * "More <q> jobs in <town> on: BrighterMonday · Fuzu · LinkedIn". Plain
 * outbound links to other job boards; nothing is fetched from them. Marked
 * as external, nofollow, opening in a new tab so the seeker keeps their
 * place here. Renders nothing when there is no board to offer.
 */
export function ExternalBoardLinks({
  q = '',
  town = '',
  countries = [],
  placement,
  className,
}: ExternalBoardLinksProps) {
  const headingId = useId();
  // With no country and no known town, fall back to the visitor's country.
  // It is only known in the browser, so the server and the first client
  // render agree on the list without it.
  const needsFallback = countries.length === 0 && !countryFromPlace(town);
  // The page's own country (a country page, ?country=) before where they are.
  const detected = useVisitorCountry(needsFallback);
  const [pageCountry, setPageCountry] = useState('');
  useEffect(() => setPageCountry(getVisitorLocale().country), []);
  const visitorCountry = needsFallback ? pageCountry || detected : '';

  const countryKey = countries.join(',');
  const effective = useMemo(
    () => (countryKey ? countryKey.split(',') : visitorCountry ? [visitorCountry] : []),
    [countryKey, visitorCountry]
  );
  const links = useMemo(() => boardLinks({ q, town, countries: effective }), [q, town, effective]);
  if (links.length === 0) return null;

  const shownQ = clean(q);
  const what = shownQ ? `“${shownQ}” jobs` : 'jobs';
  const where = clean(town) || (effective.length === 1 ? countryInSentence(effective[0]!) : '');
  const country = effective.length === 1 ? effective[0]! : undefined;

  return (
    <aside
      aria-labelledby={headingId}
      className={clsx('rounded-xl border border-muted px-4 py-4 sm:px-5', className)}
      data-testid="external-boards"
    >
      <h2 id={headingId} className="text-base font-semibold text-main [overflow-wrap:anywhere]">
        More {what}
        {where ? ` in ${where}` : ''} on other sites
      </h2>
      <ul className="mt-3 flex flex-wrap gap-2">
        {links.map((l) => (
          <li key={l.id}>
            <a
              href={l.href}
              target="_blank"
              rel="nofollow noopener noreferrer external"
              className="chip"
              onClick={() =>
                trackExternalBoardClick({
                  board: l.id,
                  placement,
                  country,
                  has_query: !!shownQ,
                })
              }
            >
              {l.name}
              <svg
                className="h-3.5 w-3.5 text-secondary"
                viewBox="0 0 24 24"
                fill="none"
                stroke="currentColor"
                strokeWidth="2.25"
                strokeLinecap="round"
                strokeLinejoin="round"
                aria-hidden="true"
              >
                <path d="M7 17 17 7M9 7h8v8" />
              </svg>
              <span className="sr-only"> (other site, opens in a new tab)</span>
            </a>
          </li>
        ))}
      </ul>
      <p className="meta mt-3">
        These sites are not part of Stawi CV. Check each job there, and never pay to apply.
      </p>
    </aside>
  );
}
