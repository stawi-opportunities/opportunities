import { useEffect, useRef, useState } from 'react';
import { Button } from '@/components/ui/Button';
import { cancelSubscription } from '@/api/billing';
import { useFocusTrap } from '@/hooks/useFocusTrap';
import { passDate } from '@/utils/pass';
import type { StringKey } from '@/i18n/strings';
import type { SubscriptionKind } from '@/api/profile';

type Step = 'reason' | 'confirm' | 'success' | 'error';

const REASONS = [
  { id: 'found_job', key: 'cancel.foundJob' as StringKey },
  { id: 'too_expensive', key: 'cancel.tooExpensive' as StringKey },
  { id: 'not_enough', key: 'cancel.notEnoughMatches' as StringKey },
  { id: 'pausing', key: 'cancel.justPausing' as StringKey },
  { id: 'other', key: 'cancel.other' as StringKey },
];

const REASON_MESSAGES: Record<string, StringKey> = {
  found_job: 'cancel.foundJobMessage',
  too_expensive: 'cancel.tooExpensiveHint',
  not_enough: 'cancel.tooExpensiveHint',
  pausing: 'cancel.pauseHint',
};

/**
 * "Cancel renewal" for a monthly subscription: it stops future renewals and
 * access continues to the end of the paid month. For a legacy one-month pass
 * (which never renews) it only stops the "buy another month" reminders.
 */
