import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, waitFor, fireEvent } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { OpportunitySideChat } from '@/components/OpportunitySideChat';
import type { OpportunitySnapshot } from '@/types/snapshot';

const sendMeChat = vi.fn();
const fetchOnboardingDraft = vi.fn();

vi.mock('@/api/candidates', () => ({
  sendMeChat: (...a: unknown[]) => sendMeChat(...a),
  fetchOnboardingDraft: (...a: unknown[]) => fetchOnboardingDraft(...a),
}));

vi.mock('@/api/profile', () => ({
  uploadCV: vi.fn(),
  fetchCandidate: vi.fn(() => Promise.resolve(null)),
}));

vi.mock('@/providers/AuthProvider', () => ({
  useAuth: () => ({ state: 'authenticated', hasSession: true, login: vi.fn() }),
}));

const snap: OpportunitySnapshot = {
  schema_version: 1,
  kind: 'job',
  id: 'opp_1',
  slug: 'production-engineering',
  title: 'Production Engineering',
  issuing_entity: 'Meta',
  apply_url: 'https://example.com/apply',
  anchor_location: { city: 'Sunnyvale', country: 'US' },
};

const STORE_KEY = 'stawi.opportunity.chat.v2';

function snapN(n: number): OpportunitySnapshot {
  return {
    ...snap,
    id: `opp_${n}`,
    slug: `job-${n}`,
    title: `Job ${n}`,
    issuing_entity: `Company ${n}`,
    description: `Full description of job ${n}.`,
  };
}

function renderChat() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <OpportunitySideChat snap={snap} />
    </QueryClientProvider>
  );
}

