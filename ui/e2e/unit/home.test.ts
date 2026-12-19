import { describe, expect, it, vi } from 'vitest';
vi.mock('../../app/src/ssr/entry', () => ({}));
import { homeCountry, randomSource } from '../../../functions/_lib/home';
import type { Env } from '../../../functions/_lib/env';

const req = (path: string, headers: Record<string, string> = {}) =>
  new Request(`https://stawicv.com${path}`, { headers });

describe('homeCountry', () => {
  it.each([
    ['/', { 'cf-ipcountry': 'BR' }, 'BR'],
    ['/', { 'cf-ipcountry': 'in', 'accept-language': 'de-DE' }, 'IN'],
    ['/?country=ke', { 'cf-ipcountry': 'US' }, 'KE'],
    ['/?country=nowhere', { 'cf-ipcountry': 'US' }, 'US'],
    ['/', { 'cf-ipcountry': 'XX' }, ''],
    ['/', { 'cf-ipcountry': 'T1' }, ''],
    ['/', { 'accept-language': 'sw-KE' }, ''],
  ])('%s %j -> %j', (path, headers, want) => {
    expect(homeCountry(req(path, headers as Record<string, string>))).toBe(want);
  });
});

describe('randomSource', () => {
  it('is Math.random in production, whatever the request asks for', () => {
    expect(randomSource({} as Env, req('/', { 'x-e2e-seed': '1' }))).toBe(Math.random);
  });
  it('repeats for a seed and differs between seeds in tests', () => {
    const env = { E2E_SEED: '7' } as Env;
    const take = (h?: string) => {
      const r = randomSource(env, req('/', h ? { 'x-e2e-seed': h } : {}));
      return [r(), r(), r()];
    };
    expect(take()).toEqual(take('7'));
    expect(take('1')).not.toEqual(take('2'));
    expect(take().every((n) => n >= 0 && n < 1)).toBe(true);
  });
});
