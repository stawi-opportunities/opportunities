import { describe, expect, it } from 'vitest';
import { matchAllowance, splitShortlist } from './freeTier';

const m = (id: string, score?: number) => ({ id, score });

describe('splitShortlist', () => {
  it('shows the first N matches and counts the rest as locked', () => {
    const out = splitShortlist([m('a', 0.9), m('b', 0.8), m('c', 0.7), m('d', 0.6)], 2);
    expect(out.visible.map((x) => x.id)).toEqual(['a', 'b']);
    expect(out.locked).toBe(2);
  });

  it('never locks unscored rows (saved or applied by the user)', () => {
    const out = splitShortlist([m('a', 0.9), m('s'), m('b', 0.8), m('t', 0)], 1);
    expect(out.visible.map((x) => x.id)).toEqual(['a', 's', 't']);
    expect(out.locked).toBe(1);
  });

  it('locks nothing with an infinite allowance, everything scored with zero', () => {
    const items = [m('a', 0.9), m('b', 0.8)];
    expect(splitShortlist(items, Infinity)).toEqual({ visible: items, locked: 0 });
    expect(splitShortlist(items, 0)).toEqual({ visible: [], locked: 2 });
  });
});

describe('matchAllowance', () => {
  it('paid (active, past_due) sees everything; unpaid gets the configured shortlist (3)', () => {
    expect(matchAllowance('active')).toBe(Infinity);
    expect(matchAllowance('past_due')).toBe(Infinity);
    expect(matchAllowance('none')).toBe(3);
    expect(matchAllowance(undefined)).toBe(3);
  });
});
