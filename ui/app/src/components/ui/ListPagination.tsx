/**
 * Previous / "Page 2 of 9" / Next over the API's keyset cursors. Both are
 * real links (?cursor=…&page=N) so crawlers and "open in new tab" work; a
 * plain click is handled in place. Cursors are opaque: no page can be
 * jumped to that the API has not handed a cursor for.
 */
import type { MouseEvent } from 'react';
import clsx from 'clsx';

export interface ListPaginationProps {
  /** 1-based page index. */
  page: number;
  totalPages: number;
  prevHref?: string;
  nextHref?: string;
  onPrev: () => void;
  onNext: () => void;
  className?: string;
}

export function ListPagination({
  page,
  totalPages,
  prevHref,
  nextHref,
  onPrev,
  onNext,
  className,
}: ListPaginationProps) {
  if (!prevHref && !nextHref) return null;
  const plain = (fn: () => void) => (e: MouseEvent<HTMLAnchorElement>) => {
    if (e.metaKey || e.ctrlKey || e.shiftKey || e.button !== 0) return;
    e.preventDefault();
    fn();
  };
  return (
    <nav
      className={clsx('flex items-center justify-between gap-3', className)}
      aria-label="Pagination"
    >
      {prevHref ? (
        <a
          href={prevHref}
          onClick={plain(onPrev)}
          className="btn-secondary btn-sm"
          aria-label="Previous page"
        >
          Previous
        </a>
      ) : (
        <span className="btn-secondary btn-sm invisible" aria-hidden="true">
          Previous
        </span>
      )}
      <p className="text-sm tabular-nums text-secondary" data-testid="page-of">
        Page <span className="font-semibold text-main">{page.toLocaleString()}</span> of{' '}
        <span className="font-semibold text-main">{totalPages.toLocaleString()}</span>
      </p>
      {nextHref ? (
        <a
          href={nextHref}
          onClick={plain(onNext)}
          className="btn-secondary btn-sm"
          aria-label="Next page"
        >
          Next
        </a>
      ) : (
        <span className="btn-secondary btn-sm invisible" aria-hidden="true">
          Next
        </span>
      )}
    </nav>
  );
}
