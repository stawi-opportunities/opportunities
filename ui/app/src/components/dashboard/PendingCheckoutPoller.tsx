import { useEffect, useRef, useState } from 'react';
import { useQueryClient } from '@tanstack/react-query';
import { pollCheckoutStatus } from '@/api/billing';
import { fetchMeSubscription } from '@/api/profile';
import { CelebrationOverlay } from '@/components/dashboard/CelebrationOverlay';
import { useI18n } from '@/i18n/I18nProvider';
import { QUERY_KEYS } from '@/constants/queryKeys';
import { clearPendingPrompt, PENDING_PROMPT_KEY, startCheckoutAndNavigate } from '@/utils/checkout';
import { checkoutRefusal } from '@/utils/checkoutRefusal';
import { Button } from '@/components/ui/Button';
import { useSubscription } from '@/hooks/useSubscription';
import { isPaidSubscriptionStatus } from '@/hooks/useSubscriptionGate';
import { normalizePlan } from '@/utils/plans';
import { reportPurchaseRef } from '@/components/dashboard/ReportPurchaseNotice';

type Phase = 'idle' | 'polling' | 'resume' | 'paid' | 'failed' | 'success';

/** Recovery poll: every FAST_POLL_MS for the first FAST_POLL_WINDOW_MS. */
export const FAST_POLL_MS = 4_000;
export const FAST_POLL_WINDOW_MS = 3 * 60 * 1000;
/**
 * Once the "finish payment" banner is up and the fast window is over, a
 * slow poll (and a check whenever the tab comes back into view) keeps going
 * until SLOW_POLL_WINDOW_MS, so a late approval on the phone still opens
 * the dashboard without a manual refresh.
 */
export const SLOW_POLL_MS = 30_000;
export const SLOW_POLL_WINDOW_MS = 30 * 60 * 1000;

const ONBOARDING_PATH = '/onboarding/';

/**
 * Checkout recovery — waits for billing to confirm payment AND for matching
 * entitlement (/me/subscription status=active) before treating the user as
 * subscribed. Product dashboard must not open on ?billing=success alone.
 *
 *   ?billing=success[&prompt_id=]  — return from pay.stawi.org
 *   ?billing=pending&prompt_id=    — rare: pay URL not ready at create
 *   ?billing=failed                — pay failed; retry or onboarding
 *
 * Only the explicit ?billing=pending recovery opens the pay page by
 * itself. An ordinary visit with a checkout still awaiting payment (only
 * the stashed prompt id) offers it with a button instead: the pay page may
 * send the payer straight on to the card processor, so opening it here
 * would trap a payer who pressed Back from there.
 */
