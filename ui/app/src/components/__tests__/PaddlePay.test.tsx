import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react';
import type { PaddleEvent, PaddleGlobal } from '@/utils/paddleCheckout';

const config = vi.hoisted(() => ({
  paddleClientToken: 'test_token',
  paddleEnvironment: 'sandbox',
}));
vi.mock('@/utils/config', () => ({ getConfig: () => config }));

const paddle = vi.hoisted(() => {
  const state: { callback?: (e: PaddleEvent) => void } = {};
  const api = {
    Environment: { set: vi.fn() },
    Initialize: vi.fn((opts: { eventCallback?: (e: PaddleEvent) => void }) => {
      state.callback = opts.eventCallback;
    }),
    Checkout: { open: vi.fn() },
  };
  return { api, state };
});
vi.mock('@/utils/paddleCheckout', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/utils/paddleCheckout')>();
  return { ...actual, loadPaddle: vi.fn(async () => paddle.api as unknown as PaddleGlobal) };
});

import PaddlePay from '../PaddlePay';

const txn = 'txn_01hv8wptq8987qeep44cyrewp9';
const assign = vi.fn();

function at(search: string) {
  Object.defineProperty(window, 'location', {
    configurable: true,
    value: { ...window.location, search, origin: 'https://stawicv.com', assign, reload: vi.fn() },
  });
}

function emit(event: PaddleEvent) {
  act(() => paddle.state.callback?.(event));
}

describe('PaddlePay', () => {
  const realLocation = window.location;

  beforeEach(() => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    config.paddleClientToken = 'test_token';
    config.paddleEnvironment = 'sandbox';
    paddle.state.callback = undefined;
    vi.clearAllMocks();
  });

  afterEach(() => {
    vi.useRealTimers();
    Object.defineProperty(window, 'location', { configurable: true, value: realLocation });
  });

  it('initialises Paddle.js in the sandbox with the client token; the payment link opens the checkout', async () => {
    at(`?_ptxn=${txn}`);
    render(<PaddlePay />);

    await waitFor(() => expect(paddle.api.Initialize).toHaveBeenCalledTimes(1));
    expect(paddle.api.Environment.set).toHaveBeenCalledWith('sandbox');
    const opts = paddle.api.Initialize.mock.calls[0]?.[0] as unknown as {
      token: string;
      checkout: { settings: { displayMode: string } };
    };
    expect(opts.token).toBe('test_token');
    expect(opts.checkout.settings.displayMode).toBe('overlay');
    expect(paddle.api.Checkout.open).not.toHaveBeenCalled();
    expect(screen.getByText('Opening the card checkout…')).toBeInTheDocument();
  });

  it('uses the production environment when configured', async () => {
    config.paddleEnvironment = 'production';
    at(`?_ptxn=${txn}`);
    render(<PaddlePay />);
    await waitFor(() => expect(paddle.api.Environment.set).toHaveBeenCalledWith('production'));
  });

  it('after payment sends the payer to the checkout session page that waits for the webhook', async () => {
    at(`?_ptxn=${txn}`);
    render(<PaddlePay />);
    await waitFor(() => expect(paddle.state.callback).toBeDefined());

    emit({ name: 'checkout.loaded', data: { transaction_id: txn } });
    emit({
      name: 'checkout.completed',
      data: { transaction_id: txn, custom_data: { success_url: 'https://pay.stawi.org/c/sess-1' } },
    });

    expect(screen.getByText('Thank you')).toBeInTheDocument();
    expect(assign).not.toHaveBeenCalled();
    act(() => {
      vi.advanceTimersByTime(1600);
    });
    expect(assign).toHaveBeenCalledWith('https://pay.stawi.org/c/sess-1');
  });

  it('never redirects to an untrusted host after payment', async () => {
    at(`?_ptxn=${txn}`);
    render(<PaddlePay />);
    await waitFor(() => expect(paddle.state.callback).toBeDefined());
    emit({
      name: 'checkout.completed',
      data: { custom_data: { success_url: 'https://evil.example/' } },
    });
    act(() => {
      vi.advanceTimersByTime(1600);
    });
    expect(assign).toHaveBeenCalledWith('/dashboard/?billing=success');
  });

  it('closing without paying offers to reopen the same transaction or go back', async () => {
    at(`?_ptxn=${txn}`);
    render(<PaddlePay />);
    await waitFor(() => expect(paddle.state.callback).toBeDefined());
    emit({
      name: 'checkout.closed',
      data: { custom_data: { cancel_url: 'https://pay.stawi.org/c/sess-1?cancelled=1' } },
    });

    expect(screen.getByText('Payment not finished')).toBeInTheDocument();
    expect(screen.getByRole('link', { name: 'Go back' })).toHaveAttribute(
      'href',
      'https://pay.stawi.org/c/sess-1?cancelled=1'
    );
    fireEvent.click(screen.getByRole('button', { name: 'Pay with card' }));
    expect(paddle.api.Checkout.open).toHaveBeenCalledWith(
      expect.objectContaining({ transactionId: txn })
    );
  });

  it('says card payments are unavailable without a client token', async () => {
    config.paddleClientToken = '';
    at(`?_ptxn=${txn}`);
    render(<PaddlePay />);
    expect(await screen.findByText('Card payments are unavailable right now')).toBeInTheDocument();
    expect(paddle.api.Initialize).not.toHaveBeenCalled();
  });

  it('a link without a transaction opens nothing', async () => {
    at('');
    render(<PaddlePay />);
    expect(await screen.findByText('No payment to open')).toBeInTheDocument();
    expect(paddle.api.Initialize).not.toHaveBeenCalled();
  });

  it('a checkout error is shown, not a blank overlay', async () => {
    at(`?_ptxn=${txn}`);
    render(<PaddlePay />);
    await waitFor(() => expect(paddle.state.callback).toBeDefined());
    emit({ name: 'checkout.error' });
    expect(screen.getByText('Card payments are unavailable right now')).toBeInTheDocument();
  });
});
