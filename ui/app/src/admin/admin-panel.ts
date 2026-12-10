import type { MountHandle } from '@stawi/admin';
import { authRuntime } from '@/auth/runtime';
import { getConfig } from '@/utils/config';
import { profileWidgetTokens } from '@/theme/profile-widget';
import { startLoginReturningTo } from '@/auth/startLogin';
import { hasAdminPanelRole } from '@/auth/tokenRoles';
import { readSignInAsked, writeSignInAsked } from './sign-in-marker';
import { ADMIN_PANEL_CLOSED } from './events';

export { SIGN_IN_ASKED_KEY } from './sign-in-marker';

// The floating admin settings panel (@stawi/admin in panel mode): partition
// details, members and roles, and the setup wizards services publish, over
// any page. The /admin/ console stays as it is.
//
// The widget is loaded on first use only, so visitors who never open it do
// not download it.

/** `#stawi-admin` or `#stawi-admin/<section>`: a link that opens the panel. */
const ADMIN_HASH = /^#stawi-admin(?:\/[\w-]*)?$/;

let panel: Promise<MountHandle> | null = null;

/**
 * Fires ADMIN_PANEL_CLOSED whenever the open panel closes. The widget has no
 * close callback; its shadow root re-renders on open and close, so each
 * change there is a moment to compare.
 */
function announceClose(handle: MountHandle): void {
  const root = document.querySelector('[data-stawi-admin]')?.shadowRoot;
  if (!root) return;
  let open = handle.isOpen();
  new MutationObserver(() => {
    const now = handle.isOpen();
    if (open && !now) window.dispatchEvent(new Event(ADMIN_PANEL_CLOSED));
    open = now;
  }).observe(root, { childList: true, subtree: true });
}

function loadPanel(theme: 'light' | 'dark'): Promise<MountHandle> {
  panel ??= import('@stawi/admin')
    .then(({ mount }) =>
      mount({
        runtime: authRuntime(),
        apiBaseUrl: getConfig().candidatesAPIURL.trim().replace(/\/+$/, ''),
        mode: 'panel',
        theme,
        // Same --aiw-* tokens as the profile widget, so both follow the site theme.
        tokens: profileWidgetTokens,
      })
    )
    .then((handle) => {
      announceClose(handle);
      return handle;
    })
    .catch((err: unknown) => {
      panel = null;
      throw err;
    });
  return panel;
}

/** Opens the panel, at `section` when given (e.g. "payments"). */
export function openAdminPanel(theme: 'light' | 'dark', section?: string): void {
  loadPanel(theme).then(
    (h) => h.open(section),
    (err: unknown) => console.error('[stawi/admin] could not load the admin panel:', err)
  );
}

/** Keeps the panel's colour scheme on the site's light/dark switch. */
export function setAdminPanelTheme(theme: 'light' | 'dark'): void {
  document.querySelector('[data-stawi-admin]')?.setAttribute('data-theme', theme);
}

/**
 * Loads the panel when the URL carries its hash (a deep link, or the page a
 * sign-in returned to), for people allowed to use it. Someone signed out is
 * sent to sign in first and comes back to the same link with the panel open.
 * Once loaded, the widget follows the hash itself. Returns the cleanup.
 */
export function watchAdminPanelHash(theme: () => 'light' | 'dark'): () => void {
  const check = async () => {
    if (panel || !ADMIN_HASH.test(window.location.hash)) return;
    const runtime = authRuntime();
    const state = runtime.getState();
    if (state === 'unauthenticated') {
      // Signed out on a panel link: sign in and come back to it. Asked once
      // per link, across reloads too (Back from the sign-in page reloads
      // this one), so a refused sign-in never loops.
      const { pathname, search, hash } = window.location;
      const link = pathname + search + hash;
      if (readSignInAsked().includes(link)) return;
      writeSignInAsked([link]);
      // Sign-in comes back to this very link (the callback keeps a panel
      // link for its roles), where the panel opens.
      void startLoginReturningTo(() => runtime.ensureAuthenticated(), link);
      return;
    }
    if (state !== 'authenticated') return;
    writeSignInAsked(null);
    const roles = await runtime.getRoles().catch(() => [] as string[]);
    if (!hasAdminPanelRole(roles)) return;
    loadPanel(theme()).catch((err: unknown) =>
      console.error('[stawi/admin] could not load the admin panel:', err)
    );
  };
  const onHash = () => void check();
  window.addEventListener('hashchange', onHash);
  // On a fresh page the session is still loading: check again once it has
  // settled either way.
  const offAuth = authRuntime().onAuthStateChange((s) => {
    if (s === 'authenticated' || s === 'unauthenticated') void check();
  });
  void check();
  return () => {
    window.removeEventListener('hashchange', onHash);
    offAuth();
  };
}

/** Test seam: forget the loaded panel. */
export function __resetAdminPanelForTests(): void {
  panel = null;
}