export function CancelSubscriptionModal({
  onClose,
  t,
  onSuccess,
  accessUntil,
  kind,
}: {
  onClose: () => void;
  t: (k: StringKey, fallback?: string) => string;
  onSuccess: () => void;
  /** End of the current paid period, for the confirm step. */
  accessUntil?: string;
  /** "subscription" for a monthly subscription; anything else is a legacy pass. */
  kind?: SubscriptionKind;
}) {
  const sub = kind === 'subscription';
  const titleKey: StringKey = sub ? 'cancel.renewalTitle' : 'cancel.title';
  const [step, setStep] = useState<Step>('reason');
  const [selectedReason, setSelectedReason] = useState('');
  const [detail, setDetail] = useState('');
  const [errorMsg, setErrorMsg] = useState('');
  const [effectiveDate, setEffectiveDate] = useState('');
  const dialogRef = useRef<HTMLDivElement | null>(null);

  useFocusTrap(dialogRef, true, onClose);

  useEffect(() => {
    document.body.style.overflow = 'hidden';
    return () => {
      document.body.style.overflow = '';
    };
  }, []);

  const handleContinue = () => {
    const msg = REASON_MESSAGES[selectedReason];
    if (msg) {
      setDetail(t(msg));
    }
    setStep('confirm');
  };

  const handleCancel = async () => {
    try {
      const res = await cancelSubscription({ reason: selectedReason, detail });
      setEffectiveDate(passDate(res.access_until || accessUntil));
      setStep('success');
      onSuccess();
    } catch {
      setErrorMsg(t('plan.changeError'));
      setStep('error');
    }
  };

  const renderContent = () => {
    switch (step) {
      case 'reason':
        return (
          <div className="space-y-4">
            <h2 className="text-lg font-semibold text-main">{t(titleKey)}</h2>
            <p className="text-sm text-secondary">{t('cancel.reason')}</p>
            <div className="space-y-2">
              {REASONS.map((r) => (
                <label
                  key={r.id}
                  className={`flex cursor-pointer items-center gap-3 rounded-lg border p-3 transition-colors ${
                    selectedReason === r.id
                      ? 'border-brand bg-brand-soft'
                      : 'border-muted hover:bg-surface-hover'
                  }`}
                >
                  <input
                    type="radio"
                    name="cancel-reason"
                    value={r.id}
                    checked={selectedReason === r.id}
                    onChange={(e) => setSelectedReason(e.target.value)}
                    className="h-4 w-4 text-brand-ink"
                  />
                  <span className="text-sm text-main">{t(r.key)}</span>
                </label>
              ))}
              {selectedReason === 'other' && (
                <textarea
                  value={detail}
                  onChange={(e) => setDetail(e.target.value)}
                  placeholder="Tell us more..."
                  rows={3}
                  className="input-field mt-2"
                />
              )}
            </div>
            <div className="flex justify-end gap-3 pt-4">
              <Button variant="secondary" size="md" type="button" onClick={onClose}>
                {t('cta.cancel')}
              </Button>
              <Button variant="primary" size="md" type="button" onClick={handleContinue}>
                {t('onboard.continue')}
              </Button>
            </div>
          </div>
        );

      case 'confirm':
        return (
          <div className="space-y-4">
            <h2 className="text-lg font-semibold text-main">
              {t(sub ? 'cancel.renewalConfirmTitle' : 'cancel.confirmTitle')}
            </h2>
            <p className="text-sm text-secondary">
              {t(sub ? 'cancel.renewalConfirmBody' : 'cancel.confirmBody').replace(
                '{date}',
                passDate(accessUntil) ||
                  (sub ? 'the end of your paid month' : 'the end of your pass')
              )}
            </p>
            {detail && <p className="callout text-sm">{detail}</p>}
            <div className="flex justify-end gap-3 pt-4">
              <Button variant="secondary" size="md" type="button" onClick={() => setStep('reason')}>
                {t('cta.cancel')}
              </Button>
              <Button variant="primary" size="md" type="button" onClick={() => void handleCancel()}>
                {t(sub ? 'cancel.renewalTitle' : 'cancel.confirmButton')}
              </Button>
            </div>
          </div>
        );

      case 'success':
        return (
          <div className="space-y-4 text-center">
            <div className="mx-auto flex h-12 w-12 items-center justify-center rounded-full bg-surface-hover">
              <svg
                className="h-6 w-6 text-secondary"
                fill="none"
                viewBox="0 0 24 24"
                strokeWidth={2}
                stroke="currentColor"
              >
                <path strokeLinecap="round" strokeLinejoin="round" d="m5 13 4 4L19 7" />
              </svg>
            </div>
            <h2 className="text-lg font-semibold text-main">
              {t(sub ? 'cancel.renewalSuccess' : 'cancel.success')}
            </h2>
            {sub ? (
              <p className="text-sm text-secondary">
                {t('cancel.renewalSuccessBody').replace(
                  '{date}',
                  effectiveDate || 'the end of your paid month'
                )}
              </p>
            ) : (
              <p className="text-sm text-secondary">
                Your access continues until {effectiveDate || 'the end of your pass'}. Nothing
                renews and you will not be charged. Buy another month any time from Settings.
              </p>
            )}
            <Button variant="primary" size="md" type="button" onClick={onClose}>
              {t('cta.close')}
            </Button>
          </div>
        );

      case 'error':
        return (
          <div className="space-y-4 text-center">
            <div className="mx-auto flex h-12 w-12 items-center justify-center rounded-full bg-danger-soft">
              <svg
                className="h-6 w-6 text-danger-ink"
                fill="none"
                viewBox="0 0 24 24"
                strokeWidth={2}
                stroke="currentColor"
              >
                <path strokeLinecap="round" strokeLinejoin="round" d="M6 18 18 6M6 6l12 12" />
              </svg>
            </div>
            <h2 className="text-lg font-semibold text-main">{t('plan.changeError')}</h2>
            {errorMsg && <p className="text-sm text-danger-ink">{errorMsg}</p>}
            <div className="flex justify-center gap-3">
              <Button variant="primary" size="md" type="button" onClick={() => setStep('reason')}>
                {t('cta.retry')}
              </Button>
              <Button variant="secondary" size="md" type="button" onClick={onClose}>
                {t('cta.close')}
              </Button>
            </div>
          </div>
        );
    }
  };

  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/30 p-4">
      <div
        ref={dialogRef}
        role="dialog"
        aria-modal="true"
        aria-label={t(titleKey)}
        className="w-full max-w-lg rounded-xl border border-muted bg-surface shadow-xl"
      >
        <div className="px-6 py-5">{renderContent()}</div>
      </div>
    </div>
  );
}
