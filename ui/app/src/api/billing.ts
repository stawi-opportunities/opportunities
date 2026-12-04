import type { PlanId } from '@/utils/plans';
import { authRuntime } from '@/auth/runtime';
import { passEnd, type LegacySubscriptionFields } from '@/api/candidates';

// Billing API — hosted checkout (pay.stawi.org).
// Happy path: createCheckout → redirect_url → hosted checkout page →
// /dashboard/?billing=success&prompt_id=… → activation + celebrate.

// ── Plans ─────────────────────────────────────────────────────────

export interface BillingPlan {
  id: PlanId;
  name: string;
  description: string;
  interval: string;
  /** Major currency units (10 = US$10). Not cents. */
  amount: number;
  currency: string;
  /** Catalog price in USD cents (1000 = US$10). */
  usd_cents: number;
  /** What the caller's country is charged by default (absent from older APIs). */
  price?: BillingPrice;
  /** Every way the caller may pay, the default first (then card in USD where offered). */
  prices?: BillingPrice[];
}

/** A charge in one currency, as GET /billing/plans prices it for the caller. */
export interface BillingPrice {
  /** Hundredths of the currency unit (KES 1,300 is 130000). */
  amount_minor: number;
  currency: string;
  /** The amount as the payer reads it: "KES 1,300", "US$10". */
  display: string;
  /**
   * Methods the pages may name ("mobile_money", "card"): those checkout
   * always offers; live-only ones (Nigeria's mobile money) are left out.
   */
  methods: string[];
  /** The signed-in caller's preferred currency (offered where they are). */
  preferred?: boolean;
}

/**
 * Payment route of a checkout. New checkouts are always `CHECKOUT` (the hosted
 * checkout page picks the method). `FLUTTERWAVE` is only read: older stored
 * checkouts carry it, and Flutterwave is retired.
 */
export type BillingRoute = 'CHECKOUT' | 'FLUTTERWAVE';

export interface BillingPlansResponse {
  country: string;
  /** The caller's default charge currency (their preferred one when offered). */
  currency?: string;
  /** Signed in: the preferred currency, when the caller's country is offered it. */
  preferred_currency?: string;
  route: BillingRoute;
  plans: BillingPlan[];
  /** The one-time CV ATS report, priced like a plan. */
  ats_report?: BillingPlan;
}

/**
 * GET /matching/billing/plans (legacy /billing/plans) — public. Prices
 * follow the caller's country. With `signedIn` the call carries the
 * session's token so the default price is the caller's preferred currency
 * (where offered); if that fails it falls back to the anonymous call.
 * Anonymous calls use native fetch() and bypass the auth runtime.
 */
export async function fetchBillingPlans(signedIn = false): Promise<BillingPlansResponse> {
  if (signedIn) {
    try {
      return await authRuntime().fetch<BillingPlansResponse>('/matching/billing/plans');
    } catch {
      /* fall back to the anonymous prices */
    }
  }
  const base = getCandidatesOrigin();
  let res = await fetch(`${base}/matching/billing/plans`, { credentials: 'omit' });
  if (res.status === 404) res = await fetch(`${base}/billing/plans`, { credentials: 'omit' });
  if (!res.ok) throw new Error(`fetchBillingPlans: HTTP ${res.status}`);
  return (await res.json()) as BillingPlansResponse;
}

// ── Checkout ──────────────────────────────────────────────────────

export type CheckoutStatus = 'redirect' | 'pending' | 'paid' | 'failed';

export interface CheckoutResponse {
  status: CheckoutStatus;
  route: BillingRoute;
  redirect_url: string;
  prompt_id: string;
  subscription_id: string;
  /** What the payer is charged, in hundredths of the currency unit. */
  amount_minor?: number;
  /** The same in major units. */
  amount: number;
  currency: string;
  country: string;
  plan_id: PlanId;
  error: string;
}

export interface CheckoutCreateInput {
  plan_id: PlanId;
  email?: string;
  phone?: string;
  /** "USD" pays by card in USD where offered; omitted: the local price. */
  currency?: string;
}

