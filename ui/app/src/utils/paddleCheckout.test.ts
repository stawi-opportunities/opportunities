import { afterEach, describe, expect, it } from 'vitest';
import {
  FALLBACK_CANCEL_PATH,
  FALLBACK_SUCCESS_PATH,
  PADDLE_JS_URL,
  __resetPaddleLoaderForTests,
  cancelTarget,
  loadPaddle,
  paddleEnvironment,
  successTarget,
  transactionIdFrom,
  trustedReturnURL,
} from './paddleCheckout';

const origin = 'https://stawicv.com';

describe('transactionIdFrom', () => {
  it.each([
    ['?_ptxn=txn_01hv8wptq8987qeep44cyrewp9', 'txn_01hv8wptq8987qeep44cyrewp9'],
    ['?_ptxn=txn_01hv8wptq8987qeep44cyrewp9&x=1', 'txn_01hv8wptq8987qeep44cyrewp9'],
    ['', ''],
    ['?_ptxn=', ''],
    ['?_ptxn=pri_01hv8wptq8987qeep44cyrewp9', ''],
    ['?_ptxn=txn_<script>', ''],
  ])('%s → %s', (search, want) => {
    expect(transactionIdFrom(search)).toBe(want);
  });
});

describe('paddleEnvironment', () => {
  it('is production only when told', () => {
    expect(paddleEnvironment('production')).toBe('production');
    expect(paddleEnvironment(' Production ')).toBe('production');
    expect(paddleEnvironment('sandbox')).toBe('sandbox');
    expect(paddleEnvironment('live')).toBe('sandbox');
    expect(paddleEnvironment(undefined)).toBe('sandbox');
  });
});

describe('trustedReturnURL', () => {
  it.each([
    ['https://pay.stawi.org/c/sess-1', 'https://pay.stawi.org/c/sess-1'],
    ['https://pay.stawi.org/c/sess-1?cancelled=1', 'https://pay.stawi.org/c/sess-1?cancelled=1'],
    ['/dashboard/?billing=success', 'https://stawicv.com/dashboard/?billing=success'],
    ['https://stawicv.com/dashboard/', 'https://stawicv.com/dashboard/'],
    ['http://pay.stawi.org/c/sess-1', ''],
    ['https://evil.example/c/1', ''],
    ['https://pay.stawi.org.evil.example/', ''],
    ['javascript:alert(1)', ''],
    ['//evil.example/x', ''],
    ['', ''],
  ])('%s → %s', (raw, want) => {
    expect(trustedReturnURL(raw, origin)).toBe(want);
  });

  it('ignores values that are not strings', () => {
    expect(trustedReturnURL(42, origin)).toBe('');
    expect(trustedReturnURL(null, origin)).toBe('');
  });
});

describe('success and cancel targets', () => {
  it('follow the transaction to its checkout session page', () => {
    const data = {
      custom_data: {
        success_url: 'https://pay.stawi.org/c/sess-1',
        cancel_url: 'https://pay.stawi.org/c/sess-1?cancelled=1',
      },
    };
    expect(successTarget(data, origin)).toBe('https://pay.stawi.org/c/sess-1');
    expect(cancelTarget(data, origin)).toBe('https://pay.stawi.org/c/sess-1?cancelled=1');
  });

  it('fall back to the dashboard without trusted custom data', () => {
    expect(successTarget(undefined, origin)).toBe(FALLBACK_SUCCESS_PATH);
    expect(cancelTarget({ custom_data: { cancel_url: 'https://evil.example' } }, origin)).toBe(
      FALLBACK_CANCEL_PATH
    );
    expect(successTarget({ custom_data: null }, origin)).toBe(FALLBACK_SUCCESS_PATH);
  });
});

describe('loadPaddle', () => {
  afterEach(() => {
    __resetPaddleLoaderForTests();
    delete window.Paddle;
    document.head.querySelectorAll('script').forEach((s) => s.remove());
  });

  it('loads Paddle.js v2 from the Paddle CDN once', async () => {
    const first = loadPaddle();
    const second = loadPaddle();
    const scripts = document.head.querySelectorAll(`script[src="${PADDLE_JS_URL}"]`);
    expect(scripts).toHaveLength(1);
    expect(PADDLE_JS_URL).toBe('https://cdn.paddle.com/paddle/v2/paddle.js');

    const paddle = { Environment: { set() {} }, Initialize() {}, Checkout: { open() {} } };
    window.Paddle = paddle;
    (scripts[0] as HTMLScriptElement).onload?.(new Event('load'));
    await expect(first).resolves.toBe(paddle);
    await expect(second).resolves.toBe(paddle);
  });

  it('rejects when the script cannot load, and can try again', async () => {
    const attempt = loadPaddle();
    const script = document.head.querySelector('script') as HTMLScriptElement;
    script.onerror?.(new Event('error'));
    await expect(attempt).rejects.toThrow('could not be loaded');
    loadPaddle();
    expect(document.head.querySelectorAll('script')).toHaveLength(2);
  });
});
