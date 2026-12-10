import { useEffect, useState } from 'react';
import { authRuntime } from '@/auth/runtime';

/** Token roles that may open the admin settings panel. */
export const ADMIN_PANEL_ROLES = ['owner', 'admin', 'internal'];

/** True when `roles` may open the admin settings panel. */
export function hasAdminPanelRole(roles: readonly string[]): boolean {
  return roles.some((r) => ADMIN_PANEL_ROLES.includes(r));
}

/** `#stawi-admin` or `#stawi-admin/<section>` (with or without the `#`). */
export function isAdminPanelHash(hash: string): boolean {
  const h = hash.replace(/^#/, '').split('?')[0] ?? '';
  return h === 'stawi-admin' || h.startsWith('stawi-admin/');
}

/**
 * The signed-in token's roles: null until known, empty while signed out.
 * Follows sign-in and sign-out; roles that arrive after the session ended
 * are dropped.
 */
export function useTokenRoles(): string[] | null {
  const [roles, setRoles] = useState<string[] | null>(null);
  useEffect(() => {
    let live = true;
    const runtime = authRuntime();
    const state = () => runtime.getState();
    const check = () => {
      const s = state();
      if (s === 'unauthenticated' || s === 'error') {
        setRoles([]);
        return;
      }
      if (s !== 'authenticated') return;
      runtime.getRoles().then(
        (r) => live && setRoles(state() === 'authenticated' ? r : []),
        () => live && setRoles([])
      );
    };
    const off = runtime.onAuthStateChange(check);
    check();
    return () => {
      live = false;
      off();
    };
  }, []);
  return roles;
}