/** POST /billing/checkout — auth'd. 400 currency_not_offered for a currency the country is not offered. */
export async function createCheckout(input: CheckoutCreateInput): Promise<CheckoutResponse> {
  const body = JSON.stringify({
    plan_id: input.plan_id,
    email: input.email ?? '',
    phone: input.phone ?? '',
    ...(input.currency ? { currency: input.currency } : {}),
  });
  try {
    return await authRuntime().fetch('/matching/billing/checkout', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body,
    });
  } catch (err) {
    const code =
      err && typeof err === 'object' && 'code' in err
        ? String((err as { code: unknown }).code)
        : '';
    const msg = err instanceof Error ? err.message : String(err);
    if (code !== 'API_NOT_FOUND' && !/404|not found/i.test(msg)) throw err;
    return authRuntime().fetch('/billing/checkout', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body,
    });
  }
}

export interface CheckoutStatusResponse {
  status: CheckoutStatus;
  redirect_url: string;
  subscription_id: string;
  error: string;
}

/** GET /billing/checkout/status?prompt_id=… — auth'd long-poll. */
export async function pollCheckoutStatus(promptId: string): Promise<CheckoutStatusResponse> {
  const path = `/billing/checkout/status?prompt_id=${encodeURIComponent(promptId)}`;
  try {
    return await authRuntime().fetch(`/matching${path}`);
  } catch (err) {
    const code =
      err && typeof err === 'object' && 'code' in err
        ? String((err as { code: unknown }).code)
        : '';
    const msg = err instanceof Error ? err.message : String(err);
    if (code !== 'API_NOT_FOUND' && !/404|not found/i.test(msg)) throw err;
    return authRuntime().fetch(path);
  }
}

// ── Card instead (hand-back from the hosted checkout) ─────────────

/** What to start to pay one of the caller's own pending checkouts by card in USD. */
export interface CardAlternative {
  prompt_id: string;
  /** "plan" → POST /billing/checkout {plan_id, currency}; "ats_report" → POST /me/tools/ats-report {currency}. */
  product: 'plan' | 'ats_report';
  plan_id: string;
  currency: string;
  /** "US$10" */
  display: string;
}

/**
 * GET /billing/checkout/alternative?ref=… — auth'd. Resolves the ref the
 * hosted checkout hands back with (?checkout_alternative=card&checkout_ref=)
 * among the caller's own checkouts only: 404 not theirs, 409 paid or no card
 * in USD. A subscription's link names its plan instead (checkout_plan): the
 * caller's newest checkout of that plan.
 */
export async function fetchCardAlternative(
  by: { ref: string } | { plan: string }
): Promise<CardAlternative> {
  const query =
    'ref' in by ? `ref=${encodeURIComponent(by.ref)}` : `plan=${encodeURIComponent(by.plan)}`;
  const path = `/billing/checkout/alternative?${query}`;
  try {
    return await authRuntime().fetch(`/matching${path}`);
  } catch (err) {
    const code =
      err && typeof err === 'object' && 'code' in err
        ? String((err as { code: unknown }).code)
        : '';
    const msg = err instanceof Error ? err.message : String(err);
    if (code !== 'API_NOT_FOUND' && !/404|not found/i.test(msg)) throw err;
    return authRuntime().fetch(path);
  }
}

// ── Plan change ──────────────────────────────────────────────────

export interface ChangePlanInput {
  plan_id: PlanId;
}

export interface ChangePlanResponse {
  success: boolean;
  new_plan: string;
  prorated_amount: number;
  prorated_credit: number;
  /** When the current paid period ends (changing plan does not extend it). */
  access_until: string;
}

/** POST to /matching/billing/<path>, falling back to the legacy /billing/<path> on 404. */
async function postBilling<T>(path: string, input: unknown): Promise<T> {
  const init = {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(input),
  };
  try {
    return await authRuntime().fetch<T>(`/matching/billing/${path}`, init);
  } catch (err) {
    const msg = err instanceof Error ? err.message : String(err);
    if (!/404|not found/i.test(msg)) throw err;
    return authRuntime().fetch<T>(`/billing/${path}`, init);
  }
}

