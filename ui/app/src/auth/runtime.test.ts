import { afterEach, describe, expect, it, vi } from 'vitest';

const created: Array<Record<string, unknown>> = [];
vi.mock('@stawi/auth-runtime', () => ({
  createAuthRuntime: (cfg: Record<string, unknown>) => {
    created.push(cfg);
    return { destroy: () => undefined };
  },
}));

import {
  __resetAuthRuntimeForTests,
  authRuntime,
  logoutRedirectURI,
  opportunitiesAuthScopes,
} from './runtime';

afterEach(() => {
  __resetAuthRuntimeForTests();
  created.length = 0;
});

describe('opportunities auth runtime', () => {
  it('requests only scopes allowed by the OAuth client', () => {
    expect(opportunitiesAuthScopes).toEqual(['openid', 'profile', 'offline_access']);
  });

  // Hydra accepts only the post-logout URI registered on the client, the
  // site root; the library default (the current page) would be refused on
  // every other page and sign-out would end on Hydra's error page.
  it('returns to the site root after sign-out, whatever page signs out', () => {
    window.history.pushState({}, '', '/dashboard/?tab=cv#x');
    authRuntime();
    expect(created).toHaveLength(1);
    expect(created[0]!.logoutRedirectUri).toBe(`${window.location.origin}/`);
    expect(logoutRedirectURI()).toBe(`${window.location.origin}/`);
    window.history.pushState({}, '', '/');
  });
});
