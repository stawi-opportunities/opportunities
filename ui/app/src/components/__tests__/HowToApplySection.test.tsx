import { describe, it, expect, vi } from 'vitest';
import { render, screen } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import HowToApplySection from '../HowToApplySection';
import { fetchApplyDetails } from '@/api/candidates';

vi.mock('@/providers/AuthProvider', () => ({ useAuth: () => ({ hasSession: true }) }));
vi.mock('@/hooks/useSubscription', () => ({
  useSubscription: () => ({ data: { status: 'active' } }),
}));
vi.mock('@/api/candidates', () => ({ fetchApplyDetails: vi.fn() }));

describe('HowToApplySection', () => {
  it('says a job has ended when it closed after the page was opened', async () => {
    vi.mocked(fetchApplyDetails).mockResolvedValue({
      opportunity_id: 'o1',
      slug: 'cook',
      apply_url: '',
      ended: true,
    });
    render(
      <QueryClientProvider client={new QueryClient()}>
        <HowToApplySection opportunityId="o1" slug="cook" hasHowToApply />
      </QueryClientProvider>
    );
    expect(await screen.findByText(/has ended and no longer takes applications/)).toBeVisible();
  });
});
