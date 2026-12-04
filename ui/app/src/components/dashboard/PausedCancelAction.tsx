import { useEffect, useRef, useState } from 'react';
import { Button } from '@/components/ui/Button';
import { cancelSubscription } from '@/api/billing';
import { useFocusTrap } from '@/hooks/useFocusTrap';
import { useI18n } from '@/i18n/I18nProvider';

type Step = 'closed' | 'confirm' | 'cancelling' | 'done' | 'error';

/**
 * "Cancel plan" for a paused monthly plan, behind a confirmation dialog.
 * POST /billing/cancel ends a paused plan now: billing voids its renewal,
 * nothing is charged, and a new plan can be bought any time. `onCancelled`
 * refetches the subscription once the dialog is closed (or at once when the
 * plan had already ended). The dialog cannot be closed while the request
 * is in flight.
 */
export function PausedCancelAction({ onCancelled }: { onCancelled?: () => void }) {
  const { t } = useI18n();
  const [step, setStep] = useState<Step>('closed');

  const close = () => {
    // The request is in flight: closing now would hide its outcome.
    if (step === 'cancelling') return;
    const wasDone = step === 'done';
    setStep('closed');
    if (wasDone) onCancelled?.();
  };

  const confirm = async () => {
    setStep('cancelling');
    try {
      await cancelSubscription({ reason: 'paused' });
      setStep('done');
    } catch (e) {
      if (/not_subscribed/i.test(e instanceof Error ? e.message : String(e))) {
        // Already ended (elsewhere, or by billing): show the plan as it is.
        setStep('closed');
        onCancelled?.();
        return;
      }
      setStep('error');
    }
  };

  return (
    <>
      <Button
        variant="ghost"
        size="sm"
        type="button"
        onClick={() => setStep('confirm')}
        data-testid="cancel-paused"
      >
        {t('pausedCancel.button')}
      </Button>
      {step !== 'closed' && (
        <PausedCancelDialog step={step} onConfirm={() => void confirm()} onClose={close} t={t} />
      )}
    </>
  );
}

function PausedCancelDialog({
  step,
  onConfirm,
  onClose,
  t,
}: {
  step: Exclude<Step, 'closed'>;
  onConfirm: () => void;
  onClose: () => void;
  t: ReturnType<typeof useI18n>['t'];
}) {
  const dialogRef = useRef<HTMLDivElement | null>(null);
  useFocusTrap(dialogRef, true, onClose);
  useEffect(() => {
    document.body.style.overflow = 'hidden';
    return () => {
      document.body.style.overflow = '';
    };
  }, []);
  const busy = step === 'cancelling';

  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/30 p-4">
      <div
        ref={dialogRef}
        role="dialog"
        aria-modal="true"
        aria-label={t('pausedCancel.title')}
        data-testid="cancel-paused-dialog"
        className="w-full max-w-lg rounded-xl border border-muted bg-surface shadow-xl"
      >
        <div className="space-y-4 px-6 py-5">
          {step === 'done' ? (
            <>
              <h2 className="text-lg font-semibold text-main">{t('pausedCancel.success')}</h2>
              <p className="text-sm text-secondary">{t('pausedCancel.successBody')}</p>
              <div className="flex justify-end">
                <Button variant="primary" size="md" type="button" onClick={onClose}>
                  {t('cta.close')}
                </Button>
              </div>
            </>
          ) : (
            <>
              <h2 className="text-lg font-semibold text-main">{t('pausedCancel.title')}</h2>
              <p className="text-sm text-secondary">{t('pausedCancel.body')}</p>
              {step === 'error' && (
                <p className="callout-danger text-sm" role="alert">
                  {t('pausedCancel.error')}
                </p>
              )}
              <div className="flex justify-end gap-3 pt-2">
                <Button
                  variant="secondary"
                  size="md"
                  type="button"
                  onClick={onClose}
                  disabled={busy}
                >
                  {t('pausedCancel.keep')}
                </Button>
                <Button
                  variant="primary"
                  size="md"
                  type="button"
                  onClick={onConfirm}
                  loading={busy}
                  disabled={busy}
                  data-testid="confirm-cancel-paused"
                >
                  {t('pausedCancel.confirm')}
                </Button>
              </div>
            </>
          )}
        </div>
      </div>
    </div>
  );
}
