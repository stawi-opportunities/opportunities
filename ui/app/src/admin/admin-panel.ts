import type { MountHandle } from '@stawi/admin';
import { authRuntime } from '@/auth/runtime';
import { getConfig } from '@/utils/config';
import { profileWidgetTokens } from '@/theme/profile-widget';
import { startLoginReturningTo } from '@/auth/startLogin';

// The floating admin settings panel (@stawi/admin in panel mode): partition
// details, members and roles, and the setup wizards services publish, over
// any page. The /admin/ console stays as it is.
//
// The widget is loaded on first use only, so visitors who never open it do
// not download it.

/** Token roles that may open the panel: partition owners and admins, and platform operators. */
const ADMIN_ROLES = ['owner', 'admin', 'internal'];

/** `#stawi-admin` or `#stawi-admin/<section>`: a link that opens the panel. */
const ADMIN_HASH = /^#stawi-admin(?:\/[\w-]*)?$/;

let panel: Promise<MountHandle> | null = null;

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

/** sessionStorage: the panel link (path + hash) we already sent to sign-in. */
export const SIGN_IN_ASKED_KEY = 'stawi.admin.signInAsked';

/** Links (path + hash) already sent to sign-in. */
function readMarker(): string[] {
  try {
    const v: unknown = JSON.parse(sessionStorage.getItem(SIGN_IN_ASKED_KEY) ?? '[]');
    return Array.isArray(v) ? v.filter((x): x is string => typeof x === 'string') : [];
  } catch {
    return [];
  }
}

function writeMarker(links: string[] | null): void {
  try {
    if (links === null) sessionStorage.removeItem(SIGN_IN_ASKED_KEY);
    else sessionStorage.setItem(SIGN_IN_ASKED_KEY, JSON.stringify(links));
  } catch {
    /* storage blocked: at worst sign-in is offered again on a reload */
  }
}

/**
 * Loads the panel when the URL carries its hash (a deep link, or the page a
 * sign-in returned to), for people allowed to use it. Someone signed out is
 * sent to sign in first and comes back to the dashboard with the panel open.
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
      // The dashboard is where the panel is restored after sign-in; other
      // pages lose their hash on the way back.
      const returnTo = `/dashboard/${hash}`;
      if (readMarker().includes(link)) return;
      // Sign-in leaves this page with its URL already swapped to returnTo,
      // so Back from the sign-in page comes back as either one.
      writeMarker([link, returnTo]);
      void startLoginReturningTo(() => runtime.ensureAuthenticated(), returnTo);
      return;
    }
    if (state !== 'authenticated') return;
    writeMarker(null);
    const roles = await runtime.getRoles().catch(() => [] as string[]);
    if (!roles.some((r) => ADMIN_ROLES.includes(r))) return;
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
