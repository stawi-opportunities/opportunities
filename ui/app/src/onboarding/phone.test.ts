import { describe, expect, it } from 'vitest';
import { readPhone } from './phone';

describe('readPhone', () => {
  // The server's cases (pkg/phonenumber/phonenumber_test.go).
  it.each([
    ['0712 345 678', 'KE', '+254712345678', 'KE'],
    ['712345678', 'KE', '+254712345678', 'KE'],
    ['254712345678', 'DE', '+254712345678', 'KE'],
    ['+254 712 345 678', 'DE', '+254712345678', 'KE'],
    ['(+254) 712 345678', 'DE', '+254712345678', 'KE'],
    ['00254 712 345 678', '', '+254712345678', 'KE'],
    ['(415) 555-2671', 'US', '+14155552671', 'US'],
    ['479 555 0123', 'US', '+14795550123', 'US'],
    ['166 7859 0784', 'CN', '+8616678590784', 'CN'],
    ['51 99123-4567', 'BR', '+5551991234567', 'BR'],
    ['369 654 6369', 'IT', '+393696546369', 'IT'],
    ['98765 43210', 'IN', '+919876543210', 'IN'],
    ['0171 2345678', 'DE', '+491712345678', 'DE'],
  ])('%s in %s: %s (%s)', (raw, cc, e164, country) =>
    expect(readPhone(raw, cc)).toMatchObject({ e164, country })
  );
  it.each([
    ['0712345678', ''],
    ['479 555 0123', ''],
    ['0712345678', 'AE'],
    ['0712345678', 'US'],
    ['(479) 555-0123', 'KE'],
    ['+1234', ''],
    ['call me', 'KE'],
    ['', 'KE'],
  ])('%s in "%s" is not read', (raw, cc) => expect(readPhone(raw, cc)).toBeNull());
  it('shows the full number', () =>
    expect(readPhone('0712345678', 'KE')?.display).toBe('+254 712 345678'));
});
