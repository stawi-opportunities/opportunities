import type { StringKey } from '@/i18n/strings';
import type { OpportunityFilter } from '@/api/candidates';

interface Props {
  filter: OpportunityFilter;
  t: (k: StringKey, fallback?: string) => string;
  /** Switch the feed to the "all" filter (the feed owns that state). */
  onShowAll?: () => void;
}

export function EmptyFeedState({ filter, t, onShowAll }: Props) {
  const showTryAll = filter !== 'all';

  return (
    <div className="rounded-lg border border-muted bg-surface p-6 text-center">
      <svg
        className="mx-auto h-24 w-24 text-secondary"
        fill="none"
        stroke="currentColor"
        viewBox="0 0 120 120"
        aria-hidden="true"
      >
        <circle cx="60" cy="40" r="16" strokeWidth="2" />
        <path d="M30 90c0-16.6 13.4-30 30-30s30 13.4 30 30" strokeWidth="2" strokeLinecap="round" />
        <rect x="44" y="72" width="32" height="20" rx="3" strokeWidth="1.5" strokeDasharray="3 2" />
      </svg>

      <h3 className="mt-4 text-base font-semibold text-main">{t('dash.emptyFeedTitle')}</h3>
      <p className="mt-1 text-sm text-secondary">{t('dash.emptyFeedHint')}</p>

      {showTryAll && (
        <p className="mt-2 text-xs text-secondary">
          <a
            href="/dashboard/#matches"
            onClick={(e) => {
              if (!onShowAll) return;
              e.preventDefault();
              onShowAll();
            }}
            className="font-medium text-brand-ink hover:text-brand-ink"
          >
            {t('feed.tryAllFilter')}
          </a>
          {' · '}
          <a href="/dashboard/#matches" className="font-medium text-brand-ink hover:text-brand-ink">
            Find matches now
          </a>
        </p>
      )}

      <div className="mt-6 grid gap-3 sm:grid-cols-3">
        <a
          href="/dashboard/#cv"
          onClick={(e) => {
            e.preventDefault();
            window.location.hash = 'cv';
          }}
          className="rounded-lg border border-muted p-4 text-left transition-colors hover:border-brand/40 hover:bg-surface-hover"
        >
          <div className="flex h-8 w-8 items-center justify-center rounded-full bg-info-soft text-brand-ink">
            <svg className="h-4 w-4" fill="none" stroke="currentColor" viewBox="0 0 24 24">
              <path
                strokeLinecap="round"
                strokeLinejoin="round"
                strokeWidth="2"
                d="M16 7a4 4 0 11-8 0 4 4 0 018 0zM12 14a7 7 0 00-7 7h14a7 7 0 00-7-7z"
              />
            </svg>
          </div>
          <p className="mt-2 text-sm font-medium text-main">{t('dash.emptyFeedCompleteProfile')}</p>
          <p className="mt-0.5 text-xs text-secondary">
            Manage your resume and profile on the CV tab — matching stays on this page.
          </p>
        </a>

        <a
          href="/dashboard/#cv"
          onClick={(e) => {
            e.preventDefault();
            window.location.hash = 'cv';
          }}
          className="rounded-lg border border-muted p-4 text-left transition-colors hover:border-brand/40 hover:bg-surface-hover"
        >
          <div className="flex h-8 w-8 items-center justify-center rounded-full bg-success-soft text-success-ink">
            <svg className="h-4 w-4" fill="none" stroke="currentColor" viewBox="0 0 24 24">
              <path
                strokeLinecap="round"
                strokeLinejoin="round"
                strokeWidth="2"
                d="M10.325 4.317c.426-1.756 2.924-1.756 3.35 0a1.724 1.724 0 002.573 1.066c1.543-.94 3.31.826 2.37 2.37a1.724 1.724 0 001.066 2.573c1.756.426 1.756 2.924 0 3.35a1.724 1.724 0 00-1.066 2.573c.94 1.543-.826 3.31-2.37 2.37a1.724 1.724 0 00-2.573 1.066c-.426 1.756-2.924 1.756-3.35 0a1.724 1.724 0 00-2.573-1.066c-1.543.94-3.31-.826-2.37-2.37a1.724 1.724 0 00-1.066-2.573c-1.756-.426-1.756-2.924 0-3.35a1.724 1.724 0 001.066-2.573c-.94-1.543.826-3.31 2.37-2.37.996.608 2.296.07 2.572-1.065z"
              />
              <path
                strokeLinecap="round"
                strokeLinejoin="round"
                strokeWidth="2"
                d="M15 12a3 3 0 11-6 0 3 3 0 016 0z"
              />
            </svg>
          </div>
          <p className="mt-2 text-sm font-medium text-main">{t('dash.emptyFeedSetPreferences')}</p>
          <p className="mt-0.5 text-xs text-secondary">{t('dash.matchPreferencesHint')}</p>
        </a>

        <a
          href="/jobs/"
          className="rounded-lg border border-muted p-4 text-left transition-colors hover:border-brand/40 hover:bg-surface-hover"
        >
          <div className="flex h-8 w-8 items-center justify-center rounded-full bg-info-soft text-info-ink">
            <svg className="h-4 w-4" fill="none" stroke="currentColor" viewBox="0 0 24 24">
              <path
                strokeLinecap="round"
                strokeLinejoin="round"
                strokeWidth="2"
                d="M21 21l-6-6m2-5a7 7 0 11-14 0 7 7 0 0114 0z"
              />
            </svg>
          </div>
          <p className="mt-2 text-sm font-medium text-main">{t('dash.emptyFeedBrowseAll')}</p>
          <p className="mt-0.5 text-xs text-secondary">{t('cta.browseAll')}</p>
        </a>
      </div>
    </div>
  );
}
