import type { ReactNode } from 'react';

export interface BigChoiceOption<V extends string> {
  value: V;
  label: string;
  /** Second line (a Kiswahili name, a hint). */
  sub?: string;
  /** Language of the second line, when it is not English. */
  subLang?: string;
  /** Decorative picture; the label carries the meaning. */
  icon?: ReactNode;
}

/**
 * One question's answers as large buttons, one per row, built for a cheap
 * phone: a 56 px tap target, a picture, the answer in plain words. A tap
 * answers the question (`onPick`); the answer given before shows as pressed
 * when the seeker comes back to the screen.
 */
export function BigChoice<V extends string>({
  options,
  value,
  onPick,
  label,
  testId,
}: {
  options: readonly BigChoiceOption<V>[];
  value: V | '';
  onPick: (value: V) => void;
  /** Accessible name of the group: the question. */
  label: string;
  testId?: string;
}) {
  return (
    <ul className="flex flex-col gap-3" aria-label={label} data-testid={testId}>
      {options.map((o) => {
        const on = value === o.value;
        return (
          <li key={o.value}>
            <button
              type="button"
              aria-pressed={on}
              data-choice={o.value}
              onClick={() => onPick(o.value)}
              className={`flex min-h-[3.5rem] w-full items-center gap-4 rounded-2xl border-2 px-4 py-3 text-left transition-colors focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-focus ${
                on
                  ? 'border-brand bg-brand-soft'
                  : 'border-muted bg-surface hover:border-muted-strong active:bg-surface-muted'
              }`}
            >
              {o.icon && (
                <span aria-hidden="true" className="shrink-0 text-3xl leading-none">
                  {o.icon}
                </span>
              )}
              <span className="min-w-0 flex-1">
                <span className="block text-lg font-semibold leading-snug text-main">
                  {o.label}
                </span>
                {o.sub && (
                  <span className="block text-sm leading-tight text-secondary" lang={o.subLang}>
                    {o.sub}
                  </span>
                )}
              </span>
              {on && (
                <span aria-hidden="true" className="shrink-0 text-xl font-bold text-brand-ink">
                  ✓
                </span>
              )}
            </button>
          </li>
        );
      })}
    </ul>
  );
}
