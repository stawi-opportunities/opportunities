import { createCheckout, type CheckoutCreateInput, type CheckoutResponse } from '@/api/billing';
import { assertShownPrice, atShownPrice, shownCharge } from '@/utils/priceChanged';

export const PENDING_PROMPT_KEY = 'stawi.billing.pending_prompt_id';

/** Open a hosted checkout page (one place, so tests can stub navigation). */
export function openPayPage(url: string): void {
  window.location.assign(url);
}

export function stashPendingPrompt(promptId: string | undefined | null): void {
  if (!promptId) return;
  try {
    localStorage.setItem(PENDING_PROMPT_KEY, promptId);
  } catch {
    /* private mode */
  }
}

export function clearPendingPrompt(): void {
  try {
    localStorage.removeItem(PENDING_PROMPT_KEY);
  } catch {
    /* ignore */
  }
}

/**
 * Start checkout and open hosted pay.stawi.org.
 *
 * Hosted checkout binds payment to **profile contacts** from ProfileService
 * only (email → card; phone → MoMo or card). Do not invent payer contact
 * details from OIDC claims or free-text that is not on the profile.
 *
 * Navigation priority (strict):
 *   1. Any non-empty redirect_url → pay.stawi.org (always)
 *   2. paid → dashboard success
 *   3. failed / missing URL → throw so the caller can show the error
 *   4. pending without URL → dashboard poller (last-resort recovery only)
 *
 * The checkout names the currency and the rate of the price on screen, so the
 * amount shown is the amount charged. A checkout for another amount than the
 * page shows is not opened (PriceChangedError); the next tap, knowing the
 * price, opens it. Where the tap (or the link that led here) did not show the
 * price, pass priceShown false: the pay page then shows it first, and nothing
 * is sent to the payer's phone before that.
 */
export async function startCheckoutAndNavigate(
  input: CheckoutCreateInput,
  { priceShown = true }: { priceShown?: boolean } = {}
): Promise<CheckoutResponse> {
  // Omit invented email/phone — pay.stawi.org loads contacts from the profile.
  const rest = { ...input };
  delete rest.email;
  delete rest.phone;
  // A rate named by the caller is the one of the price the buyer saw.
  if (!rest.rate_id) {
    const shown = await shownCharge(input.plan_id, input.currency);
    if (priceShown || !shown.rate_id) Object.assign(rest, shown);
  }
  let res: CheckoutResponse;
  try {
    res = await atShownPrice(input.plan_id, () => createCheckout(rest));
  } catch (e) {
    // Already subscribed → send them to the dashboard, not a new pay page.
    const msg = e instanceof Error ? e.message : String(e);
    if (/already_subscribed|already have an active/i.test(msg)) {
      clearPendingPrompt();
      window.location.assign('/dashboard/#billing');
      throw e;
    }
    throw e;
  }

  if (!res.error && !input.rate_id && (res.status === 'redirect' || res.status === 'pending')) {
    await assertShownPrice(input.plan_id, res, input.currency);
  }

  if (res.prompt_id) {
    stashPendingPrompt(res.prompt_id);
  }

  // Normalize possible response shapes from the gateway / auth runtime.
  const payURL = (res.redirect_url || '').trim();

  // 1. Happy path — always prefer a pay URL when present, regardless of status.
  if (payURL && !isOurReturnURL(payURL)) {
    window.location.assign(payURL);
    return res;
  }

  if (res.status === 'paid') {
    clearPendingPrompt();
    const q = res.prompt_id
      ? `?billing=success&prompt_id=${encodeURIComponent(res.prompt_id)}`
      : '?billing=success';
    window.location.assign(`/dashboard/${q}`);
    return res;
  }

  if (res.status === 'failed' || res.error) {
    clearPendingPrompt();
    throw new Error(res.error || 'Checkout failed. Please try again.');
  }

  // 2. Rare recovery — URL still materialising after the server short-poll.
  if (res.status === 'pending' && res.prompt_id) {
    window.location.assign(
      `/dashboard/?billing=pending&prompt_id=${encodeURIComponent(res.prompt_id)}`
    );
    return res;
  }

  clearPendingPrompt();
  throw new Error(res.error || 'Payment page was not ready. Please try again.');
}

/** True when the URL is our SPA return landing, not the hosted checkout page. */
function isOurReturnURL(u: string): boolean {
  return (
    u.includes('billing=success') ||
    u.includes('/dashboard/?billing=') ||
    u.includes('/dashboard?billing=')
  );
}
