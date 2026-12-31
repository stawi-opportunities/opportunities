import { beforeEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { JobFitPanel } from '../JobFitPanel';
import * as tools from '@/api/tools';
import { resetMatchFeedbackStore } from '@/stores/matchFeedbackStore';

const auth = { state: 'authenticated', hasSession: true, ready: true, login: vi.fn() };
vi.mock('@/providers/AuthProvider', () => ({ useAuth: () => auth }));
vi.mock('@/api/tools', () => ({ fitJob: vi.fn() }));
vi.mock('@/api/matchFeedback', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api/matchFeedback')>();
  return {
    ...actual,
    fetchMatchFeedback: vi.fn().mockResolvedValue({ available: false, items: {} }),
    putMatchFeedback: vi.fn(),
    clearMatchFeedback: vi.fn(),
  };
});

beforeEach(() => {
  vi.clearAllMocks();
  resetMatchFeedbackStore();
  auth.hasSession = true;
});

describe('JobFitPanel qualification', () => {
  it('shows matched CV keywords and missing gaps separately', async () => {
    vi.mocked(tools.fitJob).mockResolvedValue({
      score: 58,
      label: 'moderate',
      signals: ['Semantic similarity (AI embeddings) used', 'Shared keywords: golang, postgres'],
      suggestions: [
        'Mirror exact skill phrases from the job into your Skills section — only where they are true',
      ],
      method: 'vector+live',
      matched_keywords: ['golang', 'postgres'],
      missing_keywords: ['kubernetes', 'terraform'],
    });
    render(<JobFitPanel opportunityId="o1" title="Backend Engineer" />);
    fireEvent.click(screen.getByRole('button', { name: 'Check fit' }));
    await waitFor(() => expect(screen.getByTestId('fit-matched-keywords')).toBeInTheDocument());
    expect(screen.getByTestId('fit-matched-keywords')).toHaveTextContent('golang');
    expect(screen.getByTestId('fit-matched-keywords')).toHaveTextContent('postgres');
    expect(screen.getByTestId('fit-missing-keywords')).toHaveTextContent('kubernetes');
    expect(screen.getByTestId('fit-missing-keywords')).toHaveTextContent('terraform');
    expect(screen.queryByText(/Shared keywords:/)).toBeNull();
  });

  it('renders structured requirement evidence and separates hard blockers from soft gaps', async () => {
    vi.mocked(tools.fitJob).mockResolvedValue({
      score: 64,
      label: 'moderate',
      signals: [],
      suggestions: [],
      method: 'vector+live',
      fit_explanation: {
        summary:
          '1 requirement matched from your CV/profile; 1 must-have gap and 1 soft gap to check.',
        why_now: {
          reason: 'profile_preferences',
          explanation: 'Shown because this role matches your CV and job preferences.',
        },
        requirements_met: [
          { requirement: 'go', evidence: 'Your skills list includes "go"', source: 'skills' },
        ],
        gaps: [
          {
            requirement: 'rn licence',
            kind: 'hard',
            evidence: '"rn licence" was not found in your CV, profile or skills.',
            action: 'Only apply if you can show this requirement.',
          },
          {
            requirement: 'sql',
            kind: 'soft',
            evidence: '"sql" was not found in your CV or profile text.',
            action:
              'If you have real experience with "sql", add it to your CV and skills. Otherwise, highlight closely related work and target roles that do not require it.',
          },
        ],
      },
    });
    render(<JobFitPanel opportunityId="o1" title="Data Analyst" />);
    fireEvent.click(screen.getByRole('button', { name: 'Check fit' }));
    await waitFor(() => expect(screen.getByTestId('fit-explanation')).toBeInTheDocument());
    expect(screen.getByTestId('fit-summary')).toHaveTextContent(/must-have gap/);
    expect(screen.getByTestId('fit-why-now')).toHaveTextContent(
      /matches your CV and job preferences/
    );
    expect(screen.getByTestId('fit-requirements-met')).toHaveTextContent(
      /skills list includes "go"/
    );
    expect(screen.getByTestId('fit-hard-blockers')).toHaveTextContent(/rn licence/);
    expect(screen.getByTestId('fit-soft-gaps')).toHaveTextContent(/sql/);
    expect(screen.getByTestId('fit-soft-gaps')).toHaveTextContent(/do not require it/);
  });

  it('does not claim gaps or matches when the API returns none', async () => {
    vi.mocked(tools.fitJob).mockResolvedValue({
      score: 0,
      label: 'weak',
      signals: ['No profile text — upload a CV for a better score'],
      suggestions: ['Upload your CV in Preferences'],
      method: 'keywords',
    });
    render(<JobFitPanel opportunityId="o1" title="Backend Engineer" />);
    fireEvent.click(screen.getByRole('button', { name: 'Check fit' }));
    await waitFor(() => expect(screen.getByText(/No profile text/)).toBeInTheDocument());
    expect(screen.queryByTestId('fit-matched-keywords')).toBeNull();
    expect(screen.queryByTestId('fit-missing-keywords')).toBeNull();
  });
});
