import { describe, it, expect, vi } from 'vitest';
import { render, screen } from '@testing-library/react';
import { ApplicationsPanel } from '../ApplicationsPanel';
import * as api from '@/api/candidates';

vi.mock('@/providers/AuthProvider', () => ({
  useAuth: () => ({ state: 'authenticated', hasSession: true, ready: true, login: vi.fn() }),
}));
vi.mock('@/hooks/useSubscription', () => ({
  useSubscription: () => ({ data: { status: 'active' }, isLoading: false, isError: false }),
}));
vi.mock('@/api/candidates', () => ({
  fetchOpportunities: vi.fn(),
  setApplicationStage: vi.fn(),
  starOpportunity: vi.fn(),
  unstarOpportunity: vi.fn(),
}));
vi.mock('@/api/snapshot', () => ({ fetchSnapshot: vi.fn() }));
vi.mock('../SiteApplications', () => ({ SiteApplications: () => null }));

const applied = (id: string, ended?: boolean) => ({
  opportunity_id: id,
  slug: id,
  title: `Job ${id}`,
  kind: 'job',
  starred: false,
  application: { status: 'applied', applied_at: '2026-12-01T10:00:00Z', method: 'manual' },
  created_at: '2026-12-01T10:00:00Z',
  ended,
});

describe('ApplicationsPanel', () => {
  it('counts every application across pages, ended ones included and labelled', async () => {
    (api.fetchOpportunities as ReturnType<typeof vi.fn>).mockImplementation(
      async ({ cursor }: { cursor?: string }) =>
        cursor ? { items: [applied('b', true)] } : { items: [applied('a')], next_cursor: 'p2' }
    );
    render(<ApplicationsPanel />);
    expect(await screen.findByText('Job b')).toBeInTheDocument();
    expect(screen.getByText(/^2 applications/)).toBeInTheDocument();
    expect(screen.getAllByText('Ended')).toHaveLength(1);
    expect(screen.getByLabelText('Where it stands: Job b')).toBeInTheDocument();
  });
});
