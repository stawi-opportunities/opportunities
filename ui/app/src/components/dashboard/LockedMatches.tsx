import { Button } from '@/components/ui/Button';

/**
 * Free-tier preview of the matches beyond the free shortlist. It renders
 * placeholder shapes only: the locked jobs' titles and employers are never
 * put in the page, so nothing readable sits under the blur.
 */
export function LockedMatches({
  count,
  onUpgrade,
}: {
  /** locked_count from the matching API (already capped by the server). */
  count: number;
  onUpgrade?: () => void;
}) {
  if (count <= 0) return null;
  const label = String(count);
  const one = count === 1;
  return (
    <section
      aria-labelledby="locked-matches-h"
      data-testid="locked-matches"
      className="grid overflow-hidden rounded-xl border border-muted bg-surface"
    >
      {/* List and prompt share one grid cell: the section is as tall as the
          taller of the two, so a short list (1-2 locked) never clips the prompt. */}
      <ul aria-hidden="true" className="pointer-events-none select-none blur-[3px] [grid-area:1/1]">
        {Array.from({ length: count }, (_, i) => (
          <li
            key={i}
            data-testid="locked-match"
            className="flex items-center gap-4 border-b border-muted px-4 py-5 last:border-b-0 sm:px-5"
          >
            <span className="h-11 w-11 shrink-0 rounded-leaf-sm bg-surface-muted" />
            <span className="flex flex-1 flex-col gap-2">
              <span
                className="h-3.5 rounded-full bg-muted-strong/60"
                style={{ width: `${70 - (i % 3) * 12}%` }}
              />
              <span className="h-3 w-2/5 rounded-full bg-surface-hover" />
            </span>
            <span className="hidden h-6 w-14 rounded-full bg-brand-soft sm:block" />
          </li>
        ))}
      </ul>
      <div className="relative z-10 flex items-end justify-center bg-gradient-to-b from-surface/20 to-surface/70 p-4 [grid-area:1/1] sm:items-center">
        <div className="max-w-sm rounded-xl bg-surface px-5 py-5 text-center shadow-pop">
          <h3 id="locked-matches-h" className="text-xl font-bold">
            {label} more {one ? 'job matches' : 'jobs match'} your CV
          </h3>
          <p className="mt-2 text-sm text-secondary">
            Free shows your top matches and why they fit. Starter unlocks every match, with a fit
            score and the steps to apply, and alerts you the day new matches appear instead of 2
            days later.
          </p>
          {onUpgrade ? (
            <Button className="mt-4" onClick={onUpgrade}>
              Unlock all my matches
            </Button>
          ) : (
            <Button as="a" href="/pricing/" className="mt-4">
              Unlock all my matches
            </Button>
          )}
        </div>
      </div>
    </section>
  );
}
