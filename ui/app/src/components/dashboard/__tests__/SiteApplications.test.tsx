import { describe, expect, it, vi } from 'vitest';
import { render, screen } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';

const list = vi.hoisted(() => vi.fn());
vi.mock('@/apply/api', async (orig) => ({
  ...(await orig<typeof import('@/apply/api')>()),
  listMyApplications: list,
}));

import { SiteApplications, stageLabel } from '../SiteApplications';

function renderIt() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <SiteApplications />
    </QueryClientProvider>
  );
}

describe('SiteApplications', () => {
  it('lists applications sent on Stawi CV with where they stand', async () => {
    list.mockResolvedValue([
      {
        id: 'a1',
        jobId: 'j1',
        jobTitle: 'House help',
        employerName: '',
        stage: 'interview',
        status: 'active',
        createdAt: '2026-12-01T09:00:00Z',
      },
      {
        id: 'a2',
        jobId: 'j2',
        jobTitle: 'Nurse',
        employerName: 'Afya Clinic',
        stage: 'screen',
        status: 'rejected',
        createdAt: '2026-11-20T09:00:00Z',
      },
    ]);
    renderIt();
    expect(await screen.findByText('House help')).toBeInTheDocument();
    expect(screen.getByText('Afya Clinic')).toBeInTheDocument();
    expect(screen.getByText('Applied 1 Dec 2026')).toBeInTheDocument();
    expect(screen.getAllByTestId('site-application-stage').map((e) => e.textContent)).toEqual([
      'Interview',
      'Not selected',
    ]);
  });

  it('shows nothing when there are none or the ATS cannot be reached', async () => {
    list.mockRejectedValue(new Error('API 404: 404 page not found'));
    const { container } = renderIt();
    await new Promise((r) => setTimeout(r, 0));
    expect(container).toBeEmptyDOMElement();
  });

  it('names stages, closed statuses first', () => {
    expect(stageLabel({ stage: 'applied', status: 'active' })).toBe('Sent');
    expect(stageLabel({ stage: 'offer', status: 'hired' })).toBe('Hired');
    expect(stageLabel({ stage: 'weird', status: 'active' })).toBe('Sent');
  });
});
