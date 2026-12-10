import { useEffect, useState } from 'react';

/**
 * Window event fired when the admin settings panel closes. Closing drops the
 * #stawi-admin hash with history.replaceState, which fires no hashchange, so
 * pages that read the hash listen for this too.
 */
export const ADMIN_PANEL_CLOSED = 'stawi-admin:closed';

/** `location.hash`, kept current on hashchange and when the admin panel closes. */
export function useLocationHash(): string {
  const [hash, setHash] = useState(() =>
    typeof window !== 'undefined' ? window.location.hash : ''
  );
  useEffect(() => {
    const sync = () => setHash(window.location.hash);
    window.addEventListener('hashchange', sync);
    window.addEventListener(ADMIN_PANEL_CLOSED, sync);
    return () => {
      window.removeEventListener('hashchange', sync);
      window.removeEventListener(ADMIN_PANEL_CLOSED, sync);
    };
  }, []);
  return hash;
}
