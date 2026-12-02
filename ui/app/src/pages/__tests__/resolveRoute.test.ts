import { describe, expect, it, vi } from 'vitest';

vi.mock('@/components/dashboard/MatchesPanel', () => ({ MatchesPanel: () => null }));

describe('dashboard resolveRoute', async () => {
  const { resolveRoute } = await import('../Dashboard');

  it('the hash wins over ?tab=subscription', () => {
    expect(resolveRoute('#matches', '?tab=subscription')).toEqual({ section: 'matches' });
    expect(resolveRoute('#saved', '?tab=subscription')).toEqual({ section: 'saved' });
  });

  it('?tab=subscription opens Settings → Subscription when no other section is named', () => {
    expect(resolveRoute('', '?tab=subscription')).toEqual({
      section: 'settings',
      settingsTab: 'subscription',
    });
    expect(resolveRoute('#settings', '?tab=subscription')).toEqual({
      section: 'settings',
      settingsTab: 'subscription',
    });
  });

  it('legacy hashes still map', () => {
    expect(resolveRoute('#billing', '')).toEqual({
      section: 'settings',
      settingsTab: 'subscription',
    });
    expect(resolveRoute('#tools', '')).toEqual({ section: 'cv' });
    expect(resolveRoute('', '')).toEqual({ section: 'matches' });
    expect(resolveRoute('#nonsense', '')).toEqual({ section: 'matches' });
  });
});
