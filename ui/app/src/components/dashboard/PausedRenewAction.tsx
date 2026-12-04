import { useQueryClient } from '@tanstack/react-query';
import { Button } from '@/components/ui/Button';
import { usePausedRenewal } from '@/hooks/usePausedRenewal';
import { QUERY_KEYS } from '@/constants/queryKeys';
import { useI18n } from '@/i18n/I18nProvider';

/**
 * "Renew" for a paused monthly plan: pays the outstanding renewal (POST
 * /billing/renew, then its pay page), and says what happened when the page
 * is not opened (restored, waiting phone request, nothing to pay yet,
 * ended). A restored or ended plan refetches the subscription.
 */
export function PausedRenewAction() {
  const queryClient = useQueryClient();
  const { state, renew } = usePausedRenewal(
    () => void queryClient.invalidateQueries({ queryKey: QUERY_KEYS.SUBSCRIPTION })
  );
  const { t } = useI18n();
  const busy = state.kind === 'starting';
  return (
    <div>
      <Button
        size="sm"
        onClick={() => void renew()}
        loading={busy}
        disabled={busy}
        data-testid="renew-paused"
      >
        {busy ? t('dash.renewOpening') : t('dash.renewNow')}
      </Button>
      {state.kind === 'error' && (
        <p className="callout-danger mt-3" role="alert">
          {t(state.message)}
        </p>
      )}
      {state.kind === 'done' && (
        <p className="callout mt-3" role="status">
          {t(state.message)}
        </p>
      )}
    </div>
  );
}
