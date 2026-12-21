// The post-payment WhatsApp step is shown once per user.

import { beforeEach, describe, expect, it } from 'vitest';

import { afterPaymentPath, decisionFor, POST_PAYMENT_STEP, recordDecision } from './decision';

describe('whatsapp post-payment decision', () => {
  beforeEach(() => localStorage.clear());

  it('starts undecided and routes to the step', () => {
    expect(decisionFor('u1')).toBeNull();
    expect(afterPaymentPath('u1')).toBe(POST_PAYMENT_STEP);
  });

  it('remembers a join or a skip, per user', () => {
    recordDecision('u1', 'joined');
    recordDecision('u2', 'skipped');
    expect(decisionFor('u1')).toBe('joined');
    expect(decisionFor('u2')).toBe('skipped');
    expect(afterPaymentPath('u1')).toBe('/dashboard/');
    expect(afterPaymentPath('u2')).toBe('/dashboard/');
  });

  it('goes straight to the dashboard when signed out', () => {
    expect(afterPaymentPath(null)).toBe('/dashboard/');
  });
});
