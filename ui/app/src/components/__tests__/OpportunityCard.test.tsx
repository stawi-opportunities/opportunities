import { describe, it, expect, vi } from 'vitest';
import { render, screen, fireEvent } from '@testing-library/react';
import { OpportunityCard } from '../OpportunityCard';
import type { FeedItem } from '@/api/candidates';

vi.mock('@/providers/AuthProvider', () => ({
  useAuth: () => ({
    state: 'authenticated',
    hasSession: true,
    ready: true,
    login: vi.fn(),
    logout: vi.fn(),
    runtime: {},
  }),
}));

vi.mock('@/hooks/useSubscription', () => ({
  useSubscription: () => ({
    data: { status: 'active', plan: 'pro' },
    isLoading: false,
    isError: false,
  }),
}));

const baseItem: FeedItem = {
  opportunity_id: 'opp_1',
  score: 0.82,
  starred: false,
  created_at: '2026-05-23T10:00:00Z',
};

const listingSnapshot = {
  title: 'Senior Engineer',
  company: 'Acme',
  location: 'Nairobi',
  kind: 'job',
  slug: 'senior-engineer-acme',
  id: 'opp_1',
};

describe('OpportunityCard', () => {
  it("shows the matcher's reason line when the match has one", () => {
    const item: FeedItem = {
      ...baseItem,
      reason: 'Matches your 9 years as ICU Nurse · Nairobi, Kenya · Senior',
    };
    render(
      <OpportunityCard
        item={item}
        snapshot={null}
        onStar={vi.fn()}
        onUnstar={vi.fn()}
        onApply={vi.fn()}
      />
    );
    expect(screen.getByTestId('why-matched')).toHaveTextContent(
      'Matches your 9 years as ICU Nurse · Nairobi, Kenya · Senior'
    );
  });

  it('renders structured fit evidence, hard vs soft gaps, guidance, summary and why-now', () => {
    const item: FeedItem = {
      ...baseItem,
      reason: 'Matches your 4 years as Backend Engineer',
      fit_explanation: {
        summary:
          '2 requirements matched from your CV/profile; 1 must-have gap and 1 soft gap to check.',
        why_now: {
          reason: 'active_recommendation',
          explanation:
            'This is your current job recommendation, chosen from your CV and job preferences.',
        },
        requirements_met: [
          { requirement: 'Go', evidence: 'Your skills list includes "Go"', source: 'skills' },
          {
            requirement: 'PostgreSQL',
            evidence: 'Your CV/profile mentions "PostgreSQL"',
            source: 'candidate_profile_or_cv',
          },
        ],
        gaps: [
          {
            requirement: 'CPA certification',
            kind: 'hard',
            evidence: '"CPA certification" was not found in your CV, profile or skills.',
            action: 'Check whether you can show it in your CV before applying.',
          },
          {
            requirement: 'Kubernetes',
            kind: 'soft',
            evidence: '"Kubernetes" was not found in your CV or profile text.',
            action: 'If you have real experience with "Kubernetes", add it to your CV and skills.',
          },
        ],
      },
    };
    render(
      <OpportunityCard
        item={item}
        snapshot={null}
        onStar={vi.fn()}
        onUnstar={vi.fn()}
        onApply={vi.fn()}
      />
    );
    expect(screen.getByTestId('fit-explanation')).toBeInTheDocument();
    expect(screen.getByTestId('fit-why-now')).toHaveTextContent(/current job recommendation/);
    expect(screen.getByTestId('fit-summary')).toHaveTextContent(/must-have gap/);
    expect(screen.getByTestId('fit-requirements-met')).toHaveTextContent(/Go/);
    expect(screen.getByTestId('fit-requirements-met')).toHaveTextContent(/skills list includes/);
    expect(screen.getByTestId('fit-hard-blockers')).toHaveTextContent(/Must-have blockers/);
    expect(screen.getByTestId('fit-hard-blockers')).toHaveTextContent(/CPA certification/);
    expect(screen.getByTestId('fit-soft-gaps')).toHaveTextContent(/Soft gaps to check/);
    expect(screen.getByTestId('fit-soft-gaps')).toHaveTextContent(/Kubernetes/);
    expect(screen.getByTestId('fit-soft-gaps')).toHaveTextContent(/If you have real experience/);
    // Structured explanation replaces the one-line fallback (no duplicate).
    expect(screen.queryByText(/Matches your 4 years as Backend Engineer/)).toBeNull();
  });

  it('shows the reason on a free-tier card when the fit score is hidden', () => {
    const item: FeedItem = {
      ...baseItem,
      score: undefined,
      reason: 'Matches your 4 years as Backend Engineer · Nairobi, Kenya · Senior',
    };
    render(
      <OpportunityCard
        item={item}
        snapshot={null}
        onStar={vi.fn()}
        onUnstar={vi.fn()}
        showScore={false}
      />
    );
    expect(screen.getByTestId('why-matched')).toHaveTextContent(
      'Matches your 4 years as Backend Engineer · Nairobi, Kenya · Senior'
    );
    expect(screen.queryByTitle(/match score/i)).toBeNull();
  });

  it('falls back to the score band line without a reason', () => {
    render(
      <OpportunityCard
        item={baseItem}
        snapshot={null}
        onStar={vi.fn()}
        onUnstar={vi.fn()}
        onApply={vi.fn()}
      />
    );
    expect(screen.getByTestId('why-matched')).toHaveTextContent(/82% match/);
  });

  it('renders the match score when present', () => {
    render(
      <OpportunityCard
        item={baseItem}
        snapshot={null}
        onStar={vi.fn()}
        onUnstar={vi.fn()}
        onApply={vi.fn()}
      />
    );
    expect(screen.getByTitle(/match score/i)).toHaveTextContent(/82/);
  });

  it('omits the match score when score is missing', () => {
    const item: FeedItem = { ...baseItem, score: undefined };
    render(
      <OpportunityCard
        item={item}
        snapshot={null}
        onStar={vi.fn()}
        onUnstar={vi.fn()}
        onApply={vi.fn()}
      />
    );
    expect(screen.queryByText(/%/)).not.toBeInTheDocument();
  });

  it('star button calls onStar when unstarred', () => {
    const onStar = vi.fn();
    render(
      <OpportunityCard
        item={baseItem}
        snapshot={null}
        onStar={onStar}
        onUnstar={vi.fn()}
        onApply={vi.fn()}
      />
    );
    fireEvent.click(screen.getByRole('button', { name: /save opportunity/i }));
    expect(onStar).toHaveBeenCalledWith('opp_1');
  });

  it('star button calls onUnstar when starred', () => {
    const onUnstar = vi.fn();
    const item = { ...baseItem, starred: true };
    render(
      <OpportunityCard
        item={item}
        snapshot={null}
        onStar={vi.fn()}
        onUnstar={onUnstar}
        onApply={vi.fn()}
      />
    );
    fireEvent.click(screen.getByRole('button', { name: /remove from saved/i }));
    expect(onUnstar).toHaveBeenCalledWith('opp_1');
  });

  it('shows Apply button when not applied; hides it once applied', () => {
    const onApply = vi.fn();
    const { rerender } = render(
      <OpportunityCard
        item={baseItem}
        snapshot={null}
        onStar={vi.fn()}
        onUnstar={vi.fn()}
        onApply={onApply}
      />
    );
    fireEvent.click(screen.getByRole('button', { name: /apply/i }));
    expect(onApply).toHaveBeenCalledWith('opp_1');

    rerender(
      <OpportunityCard
        item={{
          ...baseItem,
          application: {
            status: 'applied',
            applied_at: baseItem.created_at,
            last_event_at: baseItem.created_at,
            method: 'manual',
          },
        }}
        snapshot={null}
        onStar={vi.fn()}
        onUnstar={vi.fn()}
        onApply={onApply}
      />
    );
    expect(screen.queryByRole('button', { name: /^apply$/i })).not.toBeInTheDocument();
    expect(screen.getByText(/applied/i)).toBeInTheDocument();
  });

  it('triage mode shows only Save and Dismiss, links body to listing', () => {
    const onStar = vi.fn();
    const onDismiss = vi.fn();
    const item: FeedItem = { ...baseItem, match_id: 'match_1' };
    render(
      <OpportunityCard
        item={item}
        snapshot={listingSnapshot}
        onStar={onStar}
        onUnstar={vi.fn()}
        onDismiss={onDismiss}
        actionsMode="triage"
      />
    );

    expect(screen.queryByRole('button', { name: /^apply$/i })).not.toBeInTheDocument();
    expect(screen.getByRole('link', { name: /view listing: senior engineer/i })).toHaveAttribute(
      'href',
      '/jobs/senior-engineer-acme/'
    );

    fireEvent.click(screen.getByRole('button', { name: /save opportunity/i }));
    expect(onStar).toHaveBeenCalledWith('opp_1');

    fireEvent.click(screen.getByRole('button', { name: /dismiss match/i }));
    expect(onDismiss).toHaveBeenCalledWith('match_1', 'opp_1');
  });

  it('triage mode without slug has no listing link', () => {
    const item: FeedItem = { ...baseItem, match_id: 'match_1' };
    render(
      <OpportunityCard
        item={item}
        snapshot={{ title: 'No slug role', kind: 'job' }}
        onStar={vi.fn()}
        onUnstar={vi.fn()}
        onDismiss={vi.fn()}
        actionsMode="triage"
      />
    );
    expect(screen.queryByRole('link', { name: /view listing/i })).not.toBeInTheDocument();
    expect(screen.getByRole('button', { name: /save opportunity/i })).toBeInTheDocument();
  });

  it.each([
    ['closed early, deadline still to come', true, new Date(Date.now() + 5 * 86_400_000)],
    ['deadline passed since the list loaded', undefined, new Date(Date.now() - 1000)],
  ])('an ended job is labelled and cannot be opened or applied to: %s', (_, ended, deadline) => {
    const onUnstar = vi.fn();
    const props = {
      snapshot: {
        ...listingSnapshot,
        has_how_to_apply: true,
        posted_at: new Date().toISOString(),
        deadline: deadline.toISOString(),
      },
      onStar: vi.fn(),
      onUnstar,
      onApply: vi.fn(),
    };
    const item: FeedItem = { ...baseItem, starred: true, reason: 'Matches you', ended };
    const { rerender } = render(<OpportunityCard item={item} {...props} />);
    const bare = () => {
      expect(screen.getByText('Ended')).toBeInTheDocument();
      expect(screen.queryByRole('link')).toBeNull();
      expect(screen.queryByRole('button', { name: /apply/i })).toBeNull();
      expect(
        screen.queryByText(/apply by(?!.*expired)|closing soon|% match|matches you|^new$/i)
      ).toBeNull();
    };
    bare();
    fireEvent.click(screen.getByRole('button', { name: 'Remove from saved' }));
    expect(onUnstar).toHaveBeenCalledWith('opp_1');

    rerender(
      <OpportunityCard item={{ ...item, starred: false }} {...props} actionsMode="triage" />
    );
    bare();
    expect(screen.queryByRole('button', { name: 'Save opportunity' })).toBeNull();
  });
});
