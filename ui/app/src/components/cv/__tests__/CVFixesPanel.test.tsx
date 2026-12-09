import { beforeEach, describe, expect, it, vi } from 'vitest';
import { render, screen, waitFor, within } from '@testing-library/react';
import type { CVFixes } from '@/api/cvFixes';

const fetchCVFixes = vi.fn();
vi.mock('@/api/cvFixes', async (importOriginal) => {
  const real = await importOriginal<typeof import('@/api/cvFixes')>();
  return { ...real, fetchCVFixes: () => fetchCVFixes() };
});

import { CVFixesPanel } from '../CVFixesPanel';

const first = {
  id: 'add-summary',
  title: 'Add a 2-line summary at the top',
  impact: 'high',
  category: 'ats',
  why: 'It is the first thing an employer reads.',
  rewrite: 'Cook with six years in busy hotel kitchens.',
};
const second = {
  id: 'add-keywords',
  title: 'Add missing keywords: food safety',
  impact: 'medium',
  category: 'keywords',
  why: 'Employers search for these words.',
  suggestions: ['food safety', 'menu planning'],
};
const third = {
  id: 'remove-buzzwords',
  title: 'Remove buzzwords',
  impact: 'low',
  category: 'clarity',
  why: 'They add nothing.',
};

const paid: CVFixes = {
  present: true,
  paid: true,
  cv_version: 2,
  total: 3,
  locked_count: 0,
  fixes: [first, second, third],
};
const free: CVFixes = {
  present: true,
  paid: false,
  cv_version: 2,
  total: 3,
  locked_count: 2,
  fixes: [first],
};

describe('CVFixesPanel', () => {
  beforeEach(() => fetchCVFixes.mockReset());

  it('a paid seeker sees every fix with the reason, words to add and suggested wording', async () => {
    fetchCVFixes.mockResolvedValue(paid);
    render(<CVFixesPanel />);
    const panel = await screen.findByTestId('cv-fixes');
    const items = within(panel).getAllByRole('listitem', { name: /fix/i });
    expect(items).toHaveLength(3);
    expect(within(items[0]!).getByText(first.why)).toBeTruthy();
    expect(within(items[0]!).getByText(first.rewrite)).toBeTruthy();
    expect(within(items[1]!).getByText('food safety')).toBeTruthy();
    expect(within(items[1]!).getByText('menu planning')).toBeTruthy();
    expect(within(panel).queryByTestId('cv-fixes-locked')).toBeNull();
    expect(within(panel).queryByRole('link', { name: /plans/i })).toBeNull();
  });

  it('a free seeker sees the first fix in full and an honest count of the rest', async () => {
    fetchCVFixes.mockResolvedValue(free);
    render(<CVFixesPanel />);
    const panel = await screen.findByTestId('cv-fixes');
    const items = within(panel).getAllByRole('listitem', { name: /fix/i });
    expect(items).toHaveLength(1);
    expect(within(items[0]!).getByText(first.why)).toBeTruthy();
    expect(within(items[0]!).getByText(first.rewrite)).toBeTruthy();
    const locked = within(panel).getByTestId('cv-fixes-locked');
    expect(locked.textContent).toContain('2 more fixes for your CV');
    expect(locked.textContent).toContain(
      'Subscribe to see all 3, with the reason for each and wording you can use.'
    );
    const link = within(locked).getByRole('link', { name: 'See plans' });
    expect(link.getAttribute('href')).toBe('/pricing/');
    // Nothing about the locked fixes is on the page.
    expect(panel.textContent).not.toContain('food safety');
    expect(panel.textContent).not.toContain('buzzwords');
  });

  it('one locked fix reads in the singular', async () => {
    fetchCVFixes.mockResolvedValue({ ...free, total: 2, locked_count: 1 });
    render(<CVFixesPanel />);
    const locked = await screen.findByTestId('cv-fixes-locked');
    expect(locked.textContent).toContain('1 more fix for your CV');
    expect(locked.textContent).toContain(
      'Subscribe to see both, with the reason for each and wording you can use.'
    );
  });

  it.each([
    [
      'no fixes yet',
      { present: false, paid: false, cv_version: 0, total: 0, locked_count: 0, fixes: [] },
    ],
    ['the endpoint is not deployed or fails', null],
  ])('is absent when there is nothing to show (%s)', async (_name, body) => {
    fetchCVFixes.mockResolvedValue(body);
    const { container } = render(<CVFixesPanel />);
    await waitFor(() => expect(fetchCVFixes).toHaveBeenCalled());
    expect(container.innerHTML).toBe('');
  });

  it('loads the fixes again when the CV changes', async () => {
    fetchCVFixes.mockResolvedValue(paid);
    const view = render(<CVFixesPanel refreshKey={1} />);
    await screen.findByTestId('cv-fixes');
    view.rerender(<CVFixesPanel refreshKey={2} />);
    await waitFor(() => expect(fetchCVFixes).toHaveBeenCalledTimes(2));
  });
});
