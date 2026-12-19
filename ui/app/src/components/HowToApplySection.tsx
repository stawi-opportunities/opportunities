import { useQuery } from '@tanstack/react-query';
import { fetchApplyDetails } from '@/api/candidates';
import { useAuth } from '@/providers/AuthProvider';
import { useSubscription } from '@/hooks/useSubscription';
import { useI18n } from '@/i18n/I18nProvider';

/**
 * Paywalled "How to apply" block.
 *
 * Public snapshots only expose `has_how_to_apply`. Subscribers fetch the
 * Markdown body via GET /matching/me/opportunities/{id}/apply; everyone
 * else sees a subscribe/login CTA so the instructions never ship in the
 * public HTML or JSON.
 *
 * Refetches every 30 s while loading so content appears automatically
 * once the async backfill completes.
 */
export default function HowToApplySection({
  opportunityId,
  slug,
  hasHowToApply,
}: {
  opportunityId: string;
  slug: string;
  hasHowToApply?: boolean;
}) {
  const { t } = useI18n();
  const { hasSession } = useAuth();
  const authed = hasSession;
  const sub = useSubscription();
  const st = sub.data?.status;
  const active = st === 'active' || st === 'trial';

  const q = useQuery({
    queryKey: ['apply-details', opportunityId || slug],
    queryFn: () => fetchApplyDetails(opportunityId || slug),
    enabled: !!hasHowToApply && authed && active,
    staleTime: 5 * 60_000,
    refetchInterval: (query) =>
      query.state.data?.how_to_apply || query.state.data?.ended ? false : 30_000,
  });

  if (!hasHowToApply) return null;

  const body = q.data?.how_to_apply?.trim();
  const locked = !authed || !active || q.data?.locked;

  return (
    <section
      className="mt-10 rounded-lg border border-muted bg-surface-muted p-5"
      aria-labelledby="how-to-apply-heading"
    >
      <h2 id="how-to-apply-heading" className="text-lg font-semibold text-main">
        {t('job.howToApply')}
      </h2>

      {locked ? (
        <div className="mt-3 space-y-3">
          <p className="text-sm text-secondary">{t('job.howToApplyLocked')}</p>
          <div className="flex flex-wrap gap-2">
            {!authed ? (
              <a
                href={`/login/?next=${encodeURIComponent(
                  typeof window === 'undefined' ? '/' : window.location.pathname
                )}`}
                className="btn-primary text-sm"
              >
                {t('nav.signIn')}
              </a>
            ) : null}
            {/* Signed in: straight to Starter checkout (the same link the
                free teaser uses); signed out: the plans first. */}
            <a
              href={authed ? '/dashboard/?renew=starter#billing' : '/pricing/'}
              className="btn-primary text-sm"
            >
              {t('cta.subscribe')}
            </a>
          </div>
        </div>
      ) : q.isLoading ? (
        <p className="mt-3 text-sm text-secondary">{t('common.loading')}</p>
      ) : q.isError ? (
        <div className="mt-3 space-y-2">
          <p className="text-sm text-danger-ink">{t('howToApply.fetchError')}</p>
          <button type="button" onClick={() => q.refetch()} className="btn-primary px-4">
            {t('howToApply.retry')}
          </button>
        </div>
      ) : q.data?.ended ? (
        <p className="mt-3 text-sm text-secondary">{t('howToApply.ended')}</p>
      ) : body ? (
        <div className="prose-job mt-3 whitespace-pre-line text-sm">{body}</div>
      ) : (
        <p className="mt-3 text-sm text-secondary">{t('job.howToApplyEmpty')}</p>
      )}
    </section>
  );
}
