// Single source of truth for subscription tiers. The Hugo pricing cards,
// the onboarding plan picker, and the dashboard tier-specific surfaces all
// read from this file. Only Starter (US$10) is offered (OFFERED_PLANS); Managed stays defined for any
// existing subscriber until auto-apply is real.
// Paid plans are monthly subscriptions: they renew every month until
// cancelled (billing is the source of truth). Older one-month passes still
// run to their end date and do not renew.
// Server catalog: pkg/billing.Catalog (amount major units + usd_cents).

export type PlanId = 'starter' | 'managed';

export interface Plan {
  id: PlanId;
  name: string;
  /** Monthly price in USD major units (10 = US$10), charged each month until cancelled. Never treat as cents. */
  price: number;
  tagline: string;
  /**
   * Legacy weekly match quota for comparison tables.
   * `null` for both tiers — feed is uncapped above the quality floor; find-matches
   * uses fair-use / daily invoke limits instead of a weekly cap.
   */
  matchesPerWeek: number | null;
  /** Feature bullets shown in the pricing card. */
  features: string[];
  /** Labelled meta for the comparison table. */
  meta: {
    queuePriority: 'standard' | 'agent';
    support: 'email' | 'dedicated-agent';
    autoApply: boolean;
    interviewPrep: boolean;
    jobNotifications: boolean;
  };
  /** Renders the card with the "Full service" emphasis. */
  highlight?: boolean;
  /** Hero CTA copy for the pricing card. */
  ctaLabel: string;
}

export const PLANS: Plan[] = [
  {
    id: 'starter',
    name: 'Starter',
    price: 10,
    tagline: 'Your best 2 matches, the moment they appear.',
    matchesPerWeek: null,
    // Same lines as ui/data/plans.json (the public pricing page).
    features: [
      'Match alerts: your best 2 matches the moment they appear, each a very strong fit',
      'No weak alerts: when nothing fits well, we send nothing',
      'Every match above 70% fit on your dashboard, each with its fit score',
      'How to apply: the email steps, contacts and portal notes',
      'A digest of your best new matches twice daily, daily or weekly',
      'Unlimited saved jobs',
      'Refresh your matches up to 30 times a day',
    ],
    meta: {
      queuePriority: 'standard',
      support: 'email',
      autoApply: false,
      interviewPrep: false,
      jobNotifications: true,
    },
    ctaLabel: 'Choose Starter',
  },
  {
    id: 'managed',
    name: 'Managed',
    price: 200,
    tagline: 'For a heavy search: far more match refreshes every day.',
    matchesPerWeek: null,
    features: ['Everything in Starter', 'Refresh your matches up to 100 times a day'],
    meta: {
      queuePriority: 'agent',
      support: 'email',
      autoApply: false,
      interviewPrep: false,
      jobNotifications: true,
    },
    highlight: true,
    ctaLabel: 'Choose Managed',
  },
];

/** Plans a user can pick today. Owner decision (2026-11-29): Starter only until auto-apply is real and robust;
 * Managed stays in PLANS so an existing subscriber still renders, but it is never offered. */
export const OFFERED_PLANS: Plan[] = PLANS.filter((p) => p.id === 'starter');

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
 * Legacy "pro" maps to managed (auto-apply + unlimited). */
export function normalizePlan(raw: string | null | undefined): PlanId | null {
  if (raw === 'starter' || raw === 'managed') return raw;
  if (raw === 'pro') return 'managed';
  return null;
}

/** The one-time CV ATS report's catalog price in US cents (ui/data/plans.json atsReport). */
export const ATS_REPORT_USD_CENTS = 200;
