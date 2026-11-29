import { describe, expect, it } from 'vitest';
import { buildId } from '../../../functions/_lib/detail';

describe('buildId (edge-cache key part)', () => {
  it('is the hashed app entry, so a new build never reuses cached HTML', () => {
    const a = '<script type=module src=/app/assets/main-CYpBg_LS.js></script>';
    const b = '<script type="module" src="/app/assets/main-D8IeBZ_c.js"></script>';
    expect(buildId(a)).toBe('/app/assets/main-CYpBg_LS.js');
    expect(buildId(b)).toBe('/app/assets/main-D8IeBZ_c.js');
    expect(buildId(a)).not.toBe(buildId(b));
  });

  it('falls back to a constant when the shell has no app entry', () => {
    expect(buildId('')).toBe('none');
  });
});
