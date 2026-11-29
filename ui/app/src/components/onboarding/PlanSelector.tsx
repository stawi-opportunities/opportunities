import { useState } from 'react';
import { OFFERED_PLANS, type PlanId } from '@/utils/plans';
import type { StringKey } from '@/i18n/strings';

interface Props {
  value: PlanId;
  onChange: (id: PlanId) => void;
  t: (k: StringKey, fallback?: string) => string;
}

export function PlanSelector({ value, onChange, t }: Props) {
  const [expanded, setExpanded] = useState<PlanId | null>(null);

  return (
    <div className="grid gap-4 sm:grid-cols-2" role="radiogroup" aria-label="Plan">
      {OFFERED_PLANS.map((p) => {
        const on = value === p.id;
        const showAll = expanded === p.id;
        return (
          <div
            key={p.id}
            className={`relative flex flex-col rounded-lg border-2 p-5 transition-colors ${
              on
                ? 'border-brand bg-brand-soft shadow-sm'
                : 'border-muted bg-surface hover:border-muted-strong'
            }`}
          >
            {p.highlight && (
              <span className="absolute -top-2.5 right-3 rounded-full bg-brand px-2.5 py-0.5 text-xs font-semibold uppercase tracking-wide text-white">
                Full service
              </span>
            )}

            <button
              type="button"
              role="radio"
              aria-checked={on}
              onClick={() => onChange(p.id)}
              className="flex flex-col items-start gap-1 text-left"
            >
              <span className="text-sm font-semibold uppercase tracking-wider text-secondary">
                {p.name}
              </span>
              <span className="text-xl font-bold text-main">
                US${p.price}
                <span className="text-sm font-normal text-secondary">{t('dash.perMonth')}</span>
              </span>
              <span className="mt-1 text-sm text-secondary">{p.tagline}</span>
              {p.matchesPerWeek !== null ? (
                <span className="mt-1 text-xs text-secondary">
                  {t('onboard.matchesPerWeek').replace('{count}', String(p.matchesPerWeek))}
                </span>
              ) : (
                <span className="mt-1 text-xs font-medium text-brand-ink">
                  70%+ fit · unlimited feed
                </span>
              )}
              {p.meta.autoApply && (
                <span className="mt-1 text-xs font-medium text-brand-ink">
                  {t('onboard.includesAgent')}
                </span>
              )}
            </button>

            <div className="mt-3 flex-1">
              <button
                type="button"
                onClick={() => setExpanded(showAll ? null : p.id)}
                className="text-xs font-medium text-brand-ink hover:text-brand-ink"
              >
                {showAll
                  ? `${t('onboard.showLess')} ↑`
                  : `${p.features.length} ${t('onboard.features')} →`}
              </button>
              {showAll && (
                <ul className="mt-2 space-y-1">
                  {p.features.map((f) => (
                    <li key={f} className="flex items-start gap-1.5 text-xs text-secondary">
                      <svg
                        className="mt-0.5 h-3 w-3 shrink-0 text-success-ink"
                        fill="none"
                        stroke="currentColor"
                        viewBox="0 0 24 24"
                      >
                        <path
                          strokeLinecap="round"
                          strokeLinejoin="round"
                          strokeWidth="2"
                          d="M5 13l4 4L19 7"
                        />
                      </svg>
                      {f}
                    </li>
                  ))}
                </ul>
              )}
            </div>
          </div>
        );
      })}
    </div>
  );
}
