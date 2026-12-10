import { afterEach, describe, expect, it, vi } from 'vitest';
import { act, render, screen } from '@testing-library/react';

let roles: string[] = [];
let state = 'authenticated';
let listener: ((s: string) => void) | undefined;
let pendingRoles: ((r: string[]) => void) | undefined;
let holdRoles = false;
vi.mock('@/auth/runtime', () => ({
  authRuntime: () => ({
    getState: () => state,
    getRoles: () =>
      holdRoles ? new Promise<string[]>((res) => (pendingRoles = res)) : Promise.resolve(roles),
    onAuthStateChange: (cb: (s: string) => void) => {
      listener = cb;
      return () => {
        listener = undefined;
      };
    },
  }),
}));

import { ReviewPostsLink } from '../ReviewPostsLink';

const settle = () => act(async () => undefined);
const review = () => screen.queryByRole('link', { name: 'Posts to review' });
const consoleLink = () => screen.queryByRole('link', { name: 'Operator console' });

describe('ReviewPostsLink', () => {
  afterEach(() => {
    roles = [];
    state = 'authenticated';
    holdRoles = false;
    pendingRoles = undefined;
  });

  it.each([
    ['owner', true, true],
    ['admin', true, true],
    ['moderator', true, false],
    ['internal', false, false],
    ['member', false, false],
  ])('%s: Posts to review %s, Operator console %s', async (role, showReview, showConsole) => {
    roles = [role];
    render(<ReviewPostsLink />);
    await settle();
    expect(review()?.getAttribute('href') ?? null).toBe(
      showReview ? '/admin/jobs?review=posts' : null
    );
    expect(consoleLink()?.getAttribute('href') ?? null).toBe(showConsole ? '/admin/' : null);
  });

  it('waits for the session, then shows the links', async () => {
    state = 'initializing';
    roles = ['moderator'];
    render(<ReviewPostsLink />);
    await settle();
    expect(review()).toBeNull();
    state = 'authenticated';
    await act(async () => listener?.('authenticated'));
    expect(await screen.findByRole('link', { name: 'Posts to review' })).toBeTruthy();
  });

  it('hides the links again after sign-out', async () => {
    roles = ['admin'];
    render(<ReviewPostsLink />);
    await screen.findByRole('link', { name: 'Posts to review' });
    state = 'unauthenticated';
    await act(async () => listener?.('unauthenticated'));
    expect(review()).toBeNull();
    expect(consoleLink()).toBeNull();
  });

  it('ignores roles that arrive after the session ended', async () => {
    holdRoles = true;
    render(<ReviewPostsLink />);
    await settle();
    state = 'unauthenticated';
    await act(async () => pendingRoles?.(['admin']));
    expect(review()).toBeNull();
  });
});
