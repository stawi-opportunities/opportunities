import { useEffect, useRef, useState } from 'react';
import { Button } from '@/components/ui/Button';
import { OFFERED_PLANS, planById, type PlanId } from '@/utils/plans';
import { PlanPriceText } from '@/components/billing/PlanPriceText';
import { changePlan } from '@/api/billing';
import { passDate } from '@/utils/pass';
import { useFocusTrap } from '@/hooks/useFocusTrap';
import type { StringKey } from '@/i18n/strings';

type Step = 'select' | 'confirm' | 'success' | 'error';

export function PlanChangeModal({
  currentPlan,
  onClose,
  t,
  onSuccess,
}: {
  currentPlan: PlanId;
  onClose: () => void;
  t: (k: StringKey, fallback?: string) => string;
  onSuccess: () => void;
}) {
  const [step, setStep] = useState<Step>('select');
  const [selected, setSelected] = useState<PlanId>(currentPlan);
  const [prorated, setProrated] = useState(0);
  const [nextBilling, setNextBilling] = useState('');
  const [errorMsg, setErrorMsg] = useState('');

  const currentInfo = planById(currentPlan);
  const dialogRef = useRef<HTMLDivElement | null>(null);

  useFocusTrap(dialogRef, true, onClose);

  useEffect(() => {
    document.body.style.overflow = 'hidden';
    return () => {
      document.body.style.overflow = '';
    };
  }, []);

  const handleContinue = () => {
    if (selected === currentPlan) return;
    setStep('confirm');
  };

  const handleConfirm = async () => {
    try {
      const res = await changePlan({ plan_id: selected });
      setProrated(res.prorated_amount);
      setNextBilling(res.access_until);
      setStep('success');
      onSuccess();
    } catch {
      setErrorMsg(t('plan.changeError'));
      setStep('error');
    }
  };

  const renderContent = () => {
    switch (step) {
      case 'select':
        return (
          <div className="space-y-4">
            <h2 className="text-lg font-semibold text-main">{t('plan.changeTitle')}</h2>
            <p className="text-sm text-secondary">
              {t('plan.currentPlan')}:{' '}
              <span className="font-medium">
                {currentInfo.name} — <PlanPriceText product={currentPlan} />
                /mo
              </span>
            </p>
            {currentPlan === 'managed' ? (
              <div className="rounded-md bg-warning-soft p-4 text-sm text-warning-ink">
                {t('plan.managedChangeHint')}
              </div>
            ) : (
              <div className="mt-4 space-y-3">
                {OFFERED_PLANS.filter((p) => p.id !== currentPlan).map((p) => {
                  const isCurrent = p.id === currentPlan;
                  const isSelected = p.id === selected;
                  return (
                    <button
                      key={p.id}
                      type="button"
                      disabled={isCurrent}
                      onClick={() => setSelected(p.id)}
                      className={`flex w-full items-center justify-between rounded-lg border p-4 text-left transition-colors ${
                        isCurrent
                          ? 'cursor-not-allowed border-muted bg-surface-muted opacity-60'
                          : isSelected
                            ? 'border-brand bg-brand-soft ring-1 ring-brand'
                            : 'border-muted hover:border-muted-strong hover:bg-surface-hover'
                      }`}
                    >
                      <div>
                        <p className="font-medium text-main">{p.name}</p>
                        <p className="text-sm text-secondary">{p.tagline}</p>
                        <div className="mt-1 flex flex-wrap gap-1">
                          {p.features.slice(0, 3).map((f) => (
                            <span
                              key={f}
                              className="inline-flex items-center rounded-full bg-surface-muted px-2 py-0.5 text-xs text-main"
                            >
                              {f}
                            </span>
                          ))}
                        </div>
                      </div>
                      <div className="ml-4 text-right">
                        <p className="text-lg font-bold text-main">
                          <PlanPriceText product={p.id} />
                        </p>
                        <p className="text-xs text-secondary">/mo</p>
                      </div>
                    </button>
                  );
                })}
              </div>
            )}
            <div className="flex justify-end gap-3 pt-4">
              <Button variant="secondary" size="md" type="button" onClick={onClose}>
                {t('cta.cancel')}
              </Button>
              {currentPlan !== 'managed' && (
                <Button
                  variant="primary"
                  size="md"
                  type="button"
                  onClick={handleContinue}
                  disabled={selected === currentPlan}
                >
                  {t('plan.confirmChange')}
                </Button>
              )}
            </div>
          </div>
        );

      case 'confirm':
        return (
          <div className="space-y-4">
            <h2 className="text-lg font-semibold text-main">{t('plan.confirmChange')}</h2>
            <div className="rounded-lg border border-muted bg-surface-muted p-4">
              <div className="flex items-center justify-between text-sm">
                <span className="text-secondary">{t('plan.currentPlan')}</span>
                <span className="font-medium text-main">
                  {currentInfo.name} — <PlanPriceText product={currentPlan} />
                  /mo
                </span>
              </div>
              <div className="mt-2 flex items-center justify-between text-sm">
                <span className="text-secondary">{t('plan.newPlan')}</span>
                <span className="font-medium text-brand-ink">
                  {planById(selected).name} — <PlanPriceText product={selected} />
                  /mo
                </span>
              </div>
            </div>
            <div className="flex justify-end gap-3 pt-4">
              <Button variant="secondary" size="md" type="button" onClick={() => setStep('select')}>
                {t('cta.cancel')}
              </Button>
              <Button
                variant="primary"
                size="md"
                type="button"
                onClick={() => void handleConfirm()}
              >
                {t('plan.confirmChange')}
              </Button>
            </div>
          </div>
        );

      case 'success':
        return (
          <div className="space-y-4 text-center">
            <div className="mx-auto flex h-12 w-12 items-center justify-center rounded-full bg-success-soft">
              <svg
                className="h-6 w-6 text-success-ink"
                fill="none"
                viewBox="0 0 24 24"
                strokeWidth={2}
                stroke="currentColor"
              >
                <path strokeLinecap="round" strokeLinejoin="round" d="m4.5 12.75 6 6 9-13.5" />
              </svg>
            </div>
            <h2 className="text-lg font-semibold text-main">
              {t('plan.changeSuccess').replace('{plan}', planById(selected).name)}
            </h2>
            {prorated > 0 && (
              <p className="text-sm text-secondary">
                {t('plan.proratedAmount')}: ${(prorated / 100).toFixed(2)}
              </p>
            )}
            {nextBilling && (
              <p className="text-sm text-secondary">
                {t('plan.nextBilling')} {passDate(nextBilling) || nextBilling}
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
              <Button variant="primary" size="md" type="button" onClick={() => setStep('select')}>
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
        className="w-full max-w-lg rounded-xl border border-muted bg-surface shadow-xl"
      >
        <div className="px-6 py-5">{renderContent()}</div>
      </div>
    </div>
  );
}
