import { describe, expect, it, vi } from 'vitest';
import { render } from '@testing-library/react';

// @stawi/profile is an external package: capture what the site passes to it.
type MountOpts = { onLogout?: () => void; runtime?: unknown; adminPanelUrl?: string };
const mounts: MountOpts[] = [];
vi.mock('@stawi/profile', () => ({
  mount: (opts: MountOpts) => {
    mounts.push(opts);
    return { unmount: () => undefined };
  },
}));
vi.mock('@/auth/runtime', () => ({ authRuntime: () => ({ name: 'runtime' }) }));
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

describe('StawiAuth admin link', () => {
  // The widget shows the link only to owners and admins, and accepts only an
  // absolute http(s) URL (a relative "/admin/" would be dropped).
  it('passes the absolute URL of the admin console on this site', () => {
    render(<StawiAuth />);
    expect(mounts.at(-1)!.adminPanelUrl).toBe(`${window.location.origin}/admin/`);
    expect(mounts.at(-1)!.adminPanelUrl).toMatch(/^https?:\/\/[^/]+\/admin\/$/);
  });
});
