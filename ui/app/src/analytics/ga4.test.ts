// GA4 wrapper: tag loading, event forwarding and idempotence.

import { beforeEach, describe, expect, it, vi } from 'vitest';

vi.mock('@/utils/config', () => ({
  getConfig: () => ({ ga4MeasurementId: 'G-TEST' }),
}));

import { __resetGA4ForTests, initGA4, setGA4User, trackGA4 } from './ga4';

type Win = Window & { gtag?: (...args: unknown[]) => void; dataLayer?: unknown[] };

describe('ga4', () => {
  beforeEach(() => {
    __resetGA4ForTests();
    document.head.innerHTML = '';
    delete (window as Win).gtag;
    delete (window as Win).dataLayer;
  });

  it('loads the tag once with the configured id', () => {
    expect(initGA4()).toBe(true);
    expect(initGA4()).toBe(true);
    const scripts = document.querySelectorAll(
      'script[src*="googletagmanager.com/gtag/js?id=G-TEST"]'
    );
    expect(scripts.length).toBe(1);
  });

  it('forwards events and the user id once loaded', () => {
    initGA4();
    trackGA4('apply_click', { slug: 'job-1' });
    setGA4User('profile-1');
    const layer = (window as Win).dataLayer as unknown[][];
    expect(layer.some((a) => a[0] === 'event' && a[1] === 'apply_click')).toBe(true);
    expect(layer.some((a) => a[0] === 'set' && a[1] === 'user_id' && a[2] === 'profile-1')).toBe(
      true
    );
  });

  it('sends a page view on load and on navigation', () => {
    initGA4();
    window.dispatchEvent(new HashChangeEvent('hashchange'));
    const layer = (window as Win).dataLayer as unknown[][];
    const views = layer.filter((a) => a[0] === 'event' && a[1] === 'page_view');
    expect(views.length).toBeGreaterThanOrEqual(2);
  });

  it('is a no-op before init', () => {
    trackGA4('apply_click');
    setGA4User('profile-1');
    expect((window as Win).dataLayer).toBeUndefined();
  });
});
