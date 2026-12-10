import { afterEach, describe, expect, it, vi } from 'vitest';
import { act, render, screen } from '@testing-library/react';

let roles: string[] = [];
let state = 'authenticated';
let listener: ((s: string) => void) | undefined;
vi.mock('@/auth/runtime', () => ({
  authRuntime: () => ({
    getState: () => state,
    getRoles: async () => roles,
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

describe('ReviewPostsLink', () => {
  afterEach(() => {
    roles = [];
    state = 'authenticated';
  });

  it.each(['owner', 'admin', 'internal', 'moderator'])(
    'links %s to the /admin/ console',
    async (role) => {
      roles = ['member', role];
      render(<ReviewPostsLink />);
      const link = await screen.findByRole('link', { name: 'Posts to review' });
      expect(link.getAttribute('href')).toBe('/admin/');
    }
  );

  it('shows nothing to a seeker', async () => {
    roles = ['member'];
    const { container } = render(<ReviewPostsLink />);
    await settle();
    expect(container.innerHTML).toBe('');
  });

  it('waits for the session, then shows the link', async () => {
    state = 'initializing';
    roles = ['moderator'];
    render(<ReviewPostsLink />);
    await settle();
    expect(screen.queryByRole('link', { name: 'Posts to review' })).toBeNull();
    state = 'authenticated';
    await act(async () => listener?.('authenticated'));
    expect(await screen.findByRole('link', { name: 'Posts to review' })).toBeTruthy();
  });

  it('hides the link again after sign-out', async () => {
    roles = ['admin'];
    render(<ReviewPostsLink />);
    await screen.findByRole('link', { name: 'Posts to review' });
    state = 'unauthenticated';
    await act(async () => listener?.('unauthenticated'));
    expect(screen.queryByRole('link', { name: 'Posts to review' })).toBeNull();
  });
});
