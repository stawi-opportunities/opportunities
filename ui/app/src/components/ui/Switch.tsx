import { useId } from 'react';
import clsx from 'clsx';

interface SwitchRowProps {
  label: string;
  hint?: string;
  checked: boolean;
  onChange: (checked: boolean) => void;
  disabled?: boolean;
  /** Optional icon or mark shown before the label. */
  leading?: React.ReactNode;
}

/**
 * An on/off setting: a labelled `role="switch"` button with its hint as the
 * accessible description, a 44px tap target and a visible focus ring. The
 * whole row's text is the label; the switch sits on the right.
 */
export function SwitchRow({ label, hint, checked, onChange, disabled, leading }: SwitchRowProps) {
  const id = useId();
  const labelId = `${id}-label`;
  const hintId = `${id}-hint`;
  return (
    <div className="flex items-center justify-between gap-4">
      <div className="flex min-w-0 items-start gap-3">
        {leading}
        <div className="min-w-0">
          <p id={labelId} className="text-sm font-medium text-main">
            {label}
          </p>
          {hint && (
            <p id={hintId} className="mt-0.5 text-xs text-secondary">
              {hint}
            </p>
          )}
        </div>
      </div>
      <button
        type="button"
        role="switch"
        aria-checked={checked}
        aria-labelledby={labelId}
        aria-describedby={hint ? hintId : undefined}
        disabled={disabled}
        onClick={() => onChange(!checked)}
        className="group grid h-11 w-14 shrink-0 place-items-center rounded-full focus:outline-none focus-visible:ring-2 focus-visible:ring-focus focus-visible:ring-offset-2 focus-visible:ring-offset-page disabled:cursor-not-allowed disabled:opacity-50"
      >
        <span
          aria-hidden="true"
          className={clsx(
            'relative block h-6 w-11 rounded-full transition-colors',
            checked ? 'bg-brand' : 'bg-muted-strong'
          )}
        >
          <span
            className={clsx(
              'absolute left-0.5 top-0.5 h-5 w-5 rounded-full bg-white shadow transition-transform motion-reduce:transition-none',
              checked && 'translate-x-5'
            )}
          />
        </span>
      </button>
    </div>
  );
}