export function PendingCheckoutPoller() {
  const qc = useQueryClient();
  const { t } = useI18n();
  const subQ = useSubscription();
  const [phase, setPhase] = useState<Phase>('idle');
  const [error, setError] = useState<string | null>(null);
  const [retryBusy, setRetryBusy] = useState(false);
  // The pay page an ordinary visit offers (phase 'resume').
  const [resumeURL, setResumeURL] = useState<string | null>(null);
  // Set when the payer dismisses that offer: the poll stops.
  const dismissed = useRef(false);
  // The checkout query as the page was opened, read once before any effect
  // can strip it from the address bar.
  const [opened] = useState(() => window.location.search);
  // A CV report is not a plan: ReportPurchaseNotice says how it went.
  const [reportReturn] = useState(() => reportPurchaseRef() !== null);

  // Entitlement already active and this is not a checkout return: nothing
  // to confirm. Forget the pending prompt too, or the recovery poll would
  // find it, see the paid checkout's pay URL and open the receipt again
  // (the receipt then sends the payer back here: an endless loop).
  useEffect(() => {
    if (reportReturn || phase !== 'idle' || !isPaidSubscriptionStatus(subQ.data?.status)) return;
    if (isSuccessCheckoutReturn(new URLSearchParams(opened))) return;
    clearPendingPrompt();
    cleanCheckoutQuery();
  }, [subQ.data?.status, phase, opened, reportReturn]);

  useEffect(() => {
    if (reportReturn) return;
    const params = new URLSearchParams(opened);
    const billing = isSuccessCheckoutReturn(params) ? 'success' : params.get('billing');
    const urlPromptId = params.get('prompt_id');
    const stashed = readStash();
    // The hosted checkout returns ?session=<ref>: billing's checkout session
    // ref, which is the prompt id the status poll takes.
    const returnedRef = billing === 'success' ? params.get('session') : null;
    const promptId = urlPromptId ?? returnedRef ?? stashed;

    // ── Return from a cancelled checkout ───────────────────────────
    // The payer closed the payment page: forget the pending prompt and
    // leave the dashboard as an ordinary visit (no waiting, no re-opening
    // the option they just cancelled).
    if (isCancelledCheckoutReturn(params)) {
      clearPendingPrompt();
      setPhase('idle');
      setError(null);
      cleanCheckoutQuery();
      return;
    }

    // ── Return from hosted checkout ─────────────────────────────────
    if (billing === 'success') {
      clearPendingPrompt();
      setPhase('polling');
      let cancelled = false;
      void (async () => {
        // 1) Drive checkout activation if webhook is slow.
        if (promptId) {
          const deadline = Date.now() + 45_000;
          while (!cancelled && Date.now() < deadline) {
            try {
              const res = await pollCheckoutStatus(promptId);
              if (res.status === 'failed') {
                if (!cancelled) {
                  setError(res.error || "Payment didn't complete.");
                  setPhase('failed');
                }
                return;
              }
              if (res.status === 'paid') break;
            } catch {
              /* keep trying */
            }
            await sleep(2_000);
          }
        }
        // 2) Wait until matching entitlement is active (billing confirmed).
        const subOk = await waitForActiveSubscription(qc, () => cancelled);
        if (cancelled) return;
        if (!subOk) {
          setError(
            'Payment may have succeeded, but subscription is not active yet. Try again or finish setup.'
          );
          setPhase('failed');
          return;
        }
        setPhase('success');
        // Clean URL so refresh doesn't re-enter confirm loop.
        cleanCheckoutQuery();
      })();
      return () => {
        cancelled = true;
      };
    }

    // ── Failed (no fresh prompt) ────────────────────────────────────
    if (billing === 'failed' && !urlPromptId) {
      clearPendingPrompt();
      setPhase('failed');
      setError("Payment didn't complete.");
      return;
    }

    // ── Pending recovery (or stash after refresh) ───────────────────
    if (!promptId) return;
    if (urlPromptId) stash(urlPromptId);
    // Only ?billing=pending&prompt_id= opens the pay page by itself.
    const explicitRecovery = billing === 'pending' && !!urlPromptId;

    let cancelled = false;
    let offered = false;
    let inFlight = false;
    let timer: ReturnType<typeof setTimeout> | undefined;
    setPhase('polling');
    const start = Date.now();

    const schedule = (ms: number) => {
      clearTimeout(timer);
      timer = setTimeout(() => void tick(), ms);
    };

    const tick = async () => {
      if (cancelled || dismissed.current || inFlight) return;
      inFlight = true;
      try {
        const res = await pollCheckoutStatus(promptId);
        if (cancelled || dismissed.current) return;
        if (res.status === 'paid') {
          clearPendingPrompt();
          const subOk = await waitForActiveSubscription(qc, () => cancelled);
          if (cancelled) return;
          if (!subOk) {
            setError(
              'Payment received, but subscription is not active yet. Contact support if this persists.'
            );
            setPhase('failed');
            return;
          }
          setPhase('paid');
          replaceBillingQuery('success', promptId);
          return;
        }
        if (res.status === 'failed') {
          clearPendingPrompt();
          setError(res.error || "Payment didn't complete.");
          setPhase('failed');
          replaceBillingQuery('failed');
          return;
        }
        // Only a checkout still waiting for its payment goes back to the pay
        // page; a paid or failed one never does (the receipt would send the
        // payer straight back here).
        if (res.redirect_url && isAwaitingPayment(res.status)) {
          stash(promptId);
          if (explicitRecovery) {
            window.location.assign(res.redirect_url);
            return;
          }
          // Offer it; keep polling so an approval elsewhere still lands.
          offered = true;
          setResumeURL(res.redirect_url);
          setPhase('resume');
        }
      } catch {
        /* transient */
      } finally {
        inFlight = false;
      }
      if (cancelled || dismissed.current) return;
      const elapsed = Date.now() - start;
      if (elapsed <= FAST_POLL_WINDOW_MS) {
        schedule(FAST_POLL_MS);
        return;
      }
      if (!offered) {
        setError("We're still waiting for your payment provider. Try again below.");
        setPhase('failed');
        clearPendingPrompt();
        return;
      }
      // The offer stays; the poll slows down (and pauses while the tab is
      // hidden: the visibility listener checks again on return).
      if (elapsed <= SLOW_POLL_WINDOW_MS && document.visibilityState !== 'hidden') {
        schedule(SLOW_POLL_MS);
      }
    };

    // A payer who approved on their phone and comes back to this tab sees
    // the result at once.
    const onVisible = () => {
      if (document.visibilityState !== 'visible' || !offered) return;
      if (Date.now() - start > SLOW_POLL_WINDOW_MS) return;
      clearTimeout(timer);
      void tick();
    };
    document.addEventListener('visibilitychange', onVisible);
    window.addEventListener('focus', onVisible);

    void tick();
    return () => {
      cancelled = true;
      clearTimeout(timer);
      document.removeEventListener('visibilitychange', onVisible);
      window.removeEventListener('focus', onVisible);
    };
  }, [qc, opened, reportReturn]);

  const retry = async () => {
    const plan = normalizePlan(subQ.data?.plan ?? null);
    if (!plan) {
      window.location.assign('/onboarding/');
      return;
    }
    setRetryBusy(true);
    setError(null);
    try {
      await startCheckoutAndNavigate({ plan_id: plan }, { priceShown: false });
    } catch (e) {
      setError(checkoutRefusal(e) ?? (e instanceof Error ? e.message : 'Could not open checkout.'));
      setRetryBusy(false);
    }
  };

  if (phase === 'idle') return null;
  if (phase === 'paid' || phase === 'success') {
    // Entitlement is active — full page reload picks up allowed dashboard.
    return (
      <CelebrationOverlay
        t={t}
        plan={normalizePlan(subQ.data?.plan ?? null)}
        onDismiss={() => {
          // One-time WhatsApp step; it forwards to the dashboard when the
          // user has already decided.
          window.location.replace('/welcome/whatsapp/');
        }}
      />
    );
  }
  if (phase === 'resume' && resumeURL) {
    return (
      <div
        className="mt-4 rounded-md border border-info/30 bg-info-soft p-4 text-sm text-info-ink"
        role="status"
        data-testid="finish-payment"
      >
        <p className="font-semibold">{t('dash.finishPaymentTitle')}</p>
        <p className="mt-1">{t('dash.finishPaymentBody')}</p>
        <div className="mt-3 flex flex-wrap gap-2">
          <Button
            variant="primary"
            size="sm"
            type="button"
            onClick={() => window.location.assign(resumeURL)}
          >
            {t('dash.finishPaymentCta')}
          </Button>
          <Button
            variant="secondary"
            size="sm"
            type="button"
            onClick={() => {
              dismissed.current = true;
              clearPendingPrompt();
              setResumeURL(null);
              setPhase('idle');
            }}
          >
            {t('dash.finishPaymentDismiss')}
          </Button>
        </div>
      </div>
    );
  }
  if (phase === 'failed') {
    return (
      <div className="mt-4 rounded-md border border-warning/30 bg-warning-soft p-4 text-sm text-warning-ink">
        <p>{error ?? "Payment didn't complete."}</p>
        <div className="mt-3 flex flex-wrap gap-2">
          <Button
            variant="primary"
            size="sm"
            type="button"
            disabled={retryBusy}
            onClick={() => void retry()}
          >
            {retryBusy ? 'Opening payment…' : 'Retry payment'}
          </Button>
          <Button
            variant="secondary"
            size="sm"
            type="button"
            onClick={() => window.location.replace(ONBOARDING_PATH)}
          >
            Back to setup
          </Button>
        </div>
      </div>
    );
  }
  return (
    <div
      className="mt-4 flex items-center gap-3 rounded-md border border-info/30 bg-info-soft p-4 text-sm text-info-ink"
      role="status"
      aria-live="polite"
    >
      <div className="h-4 w-4 animate-spin rounded-full border-2 border-brand border-t-transparent dark:border-t-transparent" />
      Confirming payment with billing — the dashboard opens only when your subscription is active.
    </div>
  );
}

