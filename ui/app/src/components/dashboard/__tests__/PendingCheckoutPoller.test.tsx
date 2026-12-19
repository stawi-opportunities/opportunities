import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { PENDING_PROMPT_KEY } from '@/utils/checkout';

const pollCheckoutStatus = vi.fn();
vi.mock('@/api/billing', () => ({
  pollCheckoutStatus: (...args: unknown[]) => pollCheckoutStatus(...args),
}));
const fetchMeSubscription = vi.fn();
vi.mock('@/api/profile', () => ({
  fetchMeSubscription: (...args: unknown[]) => fetchMeSubscription(...args),
}));
let subscriptionStatus = 'none';
vi.mock('@/hooks/useSubscription', () => ({
  useSubscription: () => ({ data: { status: subscriptionStatus } }),
}));
vi.mock('@tanstack/react-query', () => ({
  useQueryClient: () => ({ invalidateQueries: vi.fn() }),
}));
vi.mock('@/i18n/I18nProvider', () => ({ useI18n: () => ({ t: (k: string) => k }) }));
vi.mock('@/components/dashboard/CelebrationOverlay', () => ({ CelebrationOverlay: () => null }));

import {
  PendingCheckoutPoller,
  isCancelledCheckoutReturn,
  isSuccessCheckoutReturn,
} from '../PendingCheckoutPoller';

const PAY_URL = 'https://pay.stawi.org/c/REF123';
const realLocation = window.location;
const assign = vi.fn();
const replace = vi.fn();

// window.location with navigation recorded (and not performed); reads follow
// the real location, which history.replaceState keeps updating.
function stubNavigation() {
  Object.defineProperty(window, 'location', {
    configurable: true,
    value: {
      get href() {
        return realLocation.href;
      },
      get search() {
        return realLocation.search;
      },
      get pathname() {
        return realLocation.pathname;
      },
      get hash() {
        return realLocation.hash;
      },
      get origin() {
        return realLocation.origin;
      },
      assign,
      replace,
    },
  });
}

afterEach(() => {
  Object.defineProperty(window, 'location', { configurable: true, value: realLocation });
});

