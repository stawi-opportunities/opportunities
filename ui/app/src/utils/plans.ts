// The subscription plans, as the React apps use them. Names, prices and
// feature lines live in ui/data/plans.json (the one price list: the pages
// and pkg/billing read the same file); nothing about a plan is repeated here.
// Plans are monthly subscriptions: they renew every month until cancelled
// (billing is the source of truth). Older one-month passes still run to
// their end date and do not renew.

import { atsReport, offers, plans as priceList } from '../../../data/plans.json';
import { BRAND } from '@design/brand';

export type PlanId = 'starter' | 'managed';

export interface Plan {
  id: PlanId;
  name: string;
  /** Monthly price in USD major units (11 = US$11), charged each month until cancelled. Never treat as cents. */
  price: number;
  tagline: string;
  /** What the plan includes, the contact line last. */
  features: string[];
  /** Said next to the button that buys the plan; '' when there is nothing to say. */
  purchaseNote: string;
}

interface ListedPlan {
  id: string;
  name: string;
  price: number;
  summary: string;
  features: string[];
  supportLine?: { phone: string; email: string };
  purchaseNote?: string;
}

/** The plan's contact line: the number to call once brand.json has one, else the email address. */
export function supportLine(
  line: { phone: string; email: string },
  brand: { supportPhone: string; supportEmail: string } = BRAND
): string {
  return brand.supportPhone
    ? `${line.phone} ${brand.supportPhone}`
    : `${line.email} ${brand.supportEmail}`;
}

export const PLANS: Plan[] = (priceList as ListedPlan[]).map((p) => ({
  id: p.id as PlanId,
  name: p.name,
  price: p.price,
  tagline: p.summary,
  features: p.supportLine ? [...p.features, supportLine(p.supportLine)] : p.features,
  purchaseNote: p.purchaseNote ?? '',
}));

/** The most options a buyer is shown at a time (owner, 2026-12-19; pkg/billing MaxChoices). */
export const MAX_PLAN_CHOICES = 2;

/** The plans a seeker chooses from, in display order: plans.json "offers.subscriptions". */
export const OFFERED_PLANS: Plan[] = offers.subscriptions
  .slice(0, MAX_PLAN_CHOICES)
  .map((id) => planById(id as PlanId));

/** The plan to sell for a requested one: itself when offered, else Starter (never a hidden plan). */
export function offeredPlan(id: PlanId | null | undefined): PlanId {
  return OFFERED_PLANS.some((p) => p.id === id) ? (id as PlanId) : 'starter';
}

export function planById(id: PlanId): Plan {
  const p = PLANS.find((x) => x.id === id);
  if (!p) throw new Error(`unknown plan: ${id}`);
  return p;
}

/** Normalise a server-provided plan string into our enum; anything that
 * doesn't map (including legacy "free") becomes `null`, meaning "the user
 * has not completed payment for a subscription yet".
 * Legacy "pro" maps to managed. */
export function normalizePlan(raw: string | null | undefined): PlanId | null {
  if (raw === 'starter' || raw === 'managed') return raw;
  if (raw === 'pro') return 'managed';
  return null;
}

/** The one-time CV ATS report's catalog price in US cents: the price list's own entry. */
export const ATS_REPORT_USD_CENTS: number = atsReport.usdCents;
