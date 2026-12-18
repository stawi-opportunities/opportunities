// GA4 client-side wrapper.
//
// One gtag.js tag per page, loaded only when a measurement id is configured
// (branch previews and local dev stay silent). Page views are sent on the
// initial load and on every SPA navigation (hashchange / popstate), and the
// custom events fired through the analytics helpers are forwarded here with
// the same names and properties as PostHog, so both tools answer the same
// funnel questions.

import { getConfig } from '@/utils/config';

type Gtag = (...args: unknown[]) => void;

let initialised = false;
let loaded = false;

function gtag(): Gtag | null {
  return (window as unknown as { gtag?: Gtag }).gtag ?? null;
}

function pageView(): void {
  gtag()?.('event', 'page_view', {
    page_location: window.location.href,
    page_title: document.title,
  });
}

/**
 * Initialise GA4. Returns true when the tag was set up (or already was),
 * false when no measurement id is configured or while server-side rendering.
 * Idempotent: every React island can call it.
 */
export function initGA4(): boolean {
  if (initialised) return true;
  if (typeof window === 'undefined' || typeof document === 'undefined') return false;
  const { ga4MeasurementId } = getConfig();
  if (!ga4MeasurementId) return false;
  initialised = true;

  const w = window as unknown as { dataLayer?: unknown[]; gtag?: Gtag };
  w.dataLayer = w.dataLayer || [];
  w.gtag = function gtagShim() {
    // gtag.js reads the arguments object; eslint prefers rest params.
    // eslint-disable-next-line prefer-rest-params
    w.dataLayer!.push(arguments);
  };
  const script = document.createElement('script');
  script.async = true;
  script.src = `https://www.googletagmanager.com/gtag/js?id=${encodeURIComponent(ga4MeasurementId)}`;
  document.head.appendChild(script);
  w.gtag('js', new Date());
  // send_page_view false: page views are sent here so SPA navigations count.
  w.gtag('config', ga4MeasurementId, {
    anonymize_ip: true,
    send_page_view: false,
  });
  loaded = true;
  pageView();
  window.addEventListener('hashchange', pageView);
  window.addEventListener('popstate', pageView);
  return true;
}

/** Forward one event to GA4; a no-op until the tag is loaded. */
export function trackGA4(name: string, props?: Record<string, unknown>): void {
  if (!loaded) return;
  gtag()?.('event', name, props ?? {});
}

/** Attach the signed-in user to later events (null on sign-out). */
export function setGA4User(id: string | null): void {
  if (!loaded) return;
  gtag()?.('set', 'user_id', id ?? '');
}

/** Test seam: forget the module state between tests. */
export function __resetGA4ForTests(): void {
  initialised = false;
  loaded = false;
}
