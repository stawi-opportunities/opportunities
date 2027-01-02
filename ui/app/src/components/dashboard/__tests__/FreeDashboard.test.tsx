import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { tierAccess } from '@/utils/freeTier';
import { FREE_TIER } from '@design/brand';

// FreeDashboard is the search-first fallback when free_tier.json has
// visibleMatches 0; with the shipped shortlist the dashboard shows
// MatchesPanel instead.
const zeroShortlist = () => tierAccess('none', { ...FREE_TIER, visibleMatches: 0 });

let summary: unknown = null;
let profile: unknown = null;
vi.mock('@/api/candidates', async (orig) => ({
  ...(await orig<typeof import('@/api/candidates')>()),
  fetchMatchSummary: () => Promise.resolve(summary),
}));
vi.mock('@/api/profile', async (orig) => ({
  ...(await orig<typeof import('@/api/profile')>()),
  fetchProfileFields: () => Promise.resolve(profile),
}));
vi.mock('@/utils/checkout', () => ({
  startCheckoutAndNavigate: vi.fn(),
  stashPendingPrompt: vi.fn(),
}));
vi.mock('@/api/billing', async (orig) => ({
  ...(await orig<typeof import('@/api/billing')>()),
  fetchBillingPlans: vi.fn(async () => {
    throw new Error('not in tests');
  }),
}));

import { FreeDashboard } from '../FreeDashboard';

const original = window.location;
let assign: ReturnType<typeof vi.fn>;

function wrap(welcome = false) {
  return render(
    <QueryClientProvider
      client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}
    >
      <FreeDashboard tier={zeroShortlist()} welcome={welcome} />
    </QueryClientProvider>
  );
}

beforeEach(() => {
  summary = null;
  profile = {
    target_job_title: 'Cook',
    preferred_countries: ['KE'],
    preferred_locations: ['Kisumu'],
  };
  assign = vi.fn();
  Object.defineProperty(window, 'location', { configurable: true, value: { ...original, assign } });
});
afterEach(() => {
  Object.defineProperty(window, 'location', { configurable: true, value: original });
});

describe('FreeDashboard', () => {
  it('is search-first: the job and place from the profile, searched on /jobs/', async () => {
    wrap();
    const job = await screen.findByDisplayValue('Cook');
    expect(screen.getByLabelText('Where')).toHaveValue('Kisumu');
    fireEvent.change(job, { target: { value: 'Head cook' } });
    fireEvent.click(screen.getByRole('button', { name: 'Search jobs' }));
    expect(assign).toHaveBeenCalledWith('/jobs/?q=Head+cook&l=Kisumu');
  });

  it('says how many strong matches were found, with a locked preview and no job details', async () => {
    summary = { paid: false, matches: 9, strong: 4 };
    wrap();
    expect(await screen.findByText('4 strong matches found for you')).toBeInTheDocument();
    expect(screen.getByText(/get their best match the moment it appears/)).toBeInTheDocument();
    expect(screen.getByText(/Subscribe to see them/)).toBeInTheDocument();
    const preview = screen.getByTestId('free-locked-preview');
    expect(preview.querySelectorAll('li')).toHaveLength(4);
    expect(preview).toHaveAttribute('aria-hidden', 'true');
    expect(preview.textContent).toBe('');
  });

  it('one strong match reads in the singular; the preview is capped', async () => {
    summary = { paid: false, matches: 40, strong: 1 };
    wrap();
    expect(await screen.findByText('1 strong match found for you')).toBeInTheDocument();
    expect(screen.getByTestId('free-locked-preview').querySelectorAll('li')).toHaveLength(1);
  });

  it('no strong match: says so plainly, no number, no preview', async () => {
    summary = { paid: false, matches: 0, strong: 0 };
    wrap();
    expect(
      await screen.findByText('We are looking for strong matches for you')
    ).toBeInTheDocument();
    expect(screen.queryByTestId('free-locked-preview')).toBeNull();
  });

  it('without an answer from the server, no number is invented', async () => {
    summary = null;
    wrap();
    expect(await screen.findByText('Let us find the jobs that fit you')).toBeInTheDocument();
    expect(screen.getByRole('heading', { name: /let us find/i }).textContent).not.toMatch(/\d/);
    expect(screen.queryByTestId('free-locked-preview')).toBeNull();
  });

  it('explains the free sample match and offers to subscribe, no countdown', async () => {
    wrap(true);
    expect(await screen.findByTestId('welcome-free')).toBeInTheDocument();
    expect(screen.getByTestId('free-teaser-note')).toHaveTextContent(
      'one sample match at most every 2 days, 2 days after subscribers get it'
    );
    expect(document.querySelectorAll('[data-options="subscription"] [data-plan]')).toHaveLength(2);
    expect(screen.getByText('Get your best matches sent to you')).toBeInTheDocument();
    expect(document.body.textContent).not.toMatch(/hurry|left today|ends in|only \d+ left/i);
  });

  it('makes no claim before the counts arrive, or without them', async () => {
    summary = null;
    wrap();
    await screen.findByText('Let us find the jobs that fit you');
    expect(screen.queryByText(/Nothing strong yet/)).toBeNull();
  });

  it('a paused plan is asked to renew, not to subscribe', async () => {
    summary = { paid: false, matches: 3, strong: 2 };
    render(
      <QueryClientProvider
        client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}
      >
        <FreeDashboard tier={{ ...zeroShortlist(), paused: true }} />
      </QueryClientProvider>
    );
    expect(await screen.findByText(/Renew your plan to see them/)).toBeInTheDocument();
    expect(screen.getByTestId('free-teaser-note')).toHaveTextContent('Until you renew');
  });

  it('the search form has a name', async () => {
    wrap();
    expect(await screen.findByRole('search', { name: 'Find jobs' })).toBeInTheDocument();
  });
});
