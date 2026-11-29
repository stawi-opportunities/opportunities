import {
  scholarshipDegreeLevel,
  scholarshipFieldOfStudy,
  type OpportunitySnapshot,
} from '@/types/snapshot';
import { fmtMoney } from '@/utils/format';
import { useI18n } from '@/i18n/I18nProvider';
import DescriptionBody from '@/components/common/DescriptionBody';

export default function ScholarshipBody({ snap }: { snap: OpportunitySnapshot }) {
  const { t } = useI18n();
  const degree = scholarshipDegreeLevel(snap);
  const field = scholarshipFieldOfStudy(snap);
  const gpaMin = numberAttr(snap, 'gpa_min');
  const eligible = stringArrayAttr(snap, 'eligible_nationalities');
  const stipend = fmtMoney(snap.amount_min, snap.amount_max, snap.currency, 'year');

  return (
    <>
      <div className="mt-3 flex flex-wrap items-center gap-x-3 gap-y-1 text-sm text-secondary">
        {degree && (
          <span className="rounded-full bg-surface-muted px-2 py-0.5 text-xs capitalize">
            {degree}
          </span>
        )}
        {field && (
          <span className="rounded-full bg-surface-muted px-2 py-0.5 text-xs">{field}</span>
        )}
        {stipend && (
          <span className="font-medium text-accent-700 dark:text-accent-400">{stipend}</span>
        )}
      </div>

      <dl className="mt-6 grid grid-cols-1 gap-4 sm:grid-cols-2">
        {typeof gpaMin === 'number' && (
          <Field label={t('scholarship.minGpa')} value={gpaMin.toFixed(2)} />
        )}
        {eligible.length > 0 && (
          <Field label={t('scholarship.eligibleNationalities')} value={eligible.join(', ')} />
        )}
      </dl>

      <DescriptionBody
        html={snap.description_html ?? snap.description}
        ariaLabel="Scholarship description"
      />
    </>
  );
}

function Field({ label, value }: { label: string; value: string }) {
  return (
    <div>
      <dt className="text-xs font-medium uppercase tracking-wide text-secondary">{label}</dt>
      <dd className="mt-1 text-sm text-main">{value}</dd>
    </div>
  );
}

function numberAttr(snap: OpportunitySnapshot, key: string): number | undefined {
  const v = snap.attributes?.[key];
  return typeof v === 'number' ? v : undefined;
}

function stringArrayAttr(snap: OpportunitySnapshot, key: string): string[] {
  const v = snap.attributes?.[key];
  if (!Array.isArray(v)) return [];
  return v.filter((x): x is string => typeof x === 'string');
}
