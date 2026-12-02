import { describe, expect, it } from 'vitest';
import { serverNow, type Env } from '../../../functions/_lib/env';

const env = (over: Partial<Env> = {}) => ({ ASSETS: {} as Env['ASSETS'], ...over }) as Env;

describe('serverNow (the clock pages render dates at)', () => {
  it('is the real clock in production (E2E_NOW unset)', () => {
    const before = Date.now();
    const now = serverNow(env());
    expect(now).toBeGreaterThanOrEqual(before);
    expect(now).toBeLessThanOrEqual(Date.now());
  });

  it('is the fixtures clock in e2e', () => {
    expect(serverNow(env({ E2E_NOW: '1795942800000' }))).toBe(1795942800000);
  });

  it('ignores a value that is not a number', () => {
    expect(Math.abs(serverNow(env({ E2E_NOW: 'soon' })) - Date.now())).toBeLessThan(1000);
    expect(Math.abs(serverNow(env({ E2E_NOW: '' })) - Date.now())).toBeLessThan(1000);
  });
});
