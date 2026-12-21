import { useEffect, useRef } from 'react';
import { mount, type MountHandle } from '@stawi/profile';
import { getConfig } from '@/utils/config';
import { openAdminPanel, setAdminPanelTheme, watchAdminPanelHash } from '@/admin/admin-panel';
import { authRuntime } from '@/auth/runtime';
import { ensureSignedIn } from '@/auth/signIn';
import { profileWidgetTokens, profileWidgetCSS } from '@/theme/profile-widget';
import { relabelProfileSignIn } from '@/theme/profile-labels';
import { useTheme } from '@/providers/ThemeProvider';

/**
 * Site-header account control via @stawi/profile.
 *
 * - Unauthenticated → Sign-in button
 * - Authenticated → circular avatar (picture / Gravatar / initials) + popover
 *
 * Profile is only mounted here (not in the dashboard drawer/sidebar).
 */
export function StawiAuth() {
  const hostRef = useRef<HTMLDivElement | null>(null);
  const handleRef = useRef<MountHandle | null>(null);
  const { resolved: resolvedTheme } = useTheme();
  const theme: 'light' | 'dark' = resolvedTheme === 'dark' ? 'dark' : 'light';
  const themeRef = useRef(theme);
  themeRef.current = theme;

  // A #stawi-admin link (or a sign-in that returned to one) opens the panel.
  useEffect(() => watchAdminPanelHash(() => themeRef.current), []);
  useEffect(() => setAdminPanelTheme(theme), [theme]);

  useEffect(() => {
    const host = hostRef.current;
    if (!host) return;

    // Remount when theme flips so tokens/CSS stay correct.
    handleRef.current?.unmount();
    handleRef.current = null;
    host.replaceChildren();

    const cfg = getConfig();
    const runtime = authRuntime();
    // @stawi/profile's sign-in button calls runtime.ensureAuthenticated();
    // wrap it so a post-logout click still asks the IdP for an account.
    const profileRuntime = {
      ...runtime,
      ensureAuthenticated: () => ensureSignedIn(runtime),
    };
    let stopRelabel: () => void = () => undefined;
    try {
      handleRef.current = mount({
        target: host,
        runtime: profileRuntime,
        installationId: cfg.oidcInstallationID,
        clientId: cfg.oidcClientID,
        idpBaseUrl: cfg.oidcIssuer,
        apiBaseUrl: cfg.candidatesAPIURL,
        theme: resolvedTheme === 'dark' ? 'dark' : 'light',
        tokens: profileWidgetTokens,
        css: profileWidgetCSS,
        // "Admin settings" in the menu, for owners, admins and platform
        // operators (token roles): opens the floating admin panel over this
        // page. It takes the place of the menu link to /admin/, which is
        // still served for the full operator console.
        adminPanel: () => openAdminPanel(themeRef.current),
        // Fall back to Gravatar when the profile has no uploaded photo.
        gravatar: true,
        // No onLogout: the widget signs out with redirectToIdP, so the page
        // is already on its way to Hydra's end-session endpoint, which
        // returns to "/". Navigating here as well would cancel that and
        // leave Hydra's session alive.
        onError: (err) => {
          console.error('[stawi/profile] onError:', err);
        },
      });
      stopRelabel = relabelProfileSignIn(host);
    } catch (err) {
      console.error('[stawi/profile] mount failed:', err);
    }

    return () => {
      stopRelabel();
      handleRef.current?.unmount();
      handleRef.current = null;
    };
  }, [resolvedTheme]);

  return (
    <div className="relative flex min-h-10 min-w-10 items-center justify-end">
      <div ref={hostRef} className="flex items-center" />
    </div>
  );
}
