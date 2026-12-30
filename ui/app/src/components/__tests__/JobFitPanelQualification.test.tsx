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
