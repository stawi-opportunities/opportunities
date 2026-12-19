import { BRAND } from '@design/brand';
import { Button } from '@/components/ui/Button';
import { useI18n } from '@/i18n/I18nProvider';
import type { StringKey } from '@/i18n/strings';

/** What a Managed subscriber does next, in order, in plain words. */
export function managedSteps(t: (k: StringKey) => string): string[] {
  return [
    t('dash.managedStep1'),
    t('dash.managedStep2'),
    t('dash.managedStep3').replace('{email}', BRAND.supportEmail),
  ];
}

/** The same steps on the dashboard, with the way to the CV. */
export function ManagedNextSteps({ onOpenCV }: { onOpenCV: () => void }) {
  const { t } = useI18n();
  return (
    <section className="well mb-6" data-testid="managed-next-steps">
      <h2 className="text-xl font-bold">What happens next</h2>
      <ol className="mt-3 list-decimal space-y-2 pl-5 text-sm text-main">
        {managedSteps(t).map((step) => (
          <li key={step}>{step}</li>
        ))}
      </ol>
      <div className="mt-4 flex flex-wrap gap-3">
        <Button size="sm" onClick={onOpenCV}>
          Go to your CV
        </Button>
        <Button as="a" href={`mailto:${BRAND.supportEmail}`} variant="secondary" size="sm">
          Write to us
        </Button>
      </div>
    </section>
  );
}
