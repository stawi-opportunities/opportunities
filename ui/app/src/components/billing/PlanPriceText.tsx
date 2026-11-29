import { usePlanPrice } from '@/utils/localPrice';
import type { PlanId } from '@/utils/plans';

/** The visitor's price for a plan ("KES 1,300", "US$10"), from /billing/plans. */
export function PlanPriceText({ plan }: { plan: PlanId }) {
  const { label } = usePlanPrice(plan);
  return <>{label}</>;
}
