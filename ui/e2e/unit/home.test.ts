import { describe, expect, it, vi } from 'vitest';
vi.mock('../../app/src/ssr/entry', () => ({}));
import { homeCountry, randomSource, splitAtMount, writePage } from '../../../functions/_lib/home';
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

describe('the streamed page', () => {
  const shell =
    '<body><h1>Hero</h1><div id=mount-home-live-jobs><div><div class=x></div>Loading</div></div><footer></footer></body></html>';
  const parts = splitAtMount(shell)!;

  it('cuts the shell at the mount, quoted or not, and only there', () => {
    expect(parts).toEqual({
      before: '<body><h1>Hero</h1>',
      inside: '<div><div class=x></div>Loading</div>',
      after: '</div><footer></footer></body></html>',
    });
    expect(splitAtMount(shell.replace('=mount-home-live-jobs', '="mount-home-live-jobs"'))).toEqual(parts);
    expect(splitAtMount('<body></body>')).toBeNull();
    expect(splitAtMount('<div id=mount-home-live-jobs><div>')).toBeNull();
  });

  it('sends the hero while the jobs are still awaited', async () => {
    let answer!: (r: { html: string; state: unknown }) => void;
    const { readable, writable } = new TransformStream<Uint8Array, Uint8Array>();
    const done = writePage(writable, parts, 'BR', new Promise((r) => (answer = r)));
    const reader = readable.getReader();
    const read = async () => new TextDecoder().decode((await reader.read()).value);
    expect(await read()).toBe('<body><h1>Hero</h1><div id="mount-home-live-jobs" data-country="BR">');
    answer({ html: '<p>jobs</p>', state: { a: '</script>' } });
    const rest = await read();
    expect(rest).toMatch(/^<p>jobs<\/p><\/div><footer><\/footer><script type="application\/json" id="ssr-state-mount-home-live-jobs">/);
    expect(rest).toMatch(/<\/script><\/body><\/html>$/);
    expect(rest.match(/<\/script>/g)).toHaveLength(1);
    expect((await reader.read()).done).toBe(true);
    await done;
  });

  it('keeps the loading state when there are no jobs, and survives a visitor who leaves', async () => {
    const { readable, writable } = new TransformStream<Uint8Array, Uint8Array>();
    void writePage(writable, parts, '', Promise.resolve(null));
    expect(await new Response(readable).text()).toBe(shell.replace('=mount-home-live-jobs', '="mount-home-live-jobs"'));

    const gone = new TransformStream<Uint8Array, Uint8Array>();
    const writing = writePage(gone.writable, parts, '', Promise.resolve(null));
    await gone.readable.cancel();
    await expect(writing).resolves.toBeUndefined();
  });
});
