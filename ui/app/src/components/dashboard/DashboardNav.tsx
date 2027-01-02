import { useRef, type KeyboardEvent, type ReactElement } from 'react';
import clsx from 'clsx';
import { useI18n } from '@/i18n/I18nProvider';
import type { StringKey } from '@/i18n/strings';

export type SectionId =
  | 'matches'
  | 'cv'
  | 'saved'
  | 'applications'
  | 'settings'
  /** @deprecated legacy hashes, canonicalised by the dashboard */
  | 'feed'
  | 'tools'
  | 'preferences'
  | 'billing'
  | 'overview';

export type CanonicalSection = 'matches' | 'saved' | 'applications' | 'cv' | 'settings';

const icon = (d: string): ReactElement => (
  <svg
    className="h-5 w-5 shrink-0"
    fill="none"
    viewBox="0 0 24 24"
    strokeWidth={1.75}
    stroke="currentColor"
    aria-hidden="true"
  >
    <path strokeLinecap="round" strokeLinejoin="round" d={d} />
  </svg>
);

export const SECTIONS: { id: CanonicalSection; label: string; icon: ReactElement }[] = [
  {
    id: 'matches',
    label: 'Shortlist',
    icon: icon('M12 3l2.6 5.3 5.9.9-4.3 4.1 1 5.8L12 16.4 6.8 19.1l1-5.8L3.5 9.2l5.9-.9L12 3Z'),
  },
  {
    id: 'saved',
    label: 'Saved',
    icon: icon(
      'M17.6 3.3c1.1.1 1.9 1.1 1.9 2.2V21L12 17.3 4.5 21V5.5c0-1.1.8-2.1 1.9-2.2a48.5 48.5 0 0 1 11.2 0Z'
    ),
  },
  {
    id: 'applications',
    label: 'Applications',
    icon: icon(
      'M9 12h6m-6 4h6M7 3.75h10A1.25 1.25 0 0 1 18.25 5v14A1.25 1.25 0 0 1 17 20.25H7A1.25 1.25 0 0 1 5.75 19V5A1.25 1.25 0 0 1 7 3.75ZM9 8h6'
    ),
  },
  {
    id: 'cv',
    label: 'CV and preferences',
    icon: icon('M15.75 6a3.75 3.75 0 1 1-7.5 0 3.75 3.75 0 0 1 7.5 0ZM4.5 20.1a7.5 7.5 0 0 1 15 0'),
  },
  {
    id: 'settings',
    label: 'Settings',
    icon: icon(
      'M10.3 4.3c.4-1.7 2.9-1.7 3.4 0a1.7 1.7 0 0 0 2.6 1.1c1.5-.9 3.3.8 2.3 2.3a1.7 1.7 0 0 0 1.1 2.6c1.7.4 1.7 2.9 0 3.4a1.7 1.7 0 0 0-1.1 2.6c.9 1.5-.8 3.3-2.3 2.3a1.7 1.7 0 0 0-2.6 1.1c-.4 1.7-2.9 1.7-3.4 0a1.7 1.7 0 0 0-2.6-1.1c-1.5.9-3.3-.8-2.3-2.3a1.7 1.7 0 0 0-1.1-2.6c-1.7-.4-1.7-2.9 0-3.4a1.7 1.7 0 0 0 1.1-2.6c-.9-1.5.8-3.3 2.3-2.3 1 .6 2.3.1 2.6-1.1ZM15 12a3 3 0 1 1-6 0 3 3 0 0 1 6 0Z'
    ),
  },
];

const SECTION_KEYS: Record<CanonicalSection, StringKey> = {
  matches: 'nav.shortlist',
  saved: 'nav.saved',
  applications: 'nav.applications',
  cv: 'nav.cvPreferences',
  settings: 'nav.settings',
};

export const tabId = (id: CanonicalSection) => `dash-tab-${id}`;
export const PANEL_ID = 'dash-panel';

/**
 * Dashboard sections as one tab list: a scrollable row of pills on phones and
 * tablets, a vertical list from lg. Arrow keys, Home and End move between
 * tabs (roving tabindex); the hash keeps the URL in sync.
 */
export function DashboardNav({
  active,
  onNavigate,
  orientation,
  badges = {},
}: {
  active: CanonicalSection;
  onNavigate: (id: CanonicalSection) => void;
  orientation: 'horizontal' | 'vertical';
  badges?: Partial<Record<CanonicalSection, number | null | undefined>>;
}) {
  const { t } = useI18n();
  const refs = useRef<(HTMLButtonElement | null)[]>([]);
  const vertical = orientation === 'vertical';

  function onKeyDown(e: KeyboardEvent<HTMLDivElement>) {
    const i = SECTIONS.findIndex((s) => s.id === active);
    const next = {
      ArrowRight: i + 1,
      ArrowDown: i + 1,
      ArrowLeft: i - 1,
      ArrowUp: i - 1,
      Home: 0,
      End: SECTIONS.length - 1,
    }[e.key];
    if (next === undefined) return;
    e.preventDefault();
    const n = (next + SECTIONS.length) % SECTIONS.length;
    onNavigate(SECTIONS[n]!.id);
    refs.current[n]?.focus();
  }

  return (
    <div
      role="tablist"
      aria-label={t('nav.dashboard')}
      aria-orientation={orientation}
      onKeyDown={onKeyDown}
      className={clsx(
        vertical
          ? 'flex flex-col gap-1'
          : '-mx-gutter flex gap-2 overflow-x-auto px-gutter pb-1 [scrollbar-width:none]'
      )}
    >
      {SECTIONS.map((s, i) => {
        const selected = s.id === active;
        const badge = badges[s.id];
        return (
          <button
            key={s.id}
            ref={(el) => {
              refs.current[i] = el;
            }}
            type="button"
            role="tab"
            id={tabId(s.id)}
            aria-selected={selected}
            aria-controls={PANEL_ID}
            tabIndex={selected ? 0 : -1}
            onClick={() => onNavigate(s.id)}
            className={clsx(
              'inline-flex shrink-0 items-center gap-2.5 font-semibold',
              vertical
                ? 'min-h-[48px] w-full rounded-full px-4 text-left'
                : 'min-h-[44px] rounded-full border-[1.5px] px-4 text-sm',
              selected
                ? vertical
                  ? 'bg-brand-soft text-brand-ink'
                  : 'border-brand bg-brand text-brand-on'
                : vertical
                  ? 'text-main hover:bg-surface-muted'
                  : 'border-muted bg-surface text-main hover:border-main'
            )}
          >
            {vertical && s.icon}
            <span className="whitespace-nowrap">{t(SECTION_KEYS[s.id])}</span>
            {badge != null && badge > 0 && (
              <span
                className={clsx(
                  'ml-auto rounded-full px-2 text-xs tabular-nums',
                  selected && !vertical ? 'bg-brand-deep text-white' : 'bg-surface-muted text-main'
                )}
              >
                {badge}
              </span>
            )}
          </button>
        );
      })}
    </div>
  );
}