/** True when the URL is the return from a checkout the payer cancelled. */
export function isCancelledCheckoutReturn(params: URLSearchParams): boolean {
  const status = (params.get('status') ?? '').toLowerCase();
  const billing = (params.get('billing') ?? '').toLowerCase();
  return (
    status === 'cancelled' ||
    status === 'canceled' ||
    billing === 'cancelled' ||
    billing === 'canceled' ||
    params.get('cancelled') === '1'
  );
}

/**
 * True when the URL is the return from a paid hosted checkout: the product's
 * ?billing=success, or the checkout page's own session=…&status=completed.
 * Access still comes only from the server (checkout status, /me/subscription).
 */
export function isSuccessCheckoutReturn(params: URLSearchParams): boolean {
  if ((params.get('billing') ?? '').toLowerCase() === 'success') return true;
  return (params.get('status') ?? '').toLowerCase() === 'completed' && params.has('session');
}

/** A checkout whose payment has not happened yet (its pay page is still useful). */
function isAwaitingPayment(status: string | undefined): boolean {
  return status === 'pending' || status === 'redirect';
}

/** Drops the checkout query from the address bar. */
export function cleanCheckoutQuery(): void {
  const u = new URL(window.location.href);
  for (const k of ['billing', 'prompt_id', 'session', 'status', 'cancelled']) {
    u.searchParams.delete(k);
  }
  window.history.replaceState(null, '', u.pathname + u.search + u.hash);
}

