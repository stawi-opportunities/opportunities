import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

const handle = { open: vi.fn(), close: vi.fn(), isOpen: vi.fn(), unmount: vi.fn() };
const mount = vi.fn((opts: Record<string, unknown>) => (void opts, handle));
vi.mock('@stawi/admin', () => ({ mount: (o: Record<string, unknown>) => mount(o) }));

let roles: string[] = ['owner'];
let state = 'authenticated';
let authListener: ((s: string) => void) | undefined;
const ensureAuthenticated = vi.fn(async () => undefined);
const runtime = {
  ensureAuthenticated,
  getState: () => state,
  getRoles: vi.fn(async () => roles),
  onAuthStateChange: (cb: (s: string) => void) => {
    authListener = cb;
    return () => {
      authListener = undefined;
    };
  },
};
vi.mock('@/auth/runtime', () => ({ authRuntime: () => runtime }));
const startLoginReturningTo = vi.fn(
  async (login: () => Promise<void>, to: string) => (void login, void to, { ok: true as const })
);
vi.mock('@/auth/startLogin', () => ({
  startLoginReturningTo: (login: () => Promise<void>, to: string) =>
    startLoginReturningTo(login, to),
}));

import {
  SIGN_IN_ASKED_KEY,
  __resetAdminPanelForTests,
  openAdminPanel,
  watchAdminPanelHash,
} from './admin-panel';

const flush = () => new Promise((r) => setTimeout(r, 0));

