import { describe, expect, it, vi } from 'vitest';
import { render } from '@testing-library/react';

// @stawi/profile is an external package: capture what the site passes to it.
type MountOpts = {
  onLogout?: () => void;
  runtime?: unknown;
  adminPanelUrl?: string;
  adminPanel?: () => void;
};
const mounts: MountOpts[] = [];
vi.mock('@stawi/profile', () => ({
  mount: (opts: MountOpts) => {
    mounts.push(opts);
    return { unmount: () => undefined };
  },
}));
vi.mock('@/auth/runtime', () => ({ authRuntime: () => ({ name: 'runtime' }) }));
const openAdminPanel = vi.fn();
vi.mock('@/admin/admin-panel', () => ({
  openAdminPanel: (...a: unknown[]) => openAdminPanel(...a),
  setAdminPanelTheme: () => undefined,
  watchAdminPanelHash: () => () => undefined,
}));
vi.mock('@/providers/ThemeProvider', () => ({ useTheme: () => ({ resolved: 'light' }) }));

import { StawiAuth } from '../StawiAuth';

describe('StawiAuth sign-out', () => {
  // The widget signs out with redirectToIdP, so the page is already
  // navigating to Hydra's end-session endpoint when onLogout runs. A second
  // navigation (the old `location.href = '/'`) would cancel it and leave
  // Hydra's session alive.
  it('leaves the post-sign-out navigation to the runtime (no onLogout)', () => {
    render(<StawiAuth />);
    expect(mounts.length).toBeGreaterThan(0);
    expect(mounts.at(-1)!.onLogout).toBeUndefined();
    // The widget signs out through the site's runtime (logoutRedirectUri = "/").
    expect(mounts.at(-1)!.runtime).toEqual({ name: 'runtime' });
  });
});

describe('StawiAuth admin settings', () => {
  // The widget shows "Admin settings" only to owners, admins and platform
  // operators; clicking it opens the floating admin panel over the page.
  it('passes adminPanel, which opens the panel in the site theme', () => {
    render(<StawiAuth />);
    const opts = mounts.at(-1)!;
    expect(opts.adminPanel).toBeTypeOf('function');
    // The menu item replaces the /admin/ link; the console is still served.
    expect(opts.adminPanelUrl).toBeUndefined();
    opts.adminPanel!();
    expect(openAdminPanel).toHaveBeenCalledWith('light');
  });
});
