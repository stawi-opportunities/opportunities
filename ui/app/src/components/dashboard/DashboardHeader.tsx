import { BRAND } from '@design/brand';
import { planById, type PlanId } from '@/utils/plans';
import type { UserStage } from '@/utils/userStage';
import { Badge } from '@/components/ui/Badge';

/**
 * Dashboard title + plan badge, and who a Managed subscriber writes to.
 * Stage detail lives in UserStageBanner (only when action is needed).
 * Account avatar is the site Nav profile widget — not duplicated here.
 */
export function DashboardHeader({
  plan,
  status,
  stageLabel,
  stageId,
}: {
  plan: PlanId | null;
  status: string;
  stageLabel?: string;
  stageId?: UserStage;
}) {
  const isFree = !plan || status === 'none';
  const planName = plan ? planById(plan).name : 'Free';
  const showStageChip =
    Boolean(stageLabel) && stageId !== 'dashboard_ready' && stageId !== 'loading';

  return (
    <header className="flex flex-wrap items-center gap-x-3 gap-y-2">
      <h1 className="text-3xl">Your dashboard</h1>
      <Badge variant={isFree ? 'neutral' : 'accent'} data-testid="plan-badge">
        {isFree ? 'Free plan' : `${planName} plan`}
      </Badge>
      {showStageChip && stageLabel && (
        <Badge
          variant={stageBadgeVariant(stageId)}
          data-user-stage={stageId}
          title={stageId ? `Stage: ${stageId}` : undefined}
        >
          {stageLabel}
        </Badge>
      )}
      {!isFree && plan === 'managed' && (
        <p className="w-full text-sm text-secondary" data-testid="managed-support">
          Our team applies for you. Questions? Write to{' '}
          <a className="link" href={`mailto:${BRAND.supportEmail}`}>
            {BRAND.supportEmail}
          </a>
          .
        </p>
      )}
    </header>
  );
}

function stageBadgeVariant(
  stage?: UserStage
): 'success' | 'warning' | 'info' | 'neutral' | 'accent' {
  switch (stage) {
    case 'dashboard_ready':
      return 'success';
    case 'dashboard_setup':
    case 'dashboard_paused':
    case 'dashboard_suspended':
      return 'warning';
    case 'confirming_payment':
      return 'info';
    default:
      return 'neutral';
  }
}
