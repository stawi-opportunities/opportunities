import { describe, expect, it } from 'vitest';
import { buildId } from '../../../functions/_lib/build';

describe('buildId (edge-cache key part)', () => {
  const shell = (js: string, css: string, body: string) =>
    `<link rel=stylesheet href="/css/main.css?v=${css}"><script type=module src=/app/assets/main-${js}.js></script>${body}`;

  it('changes when the app bundle, the stylesheet or the template changes', () => {
    const base = buildId(shell('CYpBg_LS', 'a1b2', '<main></main>'));
    expect(buildId(shell('D8IeBZ_c', 'a1b2', '<main></main>'))).not.toBe(base);
    expect(buildId(shell('CYpBg_LS', 'ffff', '<main></main>'))).not.toBe(base);
    expect(buildId(shell('CYpBg_LS', 'a1b2', '<main class=x></main>'))).not.toBe(base);
  });

  it('is stable for the same shell and short enough for a key', () => {
    const s = shell('CYpBg_LS', 'a1b2', '<main></main>');
    expect(buildId(s)).toBe(buildId(s));
    expect(buildId(s)).toMatch(/^[0-9a-f]{8}$/);
    expect(buildId('')).toMatch(/^[0-9a-f]{8}$/);
  });
});
