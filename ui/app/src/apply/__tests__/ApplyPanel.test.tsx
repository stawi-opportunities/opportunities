import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';

const auth = vi.hoisted(() => ({
  hasSession: true,
  ready: true,
  state: 'authenticated' as string,
  login: vi.fn(),
}));
const sub = vi.hoisted(() => ({ data: undefined as unknown, isLoading: false }));
const apply = vi.hoisted(() => vi.fn());
const startLogin = vi.hoisted(() => vi.fn());

vi.mock('@/providers/AuthProvider', () => ({ useAuth: () => auth }));
vi.mock('@/hooks/useSubscription', () => ({ useSubscription: () => sub }));
vi.mock('@/api/views', () => ({ pingApply: vi.fn() }));
vi.mock('@/auth/startLogin', () => ({ startLoginReturningTo: startLogin }));
vi.mock('../api', async (orig) => ({
  ...(await orig<typeof import('../api')>()),
  applyToJob: apply,
}));

import { ApplyPanel } from '../ApplyPanel';
import type { OpportunitySnapshot } from '@/types/snapshot';

const post = {
  kind: 'job',
  id: 'opp-1',
  slug: 'house-help-kisumu',
  title: 'House help',
  issuing_entity: '',
  attributes: { apply_channel: 'stawi_post', poster: 'household', ats_job_id: 'job-1' },
} as unknown as OpportunitySnapshot;
const hire = {
  kind: 'job',
  id: 'job-2',
  slug: 'nurse-nairobi',
  title: 'Nurse',
  issuing_entity: 'Afya Clinic',
  attributes: { apply_channel: 'stawi_hire' },
} as unknown as OpportunitySnapshot;

beforeEach(() => {
  Object.assign(auth, { hasSession: true, ready: true, state: 'authenticated' });
  Object.assign(sub, {
    data: { status: 'none', onboarding: { complete: true, missing: [] } },
    isLoading: false,
  });
});
afterEach(() => {
  apply.mockReset();
  startLogin.mockReset();
});

const submit = () => fireEvent.click(screen.getByRole('button', { name: 'Send application' }));

