import { OCCUPATIONS, type Occupation } from '@/onboarding/basics';

/**
 * The one-tap occupation grid (English name, Kiswahili name under it),
 * shared by onboarding (several picks: the work a seeker wants) and the
 * post-a-job form (one pick: the job being offered). The parent owns the
 * selection and any limit; a tap only reports which occupation it was.
 */
export function OccupationPicker({
  selected,
  onToggle,
  label,
  mode = 'multi',
  occupations = OCCUPATIONS,
}: {
  /** Labels currently picked. */
  selected: readonly string[];
  onToggle: (label: string) => void;
  /** Accessible name of the list (the question it answers). */
  label: string;
  /**
   * multi: toggle buttons (aria-pressed). single: a radio group, so screen
   * readers announce "1 of 24, selected".
   */
  mode?: 'multi' | 'single';
  occupations?: readonly Occupation[];
}) {
  const single = mode === 'single';
  return (
    <ul
      className="grid grid-cols-2 gap-2 sm:grid-cols-3"
      aria-label={label}
      role={single ? 'radiogroup' : undefined}
    >
      {occupations.map((o) => {
        const on = selected.includes(o.label);
        return (
          <li key={o.label} role={single ? 'none' : undefined}>
            <button
              type="button"
              role={single ? 'radio' : undefined}
              aria-checked={single ? on : undefined}
              aria-pressed={single ? undefined : on}
              data-occupation={o.label}
              onClick={() => onToggle(o.label)}
              className={`flex min-h-[3.25rem] w-full flex-col items-start justify-center rounded-xl border-[1.5px] px-3 py-2 text-left transition-colors ${
                on
                  ? 'border-brand bg-brand-soft'
                  : 'border-muted bg-surface active:bg-surface-muted'
              }`}
            >
              <span className="flex w-full items-center justify-between gap-1 font-semibold leading-tight text-main">
                {o.label}
                {on && (
                  <span aria-hidden="true" className="text-brand-ink">
                    ✓
                  </span>
                )}
              </span>
              <span className="text-xs leading-tight text-secondary" lang="sw">
                {o.sw}
              </span>
            </button>
          </li>
        );
      })}
    </ul>
  );
}
