/**
 * Paddle Checkout for card payments (Paddle Billing, Paddle.js v2).
 *
 * service-payment's Paddle worker opens a Paddle transaction for the payer's
 * card prompt; its payment link is this site's /pay/ page with
 * `?_ptxn=txn_…`. Paddle.js, initialised here with the public client-side
 * token, opens the overlay checkout for that transaction by itself. The
 * payment is confirmed only by Paddle's signed webhook to service-payment:
 * this page never tells anyone the payment succeeded, it only sends the
 * payer on to where the confirmation is shown (the hosted checkout session
 * page, which waits for the webhook, then returns to the dashboard).
 */

/** Paddle.js v2, loaded from Paddle's CDN as Paddle requires. */
export const PADDLE_JS_URL = 'https://cdn.paddle.com/paddle/v2/paddle.js';

export type PaddleEnvironment = 'sandbox' | 'production';

/** Where the payer goes when no (trusted) return URL came with the transaction. */
export const FALLBACK_SUCCESS_PATH = '/dashboard/?billing=success';
export const FALLBACK_CANCEL_PATH = '/dashboard/#billing';

/** Hosts a return URL may point at besides this site itself. */
const TRUSTED_RETURN_HOSTS = ['pay.stawi.org', 'stawicv.com', 'www.stawicv.com'];

export interface PaddleEventData {
  transaction_id?: string;
  status?: string;
  custom_data?: Record<string, unknown> | null;
}

export interface PaddleEvent {
  name?: string;
  data?: PaddleEventData;
}

export interface PaddleCheckoutSettings {
  displayMode?: 'overlay' | 'inline';
  variant?: 'one-page' | 'multi-page';
  allowLogout?: boolean;
  theme?: 'light' | 'dark';
  locale?: string;
}

export interface PaddleGlobal {
  Environment: { set(env: string): void };
  Initialize(options: {
    token: string;
    eventCallback?: (event: PaddleEvent) => void;
    checkout?: { settings?: PaddleCheckoutSettings };
  }): void;
  Checkout: {
    open(options: { transactionId: string; settings?: PaddleCheckoutSettings }): void;
    close?(): void;
  };
}

declare global {
  interface Window {
    Paddle?: PaddleGlobal;
  }
}

/** The transaction Paddle put in the payment link, or '' when absent or malformed. */
export function transactionIdFrom(search: string): string {
  const id = new URLSearchParams(search).get('_ptxn') ?? '';
  return /^txn_[a-z0-9]{10,64}$/i.test(id) ? id : '';
}

/** The environment from site config; anything but "production" is the sandbox. */
export function paddleEnvironment(value: string | undefined): PaddleEnvironment {
  return (value ?? '').trim().toLowerCase() === 'production' ? 'production' : 'sandbox';
}

/**
 * A return URL from the transaction's custom data, if it is safe to send the
 * payer to: https on a trusted host (or this site). Anything else would turn
 * this page into an open redirect for whoever can craft a transaction link.
 */
export function trustedReturnURL(raw: unknown, origin: string): string {
  if (typeof raw !== 'string' || raw.trim() === '') return '';
  let url: URL;
  try {
    url = new URL(raw, origin);
  } catch {
    return '';
  }
  if (url.origin === origin) return url.toString();
  if (url.protocol !== 'https:') return '';
  return TRUSTED_RETURN_HOSTS.includes(url.hostname) ? url.toString() : '';
}

/** Where to send the payer once Paddle reports the checkout completed. */
export function successTarget(data: PaddleEventData | undefined, origin: string): string {
  return trustedReturnURL(data?.custom_data?.success_url, origin) || FALLBACK_SUCCESS_PATH;
}

/** Where "back" goes when the payer leaves without paying. */
export function cancelTarget(data: PaddleEventData | undefined, origin: string): string {
  return trustedReturnURL(data?.custom_data?.cancel_url, origin) || FALLBACK_CANCEL_PATH;
}

let loading: Promise<PaddleGlobal> | null = null;

/** Load Paddle.js once per page. */
export function loadPaddle(doc: Document = document): Promise<PaddleGlobal> {
  if (typeof window !== 'undefined' && window.Paddle) return Promise.resolve(window.Paddle);
  if (loading) return loading;
  loading = new Promise<PaddleGlobal>((resolve, reject) => {
    const script = doc.createElement('script');
    script.src = PADDLE_JS_URL;
    script.async = true;
    script.onload = () => {
      if (window.Paddle) resolve(window.Paddle);
      else reject(new Error('Paddle.js loaded without a Paddle global'));
    };
    script.onerror = () => {
      loading = null;
      reject(new Error('Paddle.js could not be loaded'));
    };
    doc.head.appendChild(script);
  });
  return loading;
}

/** Test seam. */
export function __resetPaddleLoaderForTests(): void {
  loading = null;
}