describe('OpportunitySideChat', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    sessionStorage.clear();
    fetchOnboardingDraft.mockResolvedValue({ step: 1, fields: {}, messages: [] });
    sendMeChat.mockResolvedValue({
      reply: 'Tell me more about your preferences.',
      fields: { target_job_title: 'Engineer' },
      missing: [],
      ready: false,
      card: {
        title: 'Production Engineering',
        subtitle: 'Meta · Sunnyvale, US',
        href: '/jobs/production-engineering/',
        apply_url: 'https://example.com/apply',
        slug: 'production-engineering',
      },
      messages: [
        { role: 'user', content: 'What jobs are available in Uganda' },
        { role: 'assistant', content: 'Tell me more about your preferences.' },
      ],
    });
  });

  it('renders side rail and asks a question', async () => {
    renderChat();
    await waitFor(() =>
      expect(screen.getByText(/You're viewing Production Engineering/i)).toBeInTheDocument()
    );
    expect(screen.getByLabelText(/Ask a question about this opportunity/i)).toBeInTheDocument();
    expect(screen.getByRole('button', { name: /Upload resume/i })).toBeInTheDocument();

    fireEvent.change(screen.getByLabelText(/Ask a question about this opportunity/i), {
      target: { value: 'What jobs are available in Uganda' },
    });
    fireEvent.click(screen.getByRole('button', { name: /^Send$/i }));

    await waitFor(() => expect(sendMeChat).toHaveBeenCalled());
    const firstCall = sendMeChat.mock.calls[0]?.[0] as {
      message: string;
      context?: string;
      opportunity?: { slug?: string; title?: string };
    };
    // User text stays clean; job context is structured, not inlined into the bubble.
    expect(firstCall.message).toBe('What jobs are available in Uganda');
    expect(firstCall.message).not.toMatch(/\[Viewing opportunity/);
    expect(firstCall.context).toBe('opportunity');
    expect(firstCall.opportunity?.slug).toBe('production-engineering');
    await waitFor(() =>
      expect(screen.getByText(/Tell me more about your preferences/i)).toBeInTheDocument()
    );
    // The turn is labelled with the job it was about; the composer shows the job in view.
    expect(screen.getByTestId('chat-job-ref')).toHaveTextContent(
      'About Production Engineering · Meta'
    );
    expect(screen.getByTestId('job-context-bar')).toHaveTextContent(
      'Asking about Production Engineering · Meta'
    );
  });

  it('keeps one shared transcript when navigating to another job', async () => {
    const { rerender } = render(
      <QueryClientProvider
        client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}
      >
        <OpportunitySideChat snap={snap} />
      </QueryClientProvider>
    );
    await waitFor(() =>
      expect(screen.getByText(/You're viewing Production Engineering/i)).toBeInTheDocument()
    );
    fireEvent.change(screen.getByLabelText(/Ask a question about this opportunity/i), {
      target: { value: 'Do I fit?' },
    });
    fireEvent.click(screen.getByRole('button', { name: /^Send$/i }));
    await waitFor(() => expect(screen.getByText(/Tell me more/i)).toBeInTheDocument());

    const snap2: OpportunitySnapshot = {
      ...snap,
      id: 'opp_2',
      slug: 'project-manager-sa',
      title: 'Project Manager (IT Infrastructure Rollouts)',
      issuing_entity: 'HandPicked Recruitment',
      anchor_location: { country: 'SA' },
    };
    rerender(
      <QueryClientProvider
        client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}
      >
        <OpportunitySideChat snap={snap2} />
      </QueryClientProvider>
    );
    await waitFor(() =>
      expect(screen.getByTestId('job-context-bar')).toHaveTextContent(
        'Asking about Project Manager (IT Infrastructure Rollouts) · HandPicked Recruitment'
      )
    );
    // Viewing the second job added nothing to the transcript.
    expect(screen.queryByText(/You're viewing Project Manager/i)).not.toBeInTheDocument();
    const stored = JSON.parse(sessionStorage.getItem(STORE_KEY) ?? '{}');
    expect(stored.jobs.map((j: { id: string }) => j.id)).toEqual(['opp_1']);
    // Prior turn still in the shared session.
    expect(screen.getByText(/Tell me more about your preferences/i)).toBeInTheDocument();
    expect(screen.getByText(/Do I fit/i)).toBeInTheDocument();
  });

  it('does not continue onboarding transcript in a job chat', async () => {
    fetchOnboardingDraft.mockResolvedValue({
      step: 2,
      fields: { target_job_title: 'Engineer' },
      messages: [
        { role: 'user', content: 'Prior onboarding message' },
        { role: 'assistant', content: 'Prior reply from last session' },
      ],
    });
    renderChat();
    await waitFor(() =>
      expect(screen.getByText(/You're viewing Production Engineering/i)).toBeInTheDocument()
    );
    expect(screen.queryByText(/Prior reply from last session/i)).not.toBeInTheDocument();
    expect(screen.queryByText(/Prior onboarding message/i)).not.toBeInTheDocument();
  });

  it('renders clean user content without viewing chrome', async () => {
    sendMeChat.mockResolvedValue({
      reply: 'Got it.',
      fields: {},
      missing: ['target_job_title'],
      ready: false,
      messages: [
        {
          role: 'user',
          content:
            '[Viewing opportunity: "Production Engineering" at Meta. slug=production-engineering]\n\nDo I fit this role?',
        },
        { role: 'assistant', content: 'Got it.' },
      ],
    });
    renderChat();
    await waitFor(() =>
      expect(screen.getByText(/You're viewing Production Engineering/i)).toBeInTheDocument()
    );
    fireEvent.change(screen.getByLabelText(/Ask a question about this opportunity/i), {
      target: { value: 'Do I fit this role?' },
    });
    fireEvent.click(screen.getByRole('button', { name: /^Send$/i }));
    await waitFor(() => expect(screen.getByText('Do I fit this role?')).toBeInTheDocument());
    expect(screen.queryByText(/\[Viewing opportunity/i)).not.toBeInTheDocument();
  });

  it('viewing jobs without writing leaves nothing behind', async () => {
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const view = (n: number) => (
      <QueryClientProvider client={qc}>
        <OpportunitySideChat snap={snapN(n)} />
      </QueryClientProvider>
    );
    const { rerender } = render(view(1));
    await waitFor(() => expect(screen.getByText(/You're viewing Job 1/i)).toBeInTheDocument());
    rerender(view(2));
    await waitFor(() => expect(screen.getByText(/You're viewing Job 2/i)).toBeInTheDocument());
    rerender(view(3));
    await waitFor(() => expect(screen.getByText(/You're viewing Job 3/i)).toBeInTheDocument());

    expect(sendMeChat).not.toHaveBeenCalled();
    expect(screen.queryByText(/You're viewing Job 1/i)).not.toBeInTheDocument();
    expect(sessionStorage.getItem(STORE_KEY)).toBeNull();
  });

  it('engaging a job records one compact reference, once', async () => {
    sendMeChat.mockResolvedValue({
      reply: 'Looks like a fit.',
      fields: {},
      missing: [],
      ready: false,
    });
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const view = (n: number) => (
      <QueryClientProvider client={qc}>
        <OpportunitySideChat snap={snapN(n)} />
      </QueryClientProvider>
    );
    const { rerender } = render(view(1));
    await waitFor(() => expect(screen.getByText(/You're viewing Job 1/i)).toBeInTheDocument());
    rerender(view(2));
    await waitFor(() =>
      expect(screen.getByTestId('job-context-bar')).toHaveTextContent('Job 2 · Company 2')
    );

    fireEvent.click(screen.getByRole('button', { name: 'Am I a fit?' }));
    await waitFor(() => expect(screen.getByText('Looks like a fit.')).toBeInTheDocument());
    fireEvent.change(screen.getByLabelText(/Ask a question about this opportunity/i), {
      target: { value: 'And the salary?' },
    });
    fireEvent.click(screen.getByRole('button', { name: /^Send$/i }));
    await waitFor(() => expect(sendMeChat).toHaveBeenCalledTimes(2));
    await waitFor(() => expect(screen.getAllByText('Looks like a fit.')).toHaveLength(2));

    const first = sendMeChat.mock.calls[0]?.[0] as { message: string; opportunity: { id: string } };
    expect(first.message).toBe('Am I a fit for this role?');
    expect(first.opportunity.id).toBe('opp_2');
    const second = sendMeChat.mock.calls[1]?.[0] as { history: { job?: { id: string } }[] };
    expect(second.history[0]?.job).toEqual({
      id: 'opp_2',
      slug: 'job-2',
      title: 'Job 2',
      company: 'Company 2',
    });

    rerender(view(3));
    await waitFor(() =>
      expect(screen.getByTestId('job-context-bar')).toHaveTextContent('Job 3 · Company 3')
    );
    const stored = JSON.parse(sessionStorage.getItem(STORE_KEY) ?? '{}');
    expect(stored.jobs).toEqual([
      { id: 'opp_2', slug: 'job-2', title: 'Job 2', company: 'Company 2' },
    ]);
    expect(JSON.stringify(stored)).not.toContain('Full description');
    expect(JSON.stringify(stored)).not.toContain('Job 1');
    expect(JSON.stringify(stored)).not.toContain('Job 3');
    expect(screen.getAllByTestId('chat-job-ref')).toHaveLength(1);
  });

  it('drops what the v1 store auto-collected', async () => {
    sessionStorage.setItem(
      'stawi.opportunity.chat.v1',
      JSON.stringify({
        messages: [
          {
            role: 'assistant',
            content: "You're viewing Job 1 at A.",
            card: { title: 'Job 1', href: '/jobs/1/' },
          },
          {
            role: 'assistant',
            content: "You're viewing Job 2 at B.",
            card: { title: 'Job 2', href: '/jobs/2/' },
          },
          { role: 'user', content: 'Is it remote?' },
          {
            role: 'assistant',
            content: 'Yes, remote.',
            card: { title: 'Job 2', href: '/jobs/2/' },
          },
        ],
        fields: {},
      })
    );
    renderChat();
    await waitFor(() => expect(screen.getByText('Yes, remote.')).toBeInTheDocument());
    expect(screen.queryByText(/You're viewing Job/i)).not.toBeInTheDocument();
    expect(sessionStorage.getItem('stawi.opportunity.chat.v1')).toBeNull();
  });
});
