import { beforeEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import * as api from '@/api/hireStories';
import HireStoriesPage from '@/components/HireStoriesPage';

vi.mock('@/api/hireStories', () => ({
  fetchPublicHireStories: vi.fn(),
}));

function renderPage() {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  return render(
    <QueryClientProvider client={client}>
      <HireStoriesPage />
    </QueryClientProvider>
  );
}

beforeEach(() => {
  vi.mocked(api.fetchPublicHireStories).mockReset();
});

describe('HireStoriesPage', () => {
  it('truthfully notes that no story is published until a seeker gives written consent', async () => {
    vi.mocked(api.fetchPublicHireStories).mockResolvedValue({ stories: [] });
    renderPage();

    expect(await screen.findByText(/No hire stories have been published yet/i)).toBeInTheDocument();
    expect(
      screen.getByText(/only after a seeker is hired through Stawi Hire and gives written consent/i)
    ).toBeInTheDocument();
    expect(
      screen.getByText(/never write or publish a story without that consent record/i)
    ).toBeInTheDocument();
  });

  it('renders only the safe factual story fields returned by the public API', async () => {
    vi.mocked(api.fetchPublicHireStories).mockResolvedValue({
      stories: [
        {
          display_name: 'A. W.',
          job_title: 'Operations Supervisor',
          employer: 'Acme Logistics',
          outcome: 'hired',
          published_at: '2027-01-02T09:00:00Z',
        },
        {
          display_name: 'A Stawi CV seeker',
          outcome: 'hired',
          published_at: '2027-01-03T09:00:00Z',
        },
      ],
    });
    renderPage();

    expect(
      await screen.findByText('A. W. was hired as Operations Supervisor at Acme Logistics.')
    ).toBeInTheDocument();
    expect(screen.getByText('A Stawi CV seeker was hired.')).toBeInTheDocument();
    expect(screen.getAllByText(/Shared with written consent/)).toHaveLength(2);
  });

  it('shows a retryable error when the public API fails', async () => {
    vi.mocked(api.fetchPublicHireStories)
      .mockRejectedValueOnce(new Error('HTTP 502'))
      .mockResolvedValueOnce({ stories: [] });
    renderPage();

    expect(await screen.findByRole('alert')).toHaveTextContent(/could not load hire stories/i);
    fireEvent.click(screen.getByRole('button', { name: 'Try again' }));
    expect(await screen.findByText(/No hire stories have been published yet/i)).toBeInTheDocument();
  });
});
