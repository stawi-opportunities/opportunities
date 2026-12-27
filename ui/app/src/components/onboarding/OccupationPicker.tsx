import { OCCUPATIONS, spokenLanguages, type Occupation } from '@/onboarding/basics';
import { baseTag } from '@/utils/locale';
import { useVisitorCountry } from '@/utils/visitorCountry';

/**
 * The one-tap occupation grid (the Kiswahili name under the English one for a
 * visitor who speaks it), shared by onboarding (several picks: the work a seeker wants) and the
 * post-a-job form (one pick: the job being offered). The parent owns the
 * selection and any limit; a tap only reports which occupation it was.
 */
export function OccupationPicker({
  selected,
  onToggle,
  label,
  mode = 'multi',
  occupations = OCCUPATIONS,
  showIcons = true,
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
  /** A picture on each tile (onboarding); off where space is tight. */
  showIcons?: boolean;
}) {
  const single = mode === 'single';
  const visitor = useVisitorCountry();
  const swahili =
    spokenLanguages(visitor).includes('sw') || navigator.languages.some((l) => baseTag(l) === 'sw');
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
              className={`flex w-full items-center gap-2 rounded-xl ${showIcons ? 'min-h-[3.5rem]' : 'min-h-[3.25rem]'} border-[1.5px] px-3 py-2 text-left transition-colors ${
                on
                  ? 'border-brand bg-brand-soft'
                  : 'border-muted bg-surface active:bg-surface-muted'
              }`}
            >
              {showIcons && (
                <span aria-hidden="true" className="shrink-0 text-2xl leading-none">
                  {o.icon}
                </span>
              )}
              <span className="flex min-w-0 flex-1 flex-col">
                <span className="flex w-full items-center justify-between gap-1 font-semibold leading-tight text-main">
                  {o.label}
                  {on && (
                    <span aria-hidden="true" className="text-brand-ink">
                      ✓
                    </span>
                  )}
                </span>
                {swahili && (
                  <span className="text-xs leading-tight text-secondary" lang="sw">
                    {o.sw}
                  </span>
                )}
              </span>
            </button>
          </li>
        );
      })}
    </ul>
  );
}