/** Poll checkout activation + /me/subscription until status is active. */
async function waitForActiveSubscription(
  qc: ReturnType<typeof useQueryClient>,
  isCancelled: () => boolean,
  maxMs = 60_000
): Promise<boolean> {
  const deadline = Date.now() + maxMs;
  while (!isCancelled() && Date.now() < deadline) {
    try {
      await qc.invalidateQueries({ queryKey: QUERY_KEYS.SUBSCRIPTION });
      const sub = await fetchMeSubscription();
      if (isPaidSubscriptionStatus(sub.status)) return true;
    } catch {
      /* keep trying */
    }
    await sleep(2_000);
  }
  try {
    const sub = await fetchMeSubscription();
    return isPaidSubscriptionStatus(sub.status);
  } catch {
    return false;
  }
}

function readStash(): string | null {
  try {
    return localStorage.getItem(PENDING_PROMPT_KEY);
  } catch {
    return null;
  }
}

function stash(id: string) {
  try {
    localStorage.setItem(PENDING_PROMPT_KEY, id);
  } catch {
    /* private mode */
  }
}

function replaceBillingQuery(billing: string, promptId?: string) {
  const u = new URL(window.location.href);
  u.searchParams.set('billing', billing);
  if (promptId) u.searchParams.set('prompt_id', promptId);
  else u.searchParams.delete('prompt_id');
  window.history.replaceState(null, '', u.pathname + u.search + u.hash);
}

function sleep(ms: number) {
  return new Promise((r) => setTimeout(r, ms));
}
