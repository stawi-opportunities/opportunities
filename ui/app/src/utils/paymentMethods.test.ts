import { describe, expect, it } from 'vitest';
import { paymentMethodsSentence } from '@/utils/paymentMethods';

describe('paymentMethodsSentence', () => {
  it.each([
    [['card'], 'Pay by card.'],
    [['card', 'mpesa'], 'Pay by card or mobile money.'],
    [['mpesa', 'mtn_momo'], 'Pay by mobile money.'],
    [['card', 'mpesa', 'mtn_momo'], 'Pay by card or mobile money.'],
    [[], 'Pay by card.'],
    [['unknown'], 'Pay by card.'],
    [[' CARD '], 'Pay by card.'],
  ])('%j → %s', (methods, sentence) => {
    expect(paymentMethodsSentence(methods)).toBe(sentence);
  });

  it('reads the offered methods from the site config by default', () => {
    expect(paymentMethodsSentence()).toBe('Pay by card.');
  });
});
