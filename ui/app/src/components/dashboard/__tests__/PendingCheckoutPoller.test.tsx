import { beforeEach, describe, expect, it, vi } from 'vitest';
import { render, waitFor } from '@testing-library/react';
import { PENDING_PROMPT_KEY } from '@/utils/checkout';

const pollCheckoutStatus = vi.fn();
vi.mock('@/api/billing', () => ({
  pollCheckoutStatus: (...args: unknown[]) => pollCheckoutStatus(...args),
}));
vi.mock('@/api/profile', () => ({ fetchMeSubscription: vi.fn() }));
vi.mock('@/hooks/useSubscription', () => ({
  useSubscription: () => ({ data: { status: 'none' } }),
}));
vi.mock('@tanstack/react-query', () => ({
  useQueryClient: () => ({ invalidateQueries: vi.fn() }),
}));
vi.mock('@/i18n/I18nProvider', () => ({ useI18n: () => ({ t: (k: string) => k }) }));
vi.mock('@/components/dashboard/CelebrationOverlay', () => ({ CelebrationOverlay: () => null }));

import { PendingCheckoutPoller, isCancelledCheckoutReturn } from '../PendingCheckoutPoller';

beforeEach(() => {
  vi.clearAllMocks();
  localStorage.clear();
  window.history.replaceState({}, '', '/dashboard/');
});

describe('isCancelledCheckoutReturn', () => {
  it.each([
    'status=cancelled',
    'status=canceled',
    'billing=cancelled',
    'billing=canceled',
    'cancelled=1',
  ])('recognizes %s', (q) => expect(isCancelledCheckoutReturn(new URLSearchParams(q))).toBe(true));

  it('ignores other returns', () => {
    expect(isCancelledCheckoutReturn(new URLSearchParams('billing=success'))).toBe(false);
    expect(isCancelledCheckoutReturn(new URLSearchParams('status=completed'))).toBe(false);
    expect(isCancelledCheckoutReturn(new URLSearchParams(''))).toBe(false);
  });
});

describe('PendingCheckoutPoller', () => {
  it('a cancelled return clears the pending prompt and does not poll', async () => {
    localStorage.setItem(PENDING_PROMPT_KEY, 'prompt-1');
    window.history.replaceState({}, '', '/dashboard/?session=abc&status=cancelled');

    render(<PendingCheckoutPoller />);

    await waitFor(() => expect(window.location.search).toBe(''));
    expect(localStorage.getItem(PENDING_PROMPT_KEY)).toBeNull();
    expect(pollCheckoutStatus).not.toHaveBeenCalled();
  });
});
