import { useSyncExternalStore } from 'react';
import clsx from 'clsx';
import type { SearchResult } from '@/types/search';
import { fmtMoney } from '@/utils/format';
import { opportunityHref } from '@/utils/opportunityHref';
import { displayTitle, monogram, placeLabel, postedAge, rowDate } from '@/utils/listing';
import { remoteTypeLabel } from '@/utils/labels';
import { kindMeta } from '@design/kinds';

interface JobRowProps {
  result: SearchResult;
  /** Show a "Scholarship"/"Tender" tag (mixed-kind lists). */
  showKind?: boolean;
  /** Fixed clock for tests and visual baselines. */
  now?: number;
  /** Show when it was posted instead of its closing date (home). */
  showPosted?: boolean;
}

const never = () => () => undefined;

/**
 * Changes once, right after the island takes over server markup. The server
 * counted days on the UTC calendar, perhaps minutes ago; keyed on this, the
 * date is drawn again for the reader's own day and clock.
 */
function useReaderKey(): string {
  return useSyncExternalStore(
    never,
    () => 'reader',
    () => 'server'
  );
}

/**
 * One listing in every list (jobs, search, categories, countries, related,
 * home). The whole row is a link named by its visible text, title first
 * (the monogram is decorative), so the name a screen reader or voice
 * control user hears is what the row shows (WCAG 2.5.3 label in name).
 * Titles wrap, never truncate.
 */
export function JobRow({ result, showKind = false, now, showPosted = false }: JobRowProps) {
  const href = opportunityHref(result.kind, result.slug);
  const money = fmtMoney(result.salary_min, result.salary_max, result.currency, '');
  const place = placeLabel(result.location_text, result.country);
  const remote = result.remote_type === 'remote' || result.remote_type === 'hybrid';
  const date = showPosted
    ? ({ label: postedAge(result.posted_at, result.first_seen, now), tone: 'posted' } as const)
    : rowDate(result.deadline, result.posted_at, now);
  const dateKey = useReaderKey();
  const closed = date?.tone === 'closed';
  const company = result.company || result.issuing_entity || '';
  const kind = kindMeta(result.kind);

  const body = (
    <>
      <span
        className="grid h-12 w-12 shrink-0 place-items-center rounded-leaf-sm bg-surface-muted text-lg font-bold text-brand-ink"
        aria-hidden="true"
      >
        {/* An informal ad may name no employer: the title's letter, not "?". */}
        {monogram(company || result.title)}
      </span>
      <span className="min-w-0">
        <span
          data-testid="job-row-title"
          className={clsx(
            'block break-words text-[1.0625rem] font-semibold leading-snug [overflow-wrap:anywhere] sm:text-lg',
            closed
              ? 'text-secondary'
              : 'text-main group-hover:text-brand-ink group-hover:underline group-hover:underline-offset-[3px]'
          )}
        >
          {displayTitle(result.title)}
        </span>
        <span className="mt-0.5 block break-words text-sm text-secondary [overflow-wrap:anywhere]">
          {company}
          {/* A space, not only a margin, so the link's name reads "Acme Scholarship". */}
          {showKind && result.kind && result.kind !== 'job' && (
            <>
              {' '}
              <span className="tag-brand ml-1 align-middle capitalize">{kind.singular}</span>
            </>
          )}
        </span>
        {money && <span className="tag-pay mt-1.5">{money}</span>}
      </span>
      <span className="col-start-2 flex flex-wrap gap-x-3 text-sm text-secondary sm:col-start-3 sm:block sm:text-right">
        {(place || remote) && (
          <span className="block font-semibold text-main sm:whitespace-nowrap">
            {place}
            {remote && (
              <span className="font-normal text-secondary">
                {place ? ' · ' : ''}
                {remoteTypeLabel(result.remote_type)}
              </span>
            )}
          </span>
        )}
        {date && (
          <span
            key={dateKey}
            suppressHydrationWarning
            className={clsx(
              'block sm:whitespace-nowrap',
              date.tone === 'urgent' && 'font-semibold text-warning-ink',
              date.tone === 'closed' && 'font-semibold'
            )}
          >
            <time
              suppressHydrationWarning
              dateTime={(date.tone === 'posted' ? result.posted_at : result.deadline) ?? undefined}
              data-date-source={date.tone === 'posted' ? 'posted' : 'deadline'}
            >
              {date.label}
            </time>
          </span>
        )}
      </span>
    </>
  );

  const grid =
    'grid grid-cols-[3rem_minmax(0,1fr)] items-start gap-x-4 gap-y-1 py-5 sm:grid-cols-[3rem_minmax(0,1fr)_auto]';

  return (
    <li className={clsx('border-b border-muted last:border-b-0', closed && 'opacity-75')}>
      {href ? (
        <a href={href} className={clsx(grid, 'group rounded-lg outline-offset-[-3px]')}>
          {body}
        </a>
      ) : (
        <div className={grid}>{body}</div>
      )}
    </li>
  );
}
