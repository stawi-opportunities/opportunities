import { useI18n } from '@/i18n/I18nProvider';

/**
 * Free-tier lock: stands in for the matches an unpaid user cannot see yet.
 * Placeholder rows only (no titles or companies reach the DOM), then the
 * upgrade prompt. Structure only; the redesign styles it.
 */
export function LockedMatches({ count }: { count: number }) {
  const { t } = useI18n();
  const rows = Math.min(count, 3);
  const title =
    count === 1 ? t('free.lockedTitleOne') : t('free.lockedTitle').replace('{n}', String(count));
  return (
    <section
      aria-labelledby="locked-matches-title"
      data-testid="locked-matches"
      className="relative overflow-hidden rounded-lg border border-muted bg-surface"
    >
      <ul aria-hidden="true" className="divide-y divide-muted">
        {Array.from({ length: rows }).map((_, i) => (
          <li key={i} className="flex items-center gap-3 p-4">
            <span className="h-10 w-10 shrink-0 rounded bg-surface-muted" />
            <span className="flex-1 space-y-2">
              <span className="block h-3 w-2/3 rounded bg-surface-muted" />
              <span className="block h-3 w-1/3 rounded bg-surface-muted" />
            </span>
            <svg className="h-4 w-4 text-secondary" viewBox="0 0 20 20" fill="currentColor">
              <path
                fillRule="evenodd"
                d="M10 1a4.5 4.5 0 00-4.5 4.5V9H5a2 2 0 00-2 2v6a2 2 0 002 2h10a2 2 0 002-2v-6a2 2 0 00-2-2h-.5V5.5A4.5 4.5 0 0010 1zm3 8V5.5a3 3 0 10-6 0V9h6z"
                clipRule="evenodd"
              />
            </svg>
          </li>
        ))}
      </ul>
      <div className="border-t border-muted p-5 text-center">
        <h3 id="locked-matches-title" className="text-base font-semibold text-main">
          {title}
        </h3>
        <p className="mx-auto mt-1 max-w-md text-sm text-secondary">{t('free.lockedBody')}</p>
        <a href="/pricing/" className="btn-primary mt-4">
          {t('free.upgrade')}
        </a>
      </div>
    </section>
  );
}
