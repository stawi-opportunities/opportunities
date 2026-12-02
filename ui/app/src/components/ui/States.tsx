import type { ReactNode } from 'react';
import clsx from 'clsx';

interface StateProps {
  title: string;
  children?: ReactNode;
  /** One clear next step (a Button or link). */
  action?: ReactNode;
  className?: string;
}

/** Nothing to show yet, or filtered to zero. Says what happened and offers one way on. */
export function EmptyState({ title, children, action, className }: StateProps) {
  return (
    <div
      className={clsx('well flex flex-col items-start gap-3 py-8 sm:py-10', className)}
      role="status"
    >
      <h2 className="text-xl font-bold">{title}</h2>
      {children && <div className="max-w-prose text-secondary">{children}</div>}
      {action && <div className="mt-2 flex flex-wrap gap-3">{action}</div>}
    </div>
  );
}

/** Something failed. Plain cause and a retry; never a raw error message. */
export function ErrorState({ title, children, action, className }: StateProps) {
  return (
    <div
      className={clsx(
        'flex flex-col items-start gap-3 rounded-xl bg-danger-soft px-5 py-6 sm:px-6',
        className
      )}
      role="alert"
    >
      <h2 className="text-lg font-bold text-danger-ink">{title}</h2>
      {children && <div className="max-w-prose text-main">{children}</div>}
      {action && <div className="mt-1 flex flex-wrap gap-3">{action}</div>}
    </div>
  );
}

/** Placeholder rows shaped like ListingRow, so the list does not jump when data lands. */
export function SkeletonRows({
  count = 6,
  label = 'Loading jobs',
}: {
  count?: number;
  label?: string;
}) {
  return (
    <ul className="list-rows" aria-busy="true" aria-label={label}>
      {Array.from({ length: count }, (_, i) => (
        <li key={i} className="flex gap-4 py-5" aria-hidden="true">
          <span className="skeleton h-12 w-12 shrink-0 rounded-leaf-sm" />
          <span className="flex flex-1 flex-col gap-2.5 pt-1">
            <span className="skeleton h-4 w-3/5" />
            <span className="skeleton h-3.5 w-2/5" />
          </span>
          <span className="skeleton hidden h-3.5 w-20 sm:block" />
        </li>
      ))}
    </ul>
  );
}