/** POST /billing/change-plan — auth'd. */
export async function changePlan(input: ChangePlanInput): Promise<ChangePlanResponse> {
  const res = await postBilling<ChangePlanResponse & LegacySubscriptionFields>(
    'change-plan',
    input
  );
  return { ...res, access_until: passEnd(res) ?? '' };
}

// ── Cancellation ─────────────────────────────────────────────────

export interface CancelInput {
  reason: string;
  detail?: string;
}

export interface CancelResponse {
  success: boolean;
  /** End of the paid period: access continues until then. */
  access_until: string;
}

/**
 * POST /billing/cancel — auth'd. For a monthly subscription it cancels the
 * renewal; for a legacy one-month pass it turns the "buy another month"
 * reminders off. Either way access continues to access_until.
 */
export async function cancelSubscription(input: CancelInput): Promise<CancelResponse> {
  const res = await postBilling<CancelResponse & LegacySubscriptionFields>('cancel', input);
  return { success: Boolean(res.success), access_until: passEnd(res) ?? '' };
}

// ── Renewal of a paused plan ─────────────────────────────────────

/**
 * POST /billing/renew answer. "redirect": pay the outstanding renewal on
 * redirect_url (prompt_id is polled on return, like a checkout). "active":
 * the plan is back (access_until is the new period end). "confirming":
 * billing has the payment and restores the plan within moments.
 */
export interface RenewResponse {
  status: 'redirect' | 'active' | 'confirming';
  redirect_url?: string;
  prompt_id?: string;
  access_until?: string;
}

/**
 * POST /billing/renew — auth'd. Pays the outstanding renewal of a paused
 * monthly subscription; billing restores the plan at once for a full month
 * from the payment. 409 payment_in_progress while a phone payment request
 * awaits approval, no_outstanding_invoice when there is nothing to pay
 * yet, plan_ended when the plan can no longer be renewed.
 */
export async function renewPausedPlan(): Promise<RenewResponse> {
  return postBilling<RenewResponse>('renew', {});
}

// ── Invoice history ──────────────────────────────────────────────

export interface Invoice {
  id: string;
  date: string;
  amount: number;
  currency: string;
  status: 'paid' | 'pending' | 'failed';
  pdf_url?: string;
}

/** GET /billing/invoices — auth'd payment / subscription history. */
export async function fetchInvoices(): Promise<Invoice[]> {
  try {
    return await authRuntime().fetch('/matching/billing/invoices');
  } catch (err) {
    const msg = err instanceof Error ? err.message : String(err);
    if (!/404|not found/i.test(msg)) throw err;
    return authRuntime().fetch('/billing/invoices');
  }
}

// ── Usage history ────────────────────────────────────────────────

export interface UsageEntry {
  week: string;
  delivered: number;
  queued: number;
}

/** GET /billing/usage-history — auth'd. */
export async function fetchUsageHistory(): Promise<UsageEntry[]> {
  try {
    return await authRuntime().fetch('/matching/billing/usage-history');
  } catch (err) {
    const msg = err instanceof Error ? err.message : String(err);
    if (!/404|not found/i.test(msg)) throw err;
    return authRuntime().fetch('/billing/usage-history');
  }
}

// ── Internal helper ───────────────────────────────────────────────

/**
 * Reads candidatesAPIURL from the Hugo-injected <meta name="site-params">
 * tag. Falls back to the production origin so callers always get a
 * valid base URL even before the meta tag hydrates.
 */
export function getCandidatesOrigin(): string {
  const el =
    typeof document !== 'undefined'
      ? document.querySelector<HTMLMetaElement>('meta[name="site-params"]')
      : null;
  if (el) {
    try {
      const d = JSON.parse(el.content) as { candidatesAPIURL?: string };
      if (d.candidatesAPIURL) return d.candidatesAPIURL.replace(/\/$/, '');
    } catch {
      /* fall through */
    }
  }
  return 'https://api.stawi.org';
}