describe('admin panel', () => {
  beforeEach(() => {
    __resetAdminPanelForTests();
    mount.mockClear();
    handle.open.mockClear();
    startLoginReturningTo.mockClear();
    sessionStorage.clear();
    roles = ['owner'];
    state = 'authenticated';
    history.replaceState(null, '', '/');
  });
  afterEach(() => history.replaceState(null, '', '/'));

  it('mounts @stawi/admin once in panel mode on the shared runtime and opens it', async () => {
    openAdminPanel('dark');
    openAdminPanel('dark', 'payments');
    await flush();
    expect(mount).toHaveBeenCalledTimes(1);
    expect(mount.mock.calls[0]![0]).toMatchObject({
      runtime,
      apiBaseUrl: 'https://api.stawi.org',
      mode: 'panel',
      theme: 'dark',
    });
    expect(handle.open.mock.calls).toEqual([[undefined], ['payments']]);
  });

  it('announces when the open panel closes (its hash goes without a hashchange)', async () => {
    const host = document.createElement('div');
    host.setAttribute('data-stawi-admin', '');
    const root = host.attachShadow({ mode: 'open' });
    document.body.appendChild(host);
    let open = true;
    handle.isOpen.mockImplementation(() => open);
    const closed = vi.fn();
    window.addEventListener('stawi-admin:closed', closed);

    openAdminPanel('light');
    await flush();
    root.appendChild(document.createElement('div')); // a re-render while open
    await flush();
    expect(closed).not.toHaveBeenCalled();
    open = false;
    root.replaceChildren(); // the panel unmounts
    await flush();
    expect(closed).toHaveBeenCalledTimes(1);
    root.appendChild(document.createElement('span')); // still closed
    await flush();
    expect(closed).toHaveBeenCalledTimes(1);

    window.removeEventListener('stawi-admin:closed', closed);
    handle.isOpen.mockReset();
    host.remove();
  });

  it('tries again after a failed load', async () => {
    const err = vi.spyOn(console, 'error').mockImplementation(() => undefined);
    mount.mockImplementationOnce(() => {
      throw new Error('chunk failed');
    });
    openAdminPanel('light');
    await flush();
    expect(err).toHaveBeenCalled();
    openAdminPanel('light');
    await flush();
    expect(handle.open).toHaveBeenCalledTimes(1);
    err.mockRestore();
  });

  it('loads on a #stawi-admin link for an admin, now and on hash change', async () => {
    const stop = watchAdminPanelHash(() => 'light');
    await flush();
    expect(mount).not.toHaveBeenCalled();
    location.hash = '#stawi-admin/payments';
    window.dispatchEvent(new HashChangeEvent('hashchange'));
    await flush();
    expect(mount).toHaveBeenCalledTimes(1);
    stop();
  });

  it('does not load for someone who is not an owner or admin', async () => {
    roles = ['member', 'moderator'];
    history.replaceState(null, '', '/#stawi-admin');
    const stop = watchAdminPanelHash(() => 'light');
    await flush();
    expect(mount).not.toHaveBeenCalled();
    stop();
  });

  it('waits for the session on a fresh page', async () => {
    state = 'initializing';
    history.replaceState(null, '', '/jobs/#stawi-admin');
    const stop = watchAdminPanelHash(() => 'light');
    await flush();
    expect(mount).not.toHaveBeenCalled();
    state = 'authenticated';
    authListener?.('authenticated');
    await flush();
    expect(mount).toHaveBeenCalledTimes(1);
    stop();
    expect(authListener).toBeUndefined();
  });

  it('sends someone signed out on a panel link to sign in and back to the same link', async () => {
    state = 'unauthenticated';
    history.replaceState(null, '', '/jobs/?q=nurse#stawi-admin/payments');
    const stop = watchAdminPanelHash(() => 'light');
    await flush();
    expect(startLoginReturningTo).toHaveBeenCalledTimes(1);
    // The callback keeps a panel link for its roles, so it comes back here.
    expect(startLoginReturningTo.mock.calls[0]![1]).toBe('/jobs/?q=nurse#stawi-admin/payments');
    // The login it starts is the runtime's.
    await startLoginReturningTo.mock.calls[0]![0]();
    expect(ensureAuthenticated).toHaveBeenCalled();
    window.dispatchEvent(new HashChangeEvent('hashchange'));
    await flush();
    expect(startLoginReturningTo).toHaveBeenCalledTimes(1);
    expect(mount).not.toHaveBeenCalled();
    stop();
  });

  it('starts sign-in once the session settles as signed out, and only once', async () => {
    state = 'initializing';
    history.replaceState(null, '', '/jobs/?q=nurse#stawi-admin');
    const stop = watchAdminPanelHash(() => 'light');
    await flush();
    expect(startLoginReturningTo).not.toHaveBeenCalled();
    state = 'unauthenticated';
    authListener?.('unauthenticated');
    await flush();
    expect(startLoginReturningTo).toHaveBeenCalledTimes(1);
    authListener?.('unauthenticated');
    await flush();
    expect(startLoginReturningTo).toHaveBeenCalledTimes(1);
    stop();
    // Back from sign-in reloads the same link: no second sign-in.
    const back = watchAdminPanelHash(() => 'light');
    await flush();
    expect(startLoginReturningTo).toHaveBeenCalledTimes(1);
    back();
  });

  it('does not ask again after a reload of the same link (Back from sign-in)', async () => {
    state = 'unauthenticated';
    history.replaceState(null, '', '/jobs/?q=nurse#stawi-admin');
    sessionStorage.setItem(SIGN_IN_ASKED_KEY, JSON.stringify(['/jobs/?q=nurse#stawi-admin']));
    const stop = watchAdminPanelHash(() => 'light');
    await flush();
    expect(startLoginReturningTo).not.toHaveBeenCalled();
    stop();
    // A different panel link is a new request.
    history.replaceState(null, '', '/jobs/?q=nurse#stawi-admin/payments');
    const again = watchAdminPanelHash(() => 'light');
    await flush();
    expect(startLoginReturningTo).toHaveBeenCalledTimes(1);
    again();
  });

  it('forgets the request once signed in', async () => {
    sessionStorage.setItem(SIGN_IN_ASKED_KEY, JSON.stringify(['/dashboard/#stawi-admin']));
    history.replaceState(null, '', '/dashboard/#stawi-admin');
    const stop = watchAdminPanelHash(() => 'light');
    await flush();
    expect(sessionStorage.getItem(SIGN_IN_ASKED_KEY)).toBeNull();
    expect(mount).toHaveBeenCalledTimes(1);
    stop();
  });

  it('does not start sign-in while the session is still loading', async () => {
    state = 'initializing';
    history.replaceState(null, '', '/#stawi-admin');
    const stop = watchAdminPanelHash(() => 'light');
    await flush();
    expect(startLoginReturningTo).not.toHaveBeenCalled();
    stop();
  });

  it('ignores other hashes and stops listening when cleaned up', async () => {
    history.replaceState(null, '', '/#pricing');
    const stop = watchAdminPanelHash(() => 'light');
    await flush();
    stop();
    location.hash = '#stawi-admin';
    window.dispatchEvent(new HashChangeEvent('hashchange'));
    await flush();
    expect(mount).not.toHaveBeenCalled();
  });
});
