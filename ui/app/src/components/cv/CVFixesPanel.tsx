import { useEffect, useState } from 'react';
import { fetchCVFixes, type CVFix, type CVFixes } from '@/api/cvFixes';

const PENDING_TRIES = 12;
const PENDING_EVERY_MS = 10_000;

const IMPACT: Record<string, { label: string; className: string }> = {
  high: { label: 'Do this first', className: 'bg-brand-soft text-brand-ink' },
  medium: { label: 'Worth doing', className: 'bg-warning-soft text-warning-ink' },
  low: { label: 'Small touch', className: 'bg-surface-muted text-secondary' },
};

/**
 * "Make your CV stronger": the priority fixes worked out from the seeker's
 * latest CV. Absent when there are none (no CV yet, still being read, or
 * nothing to fix). The server decides what a free seeker sees: the first
 * fix in full and only the count of the rest.
 */
export function CVFixesPanel({ refreshKey }: { refreshKey?: unknown }) {
  const [data, setData] = useState<CVFixes | null>(null);

  useEffect(() => {
    let live = true;
    let timer: ReturnType<typeof setTimeout> | undefined;
    // The fixes follow the CV's reading by a little while: ask again while
    // the server says they are on the way, a few times, then stop.
    const load = (attempt: number) => {
      void fetchCVFixes().then((d) => {
        if (!live) return;
        setData(d);
        if (d?.pending && attempt < PENDING_TRIES) {
          timer = setTimeout(() => load(attempt + 1), PENDING_EVERY_MS);
        }
      });
    };
    load(0);
    return () => {
      live = false;
      if (timer) clearTimeout(timer);
    };
  }, [refreshKey]);

  if (!data?.present || data.fixes.length === 0) return null;
  const locked = data.paid ? 0 : data.locked_count;

  return (
    <section
      data-testid="cv-fixes"
      aria-labelledby="cv-fixes-h"
      className="rounded-xl border border-muted bg-surface p-4 shadow-[var(--shadow-soft)] sm:p-5"
    >
      <header className="mb-4 border-b border-muted pb-4">
        <h2 id="cv-fixes-h" className="text-base font-semibold tracking-tight text-main">
          Make your CV stronger
        </h2>
        <p className="mt-1 max-w-2xl text-sm leading-relaxed text-secondary">
          We read your CV and found {data.total === 1 ? 'one change' : `${data.total} changes`} that
          would help employers pick you. Start at the top.
        </p>
      </header>

      <ol className="space-y-3">
        {data.fixes.map((f, i) => (
          <FixItem key={f.id || i} fix={f} n={i + 1} />
        ))}
      </ol>

      {locked > 0 && (
        <div
          data-testid="cv-fixes-locked"
          className="mt-3 flex flex-col gap-3 rounded-lg border border-dashed border-muted-strong bg-surface-muted px-4 py-4 sm:flex-row sm:items-center sm:justify-between"
        >
          <div className="min-w-0">
            <p className="text-sm font-semibold text-main">
              {locked} more {locked === 1 ? 'fix' : 'fixes'} for your CV
            </p>
            <p className="mt-0.5 text-sm text-secondary">
              Subscribe to see {data.total === 2 ? 'both' : `all ${data.total}`}, with the reason
              for each and what to change.
            </p>
          </div>
          <a
            href="/pricing/"
            className="inline-flex min-h-[44px] shrink-0 items-center justify-center rounded-lg border border-brand px-4 text-sm font-semibold text-brand-ink transition-colors hover:bg-brand-soft focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[rgb(var(--sw-focus))]"
          >
            See plans
          </a>
        </div>
      )}
    </section>
  );
}

function FixItem({ fix, n }: { fix: CVFix; n: number }) {
  const impact = IMPACT[fix.impact ?? ''];
  const titleId = `cv-fix-${n}`;
  const numberId = `cv-fix-${n}-n`;
  return (
    <li
      aria-labelledby={`${numberId} ${titleId}`}
      className="rounded-lg border border-muted px-4 py-3"
    >
      <div className="flex items-start gap-3">
        <span id={numberId} className="sr-only">{`Fix ${n}`}</span>
        <span
          aria-hidden="true"
          className="mt-0.5 flex h-6 w-6 shrink-0 items-center justify-center rounded-full bg-inverse text-xs font-bold text-inverse-on"
        >
          {n}
        </span>
        <div className="min-w-0 flex-1">
          <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
            <h3 id={titleId} className="text-sm font-semibold text-main">
              {fix.title}
            </h3>
            {impact && (
              <span className={`rounded-full px-2 py-0.5 text-xs font-medium ${impact.className}`}>
                {impact.label}
              </span>
            )}
          </div>
          {fix.why && <p className="mt-1 text-sm leading-relaxed text-secondary">{fix.why}</p>}
          {fix.suggestions && fix.suggestions.length > 0 && (
            <div className="mt-2">
              <p className="text-xs font-medium text-secondary">Use only what is true for you</p>
              <ul className="mt-1 flex flex-wrap gap-1.5">
                {fix.suggestions.map((s) => (
                  <li
                    key={s}
                    className="rounded-full bg-brand-soft px-2.5 py-0.5 text-xs text-brand-ink"
                  >
                    {s}
                  </li>
                ))}
              </ul>
            </div>
          )}
          {fix.rewrite && (
            <figure className="mt-2">
              <figcaption className="text-xs font-medium text-secondary">
                Try this wording
              </figcaption>
              <blockquote className="mt-1 border-l-2 border-brand pl-3 text-sm text-main">
                {fix.rewrite}
              </blockquote>
            </figure>
          )}
        </div>
      </div>
    </li>
  );
}
