import type { FitExplanation, FitGap } from '@/types/fitExplanation';
import { useI18n } from '@/i18n/I18nProvider';
import type { StringKey } from '@/i18n/strings';

function whyNowFallback(reason: string): string {
  switch (reason) {
    case 'active_recommendation':
      return 'This is your current job recommendation, chosen from your CV and job preferences.';
    case 'profile_preferences':
      return 'Shown because this role matches your CV and job preferences.';
    case 'similar_role':
      return 'Suggested because this role is similar to work listed on your profile.';
    default:
      return 'You are browsing jobs; this role is not your current active recommendation.';
  }
}

function GapSection({
  gaps,
  kind,
  labelKey,
  fallback,
  testId,
  compact,
  t,
}: {
  gaps: FitGap[];
  kind: 'hard' | 'soft';
  labelKey: StringKey;
  fallback: string;
  testId: string;
  compact?: boolean;
  t: (k: StringKey, fallback?: string) => string;
}) {
  return (
    <div
      className={`rounded-lg border p-3 ${
        kind === 'hard'
          ? 'border-danger/30 bg-danger-soft text-danger-ink'
          : 'border-warning/30 bg-warning-soft text-warning-ink'
      }`}
      data-testid={testId}
    >
      <p className="text-xs font-semibold uppercase tracking-wide">{t(labelKey, fallback)}</p>
      <ul className={`mt-1.5 space-y-1 ${compact ? 'text-xs' : 'text-sm'}`}>
        {gaps.map((gap, i) => (
          <li key={`${gap.requirement}-${i}`}>
            <span className={kind === 'hard' ? 'font-semibold' : 'font-medium'}>
              {gap.requirement}
            </span>
            <span> — {gap.evidence}</span>
            {gap.action && <span className="mt-0.5 block opacity-90">{gap.action}</span>}
          </li>
        ))}
      </ul>
    </div>
  );
}

/**
 * Renders the structured, grounded fit explanation: short summary, why-now
 * reason, matched requirements with their candidate evidence, and gaps
 * visibly split into hard blockers vs soft gaps (with honest guidance).
 */
export function FitExplanationView({
  explanation,
  compact = false,
  className = '',
}: {
  explanation?: FitExplanation | null;
  compact?: boolean;
  className?: string;
}) {
  const { t } = useI18n();
  if (!explanation) return null;

  const whyNow = explanation.why_now;
  const met = explanation.requirements_met ?? [];
  const gaps = explanation.gaps ?? [];
  const hard = gaps.filter((g) => g.kind === 'hard');
  const soft = gaps.filter((g) => g.kind !== 'hard');
  if (!explanation.summary && met.length === 0 && gaps.length === 0 && !whyNow?.explanation) {
    return null;
  }

  return (
    <div
      className={`space-y-2 ${compact ? 'text-xs' : 'text-sm'} ${className}`}
      data-testid="fit-explanation"
    >
      {whyNow && (whyNow.explanation || whyNow.reason) && (
        <p className="text-[11px] leading-snug text-secondary" data-testid="fit-why-now">
          <span className="font-semibold text-main">
            {t('fit.whyNow', 'Why you are seeing this')}:{' '}
          </span>
          {whyNow.explanation || whyNowFallback(whyNow.reason)}
        </p>
      )}
      {explanation.summary && (
        <p className="font-medium leading-snug text-main" data-testid="fit-summary">
          {explanation.summary}
        </p>
      )}
      {met.length > 0 && (
        <div data-testid="fit-requirements-met">
          <p className="text-xs font-semibold uppercase tracking-wide text-secondary">
            {t('fit.requirementsMet', 'Requirements matched')}
          </p>
          <ul className="mt-1 space-y-1">
            {met.map((r, i) => (
              <li key={`${r.requirement}-${i}`} className="leading-snug">
                <span className="font-medium text-main">{r.requirement}</span>
                <span className="text-secondary"> → {r.evidence}</span>
              </li>
            ))}
          </ul>
        </div>
      )}
      {hard.length > 0 && (
        <GapSection
          gaps={hard}
          kind="hard"
          labelKey="fit.hardBlockers"
          fallback="Must-have blockers"
          testId="fit-hard-blockers"
          compact={compact}
          t={t}
        />
      )}
      {soft.length > 0 && (
        <GapSection
          gaps={soft}
          kind="soft"
          labelKey="fit.softGaps"
          fallback="Soft gaps to check"
          testId="fit-soft-gaps"
          compact={compact}
          t={t}
        />
      )}
    </div>
  );
}
