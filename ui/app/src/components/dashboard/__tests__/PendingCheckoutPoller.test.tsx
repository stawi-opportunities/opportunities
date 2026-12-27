import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react';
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
// One client for every render, as the real useQueryClient gives.
const queryClient = { invalidateQueries: vi.fn() };
vi.mock('@tanstack/react-query', () => ({
  useQueryClient: () => queryClient,
}));
vi.mock('@/i18n/I18nProvider', () => ({ useI18n: () => ({ t: (k: string) => k }) }));
vi.mock('@/components/dashboard/CelebrationOverlay', () => ({ CelebrationOverlay: () => null }));

import {
  FAST_POLL_WINDOW_MS,
  PendingCheckoutPoller,
  SLOW_POLL_MS,
  SLOW_POLL_WINDOW_MS,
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

// A payer who approves on their phone after the fast poll window must still
// see the dashboard open without refreshing it.
describe('PendingCheckoutPoller keeps watching an offered checkout', () => {
  let visibility: DocumentVisibilityState = 'visible';

  beforeEach(() => {
    stubNavigation();
    visibility = 'visible';
    Object.defineProperty(document, 'visibilityState', {
      configurable: true,
      get: () => visibility,
    });
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout', 'Date'] });
    localStorage.setItem(PENDING_PROMPT_KEY, 'REF123');
    pollCheckoutStatus.mockResolvedValue({ status: 'pending', redirect_url: PAY_URL });
  });

  afterEach(() => {
    vi.useRealTimers();
  });

  // Fake-timer advance plus an act flush (RTL's act waits on real timers,
  // so it never wraps the advance itself).
  async function advance(ms: number) {
    await vi.advanceTimersByTimeAsync(ms);
    await act(() => Promise.resolve());
  }

  async function pastTheFastWindow() {
    render(<PendingCheckoutPoller />);
    await advance(FAST_POLL_WINDOW_MS + 5_000);
    expect(screen.getByTestId('finish-payment')).toBeTruthy();
  }

  it('a late approval after the fast window opens the dashboard', async () => {
    await pastTheFastWindow();
    const before = pollCheckoutStatus.mock.calls.length;

    pollCheckoutStatus.mockResolvedValue({ status: 'paid', redirect_url: PAY_URL });
    fetchMeSubscription.mockResolvedValue({ status: 'active' });
    await advance(SLOW_POLL_MS + 1_000);

    expect(pollCheckoutStatus.mock.calls.length).toBeGreaterThan(before);
    expect(screen.queryByTestId('finish-payment')).toBeNull();
    expect(window.location.search).toContain('billing=success');
    expect(assign).not.toHaveBeenCalled();
  });

  it('the slow poll is slow', async () => {
    await pastTheFastWindow();
    // Step to the next slow tick, then measure the gap to the one after.
    const start = pollCheckoutStatus.mock.calls.length;
    for (
      let i = 0;
      i < SLOW_POLL_MS / 1_000 && pollCheckoutStatus.mock.calls.length === start;
      i++
    ) {
      await advance(1_000);
    }
    const before = pollCheckoutStatus.mock.calls.length;
    expect(before).toBe(start + 1);
    await advance(SLOW_POLL_MS - 1_000);
    expect(pollCheckoutStatus.mock.calls.length).toBe(before);
    await advance(2_000);
    expect(pollCheckoutStatus.mock.calls.length).toBe(before + 1);
  });

  it('a hidden tab stops polling and checks again when it comes back', async () => {
    await pastTheFastWindow();
    visibility = 'hidden';
    await advance(SLOW_POLL_MS + 1_000);
    const hidden = pollCheckoutStatus.mock.calls.length;
    await advance(5 * SLOW_POLL_MS);
    expect(pollCheckoutStatus.mock.calls.length).toBe(hidden);

    pollCheckoutStatus.mockResolvedValue({ status: 'paid', redirect_url: PAY_URL });
    fetchMeSubscription.mockResolvedValue({ status: 'active' });
    visibility = 'visible';
    document.dispatchEvent(new Event('visibilitychange'));
    await advance(0);
    expect(pollCheckoutStatus.mock.calls.length).toBe(hidden + 1);
    expect(window.location.search).toContain('billing=success');
  });

  it('the slow poll ends after its window; the offer stays', async () => {
    await pastTheFastWindow();
    await advance(SLOW_POLL_WINDOW_MS);
    const ended = pollCheckoutStatus.mock.calls.length;
    await advance(10 * SLOW_POLL_MS);
    expect(pollCheckoutStatus.mock.calls.length).toBe(ended);
    expect(screen.getByTestId('finish-payment')).toBeTruthy();
  });

  it('a dismissed banner stops the slow poll', async () => {
    await pastTheFastWindow();
    fireEvent.click(screen.getByText('dash.finishPaymentDismiss'));
    const dismissed = pollCheckoutStatus.mock.calls.length;
    await advance(5 * SLOW_POLL_MS);
    document.dispatchEvent(new Event('visibilitychange'));
    await advance(0);
    expect(pollCheckoutStatus.mock.calls.length).toBe(dismissed);
  });
});

it.each(['none', 'active'])('a paid CV report says nothing about plans (%s)', async (status) => {
  subscriptionStatus = status;
  window.history.replaceState(
    {},
    '',
    '/dashboard/?session=REF&status=completed#cv?ats_report=chk_1'
  );
  const { container } = render(<PendingCheckoutPoller />);
  await act(async () => {});
  expect(container).toBeEmptyDOMElement();
  expect(pollCheckoutStatus).not.toHaveBeenCalled();
  expect(window.location.hash).toBe('#cv?ats_report=chk_1');
});