describe('ApplyPanel', () => {
  it('marks the page as application flow while mounted and clears it on unmount', () => {
    const { unmount } = render(<ApplyPanel snap={post} expired={false} />);
    expect(document.documentElement).toHaveAttribute('data-application-flow');
    unmount();
    expect(document.documentElement).not.toHaveAttribute('data-application-flow');
  });

  it('signed out: asks to sign in and comes back to #apply', () => {
    Object.assign(auth, { hasSession: false, state: 'unauthenticated' });
    startLogin.mockResolvedValue({ ok: true });
    render(<ApplyPanel snap={post} expired={false} />);
    const link = screen.getByRole('link', { name: 'Sign in to apply' });
    expect(link).toHaveAttribute('href', '/login/?next=%2Fjobs%2Fhouse-help-kisumu%2F%23apply');
    fireEvent.click(link);
    expect(startLogin).toHaveBeenCalledWith(auth.login, '/jobs/house-help-kisumu/#apply');
    expect(screen.queryByTestId('apply-form')).toBeNull();
  });

  it('without the onboarding minimum: sends the seeker through onboarding and back', () => {
    sub.data = { status: 'none', onboarding: { complete: false, missing: ['occupation'] } };
    render(<ApplyPanel snap={post} expired={false} />);
    expect(screen.getByRole('link', { name: 'Finish your profile' })).toHaveAttribute(
      'href',
      '/onboarding/?next=%2Fjobs%2Fhouse-help-kisumu%2F%23apply'
    );
    expect(screen.queryByTestId('apply-form')).toBeNull();
  });

  it('an older backend that does not say (unknown) does not gate', () => {
    sub.data = { status: 'none' };
    render(<ApplyPanel snap={post} expired={false} />);
    expect(screen.getByTestId('apply-form')).toBeInTheDocument();
  });

  it('needs the consent box ticked, then applies with the ATS job id and note', async () => {
    apply.mockResolvedValue({
      kind: 'applied',
      created: true,
      application: { id: 'a1', createdAt: '2026-12-03T08:00:00Z' },
    });
    render(<ApplyPanel snap={post} expired={false} />);
    submit();
    expect(apply).not.toHaveBeenCalled();
    expect(screen.getByRole('alert')).toHaveTextContent('Tick the box');
    expect(screen.getByRole('checkbox')).toHaveFocus();

    fireEvent.click(screen.getByRole('checkbox', { name: /I agree to share my Stawi CV profile/ }));
    fireEvent.change(screen.getByLabelText(/A note to the employer/), {
      target: { value: 'I can start on Monday.' },
    });
    submit();
    await screen.findByTestId('apply-done');
    expect(apply).toHaveBeenCalledWith(
      'job-1',
      'I can start on Monday.',
      expect.stringMatching(/^apply_/)
    );
    expect(
      screen.getByText('Applied. The employer will contact you through Stawi CV.')
    ).toBeInTheDocument();
    expect(screen.getByRole('link', { name: 'See my applications' })).toHaveAttribute(
      'href',
      '/dashboard/#applications'
    );
  });

  it('already applied: says when', async () => {
    apply.mockResolvedValue({
      kind: 'applied',
      created: false,
      application: { id: 'a1', createdAt: '2026-11-30T08:00:00Z' },
    });
    render(<ApplyPanel snap={hire} expired={false} />);
    fireEvent.click(screen.getByRole('checkbox'));
    submit();
    expect(await screen.findByText('You applied on 30 Nov 2026.')).toBeInTheDocument();
    // A Hire job uses its listing id; no poster line or safety note.
    expect(apply).toHaveBeenCalledWith('job-2', '', expect.any(String));
    expect(screen.queryByText(/Posted by|Never pay/)).toBeNull();
  });

  it.each([
    ['limit', /a lot of applications in the last hour/],
    ['unavailable', /Applying isn't available right now/],
    ['error', /Something went wrong/],
  ] as const)('shows %s plainly and keeps the form', async (kind, text) => {
    apply.mockResolvedValue({ kind });
    render(<ApplyPanel snap={post} expired={false} />);
    fireEvent.click(screen.getByRole('checkbox'));
    submit();
    expect(await screen.findByTestId('apply-error')).toHaveTextContent(text);
    expect(screen.getByTestId('apply-form')).toBeInTheDocument();
  });

  it('retries a lost answer with the same idempotency key, a new attempt with a new one', async () => {
    apply.mockResolvedValueOnce({ kind: 'unavailable' }).mockResolvedValueOnce({ kind: 'limit' });
    apply.mockResolvedValueOnce({ kind: 'limit' });
    render(<ApplyPanel snap={post} expired={false} />);
    fireEvent.click(screen.getByRole('checkbox'));
    submit();
    await screen.findByTestId('apply-error');
    submit();
    await waitFor(() => expect(apply).toHaveBeenCalledTimes(2));
    await waitFor(() => expect(screen.getByTestId('apply-error')).toHaveTextContent(/last hour/));
    submit();
    await waitFor(() => expect(apply).toHaveBeenCalledTimes(3));
    const keys = apply.mock.calls.map((c) => c[2]);
    expect(keys[1]).toBe(keys[0]);
    expect(keys[2]).not.toBe(keys[1]);
  });

  it('a closed job (not_found) or an expired listing takes no applications', async () => {
    apply.mockResolvedValue({ kind: 'closed' });
    const { unmount } = render(<ApplyPanel snap={post} expired={false} />);
    fireEvent.click(screen.getByRole('checkbox'));
    submit();
    expect(await screen.findByTestId('apply-closed')).toHaveTextContent(/no longer taking/);
    unmount();
    render(<ApplyPanel snap={post} expired />);
    expect(screen.getByTestId('apply-closed')).toBeInTheDocument();
    expect(screen.queryByTestId('apply-form')).toBeNull();
  });

  it('caps the note at 4000 characters', () => {
    render(<ApplyPanel snap={post} expired={false} />);
    fireEvent.change(screen.getByLabelText(/A note to the employer/), {
      target: { value: 'x'.repeat(4001) },
    });
    expect(screen.getByText('Keep the note under 4000 letters.')).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Send application' })).toBeDisabled();
  });

  it('a household post names the household and links "report this ad"; no phone UI', () => {
    render(<ApplyPanel snap={post} expired={false} />);
    expect(screen.getByText('Posted by a household')).toBeInTheDocument();
    expect(screen.getByRole('link', { name: 'report this ad' })).toBeInTheDocument();
    expect(document.body.textContent).not.toMatch(/phone|WhatsApp|call/i);
  });
});
