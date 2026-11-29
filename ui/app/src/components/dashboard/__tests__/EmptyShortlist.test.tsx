import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, waitFor } from '@testing-library/react';
import { EmptyShortlist, emptyShortlistPromise } from '../EmptyShortlist';
import * as api from '@/api/candidates';

const toast = vi.fn();
vi.mock('@/hooks/useToast', () => ({ useToast: () => ({ push: toast }) }));
vi.mock('@/api/candidates', () => ({
  fetchMatchesEmptyState: vi.fn(),
  widenMatches: vi.fn(),
}));

const fetchState = api.fetchMatchesEmptyState as ReturnType<typeof vi.fn>;
const widen = api.widenMatches as ReturnType<typeof vi.fn>;

beforeEach(() => {
  vi.clearAllMocks();
});

describe('emptyShortlistPromise', () => {
  it('is honest about email and the free-tier delay', () => {
    expect(emptyShortlistPromise({ email: true, delay_hours: 0 })).toContain('as soon as one fits');
    expect(emptyShortlistPromise({ email: true, delay_hours: 48 })).toContain(
      "We'll email you when one fits"
    );
    expect(emptyShortlistPromise({ email: false, delay_hours: 0 })).toContain('Turn on email');
  });
});

describe('EmptyShortlist', () => {
  it('shows the promise and only the offered widenings, and applies one in a tap', async () => {
    fetchState.mockResolvedValue({
      empty: true,
      alerts: { email: true, delay_hours: 48 },
      suggestions: [
        {
          kind: 'nearby',
          label: 'Include roles in Uganda, Tanzania and Rwanda',
          count: 3,
          count_capped: true,
          countries: ['UG', 'TZ', 'RW'],
        },
        { kind: 'remote', label: 'Also show remote roles open to Kenya', count: 1 },
      ],
    });
    widen.mockResolvedValue({ ok: true, kind: 'nearby' });
    const onWidened = vi.fn();
    render(<EmptyShortlist onWidened={onWidened} />);

    expect(screen.getByText(/haven.t found a role that fits your CV yet/)).toBeInTheDocument();
    const nearby = await screen.findByRole('button', {
      name: /Include roles in Uganda, Tanzania and Rwanda \(3\+ roles\)/,
    });
    expect(
      screen.getByRole('button', { name: /remote roles open to Kenya \(1 role\)/ })
    ).toBeInTheDocument();
    expect(screen.getByText(/We'll email you when one fits/)).toBeInTheDocument();

    fireEvent.click(nearby);
    await waitFor(() => expect(widen).toHaveBeenCalledWith('nearby'));
    await waitFor(() => expect(onWidened).toHaveBeenCalled());
    expect(screen.queryByRole('button', { name: /Uganda/ })).not.toBeInTheDocument();
  });

  it('renders the honest empty state without suggestions when none would help', async () => {
    fetchState.mockResolvedValue({
      empty: true,
      alerts: { email: true, delay_hours: 0 },
      suggestions: [],
    });
    render(<EmptyShortlist onWidened={vi.fn()} />);
    expect(await screen.findByText(/as soon as one fits/)).toBeInTheDocument();
    expect(screen.queryByText(/Want to see more roles/)).not.toBeInTheDocument();
  });
});

describe('EmptyShortlist when matches exist', () => {
  it('renders nothing', async () => {
    fetchState.mockResolvedValue({
      empty: false,
      alerts: { email: true, delay_hours: 0 },
      suggestions: [],
    });
    const onEmptyChange = vi.fn();
    render(<EmptyShortlist onWidened={vi.fn()} onEmptyChange={onEmptyChange} />);
    await waitFor(() => expect(onEmptyChange).toHaveBeenCalledWith(false));
    await waitFor(() => expect(screen.queryByTestId('empty-shortlist')).not.toBeInTheDocument());
  });
});