beforeEach(() => {
  vi.clearAllMocks();
  subscriptionStatus = 'none';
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

describe('isSuccessCheckoutReturn', () => {
  it.each([
    'billing=success',
    'billing=success&session=a&status=completed',
    'session=a&status=completed',
  ])('recognizes %s', (q) => expect(isSuccessCheckoutReturn(new URLSearchParams(q))).toBe(true));
  it.each(['', 'status=completed', 'session=a&status=cancelled', 'billing=pending'])(
    'ignores %s',
    (q) => expect(isSuccessCheckoutReturn(new URLSearchParams(q))).toBe(false)
  );
});

// The loop seen on prod: receipt -> /dashboard/?billing=success&session=REF&status=completed
// with the plan already active and the prompt still stashed; the dashboard sent the payer
// back to the receipt, whose automatic return sent them here again, without end.
describe('PendingCheckoutPoller never reopens the pay page of a paid checkout', () => {
  beforeEach(() => {
    stubNavigation();
    fetchMeSubscription.mockResolvedValue({ status: 'active' });
  });

  it('return from the receipt with the plan already active: confirms, never navigates to the pay page', async () => {
    subscriptionStatus = 'active';
    localStorage.setItem(PENDING_PROMPT_KEY, 'REF123');
    window.history.replaceState(
      {},
      '',
      '/dashboard/?billing=success&session=REF123&status=completed'
    );
    pollCheckoutStatus.mockResolvedValue({ status: 'paid', redirect_url: PAY_URL });

    render(<PendingCheckoutPoller />);

    await waitFor(() => expect(window.location.search).toBe(''));
    expect(pollCheckoutStatus).toHaveBeenCalledWith('REF123');
    expect(localStorage.getItem(PENDING_PROMPT_KEY)).toBeNull();
    expect(assign).not.toHaveBeenCalled();
  });

  it('the checkout session ref from the return is polled when nothing is stashed', async () => {
    window.history.replaceState(
      {},
      '',
      '/dashboard/?billing=success&session=REF123&status=completed'
    );
    pollCheckoutStatus.mockResolvedValue({ status: 'paid', redirect_url: PAY_URL });

    render(<PendingCheckoutPoller />);

    await waitFor(() => expect(pollCheckoutStatus).toHaveBeenCalledWith('REF123'));
    await waitFor(() => expect(window.location.search).toBe(''));
    expect(assign).not.toHaveBeenCalled();
  });

  it('a plain visit with the plan active forgets a leftover stash and does not poll', async () => {
    subscriptionStatus = 'active';
    localStorage.setItem(PENDING_PROMPT_KEY, 'REF123');
    window.history.replaceState({}, '', '/dashboard/?status=completed');
    pollCheckoutStatus.mockResolvedValue({ status: 'paid', redirect_url: PAY_URL });

    render(<PendingCheckoutPoller />);

    await waitFor(() => expect(localStorage.getItem(PENDING_PROMPT_KEY)).toBeNull());
    expect(window.location.search).toBe('');
    expect(pollCheckoutStatus).not.toHaveBeenCalled();
    expect(assign).not.toHaveBeenCalled();
  });

  it('recovery poll of a paid checkout that still carries its pay URL does not navigate', async () => {
    localStorage.setItem(PENDING_PROMPT_KEY, 'REF123');
    pollCheckoutStatus.mockResolvedValue({ status: 'paid', redirect_url: PAY_URL });

    render(<PendingCheckoutPoller />);

    await waitFor(() => expect(localStorage.getItem(PENDING_PROMPT_KEY)).toBeNull());
    expect(assign).not.toHaveBeenCalled();
  });

  it('recovery poll of a failed checkout does not navigate', async () => {
    localStorage.setItem(PENDING_PROMPT_KEY, 'REF123');
    pollCheckoutStatus.mockResolvedValue({
      status: 'failed',
      redirect_url: PAY_URL,
      error: 'declined',
    });

    render(<PendingCheckoutPoller />);

    await waitFor(() => expect(localStorage.getItem(PENDING_PROMPT_KEY)).toBeNull());
    expect(assign).not.toHaveBeenCalled();
  });

  it.each(['pending', 'redirect'])(
    'recovery poll of an unpaid (%s) checkout opens its pay page',
    async (status) => {
      window.history.replaceState({}, '', '/dashboard/?billing=pending&prompt_id=REF123');
      pollCheckoutStatus.mockResolvedValue({ status, redirect_url: PAY_URL });

      render(<PendingCheckoutPoller />);

      await waitFor(() => expect(assign).toHaveBeenCalledWith(PAY_URL));
    }
  );
});

// The pay page may send the payer straight on to the card processor, so a
// payer who pressed Back from there must not be sent back to it by an
// ordinary dashboard visit: only ?billing=pending opens the pay page by itself.
describe('PendingCheckoutPoller offers, never forces, a stashed unpaid checkout', () => {
  beforeEach(() => {
    stubNavigation();
  });

  it.each(['pending', 'redirect'])(
    'a plain visit with a stashed %s checkout shows a banner and does not navigate',
    async (status) => {
      localStorage.setItem(PENDING_PROMPT_KEY, 'REF123');
      pollCheckoutStatus.mockResolvedValue({ status, redirect_url: PAY_URL });

      render(<PendingCheckoutPoller />);

      expect(await screen.findByTestId('finish-payment')).toBeTruthy();
      expect(assign).not.toHaveBeenCalled();
      expect(localStorage.getItem(PENDING_PROMPT_KEY)).toBe('REF123');
    }
  );

  it('the banner button opens the pay page (one tap)', async () => {
    localStorage.setItem(PENDING_PROMPT_KEY, 'REF123');
    pollCheckoutStatus.mockResolvedValue({ status: 'pending', redirect_url: PAY_URL });

    render(<PendingCheckoutPoller />);

    fireEvent.click(await screen.findByText('dash.finishPaymentCta'));
    expect(assign).toHaveBeenCalledWith(PAY_URL);
  });

  it('dismissing the banner forgets the stash and hides it', async () => {
    localStorage.setItem(PENDING_PROMPT_KEY, 'REF123');
    pollCheckoutStatus.mockResolvedValue({ status: 'pending', redirect_url: PAY_URL });

    render(<PendingCheckoutPoller />);

    fireEvent.click(await screen.findByText('dash.finishPaymentDismiss'));
    await waitFor(() => expect(screen.queryByTestId('finish-payment')).toBeNull());
    expect(localStorage.getItem(PENDING_PROMPT_KEY)).toBeNull();
    expect(assign).not.toHaveBeenCalled();
  });

  it('?billing=success with a stashed prompt still never opens the pay page', async () => {
    fetchMeSubscription.mockResolvedValue({ status: 'active' });
    localStorage.setItem(PENDING_PROMPT_KEY, 'REF123');
    window.history.replaceState({}, '', '/dashboard/?billing=success&prompt_id=REF123');
    pollCheckoutStatus.mockResolvedValue({ status: 'paid', redirect_url: PAY_URL });

    render(<PendingCheckoutPoller />);

    await waitFor(() => expect(localStorage.getItem(PENDING_PROMPT_KEY)).toBeNull());
    expect(assign).not.toHaveBeenCalled();
  });
});
