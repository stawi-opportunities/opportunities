import { beforeEach, describe, expect, it, vi } from 'vitest';
import { render, screen, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';

let profileFields: Record<string, unknown> | null = null;
let cvPresent = false;
vi.mock('@/api/profile', async (orig) => ({
  ...(await orig<typeof import('@/api/profile')>()),
  fetchProfileFields: () => Promise.resolve(profileFields),
  fetchMeCV: () => Promise.resolve({ ok: true, present: cvPresent }),
}));
vi.mock('@/api/portfolio', async (orig) => ({
  ...(await orig<typeof import('@/api/portfolio')>()),
  fetchPortfolio: () =>
    Promise.resolve({
      photos: [],
      work: [],
      links: [],
      limits: { photos: 12, work: 10, links: 5 },
    }),
}));
const detailsMounts = vi.fn();
vi.mock('../CVDetailsTab', () => ({
  CVDetailsTab: () => {
    detailsMounts();
    return <p>details tab</p>;
  },
}));
vi.mock('../CVPreferencesTab', () => ({ CVPreferencesTab: () => <p>preferences tab</p> }));
vi.mock('../CVExportTab', () => ({ CVExportTab: () => <p>export tab</p> }));
vi.mock('../CVWorkTab', () => ({ CVWorkTab: () => <p>work tab</p> }));

import { CVHub } from '../CVHub';

const wrap = () =>
  render(
    <QueryClientProvider
      client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}
    >
      <CVHub />
    </QueryClientProvider>
  );

beforeEach(() => {
  detailsMounts.mockClear();
  profileFields = null;
  cvPresent = false;
});

describe('CVHub for informal work', () => {
  it('a house help without a CV starts on "My work"; the CV is optional', async () => {
    profileFields = { target_job_title: 'House help' };
    wrap();
    expect(await screen.findByText('work tab')).toBeInTheDocument();
    const tabs = screen.getAllByRole('button').map((b) => b.textContent);
    expect(tabs.slice(0, 2)).toEqual(['My work', 'CV (optional)']);
    expect(screen.getByText(/A CV is optional/)).toBeInTheDocument();
    expect(screen.queryByText(/ATS report/)).toBeNull();
  });

  it('with a CV on file, or office work, Details comes first as before', async () => {
    profileFields = { target_job_title: 'House help' };
    cvPresent = true;
    wrap();
    await waitFor(() =>
      expect(screen.getByRole('button', { name: 'My work' })).toBeInTheDocument()
    );
    expect(screen.getByText('details tab')).toBeInTheDocument();
    expect(screen.getAllByRole('button')[0]).toHaveTextContent('Details');
  });

  it('office work without a CV keeps Details first', async () => {
    profileFields = { target_job_title: 'Accountant' };
    wrap();
    expect(await screen.findByText('details tab')).toBeInTheDocument();
    expect(screen.queryByText('work tab')).toBeNull();
    expect(screen.getAllByRole('button')[0]).toHaveTextContent('Details');
  });

  it('a house help never sees the CV details first, even for a moment', async () => {
    profileFields = { target_job_title: 'House help' };
    wrap();
    await screen.findByText('work tab');
    // The details tab (and its fetches) never rendered before the switch.
    expect(detailsMounts).not.toHaveBeenCalled();
  });
});
