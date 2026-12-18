import type { UserStageInfo } from '@/utils/userStage';

/**
 * Actionable stage notice only — hidden when the seeker is ready so the
 * dashboard stays quiet. Keeps setup / payment / paused-plan messaging clear.
 */
export function UserStageBanner({
  stage,
  compact = false,
}: {
  stage: UserStageInfo;
  compact?: boolean;
}) {
  if (
    stage.stage === 'loading' ||
    stage.stage === 'anonymous' ||
    stage.stage === 'dashboard_ready'
  ) {
    return null;
  }

  const tone = toneFor(stage.stage);

  return (
    <div
      data-user-stage={stage.stage}
      data-user-stage-home={stage.homePath}
      role="status"
      aria-live="polite"
      aria-label={`${stage.label}. ${stage.summary}`}
      className={`flex flex-wrap items-start gap-2 rounded-lg border px-3.5 py-3 text-sm ${tone.box}`}
    >
      <span
        className={`inline-flex shrink-0 items-center rounded-full px-2 py-0.5 text-xs font-semibold ${tone.chip}`}
      >
        {stage.label}
      </span>
      {!compact && <p className={`min-w-0 flex-1 leading-relaxed ${tone.text}`}>{stage.summary}</p>}
    </div>
  );
}

function toneFor(stage: UserStageInfo['stage']): { box: string; chip: string; text: string } {
  switch (stage) {
    case 'onboarding_intake':
      return {
        box: 'border-info/80 bg-info-soft',
        chip: 'bg-brand text-white',
        text: 'text-info-ink',
      };
    case 'onboarding_paywall':
      return {
        box: 'border-info/80 bg-info-soft',
        chip: 'bg-brand text-white',
        text: 'text-info-ink',
      };
    case 'confirming_payment':
      return {
        box: 'border-info/80 bg-info-soft',
        chip: 'bg-brand text-white',
        text: 'text-info-ink',
      };
    case 'dashboard_setup':
      return {
        box: 'border-warning/80 bg-warning-soft',
        chip: 'bg-warning text-white',
        text: 'text-warning-ink',
      };
    case 'dashboard_paused':
    case 'dashboard_suspended':
      return {
        box: 'border-warning/80 bg-warning-soft',
        chip: 'bg-warning text-white',
        text: 'text-warning-ink',
      };
    case 'subscription_error':
      return {
        box: 'border-danger/80 bg-danger-soft',
        chip: 'bg-danger text-white',
        text: 'text-danger-ink',
      };
    default:
      return {
        box: 'border-muted bg-surface-muted',
        chip: 'bg-brand text-white',
        text: 'text-secondary',
      };
  }
}
