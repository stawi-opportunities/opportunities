import { useEffect, useRef } from 'react';
import { mount, type MountHandle } from '@stawi/profile';
import { adminPanelURL, getConfig } from '@/utils/config';
import { authRuntime } from '@/auth/runtime';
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

  useEffect(() => {
    const host = hostRef.current;
    if (!host) return;

    // Remount when theme flips so tokens/CSS stay correct.
    handleRef.current?.unmount();
    handleRef.current = null;
    host.replaceChildren();

    const cfg = getConfig();
    let stopRelabel: () => void = () => undefined;
    try {
      handleRef.current = mount({
        target: host,
        runtime: authRuntime(),
        installationId: cfg.oidcInstallationID,
        clientId: cfg.oidcClientID,
        idpBaseUrl: cfg.oidcIssuer,
        apiBaseUrl: cfg.candidatesAPIURL,
        theme: resolvedTheme === 'dark' ? 'dark' : 'light',
        tokens: profileWidgetTokens,
        css: profileWidgetCSS,
        // The widget shows this link to owners and admins (token roles). The
        // console's own gate refuses anyone who is not a Stawi CV operator.
        adminPanelUrl: adminPanelURL(window.location.origin),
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
