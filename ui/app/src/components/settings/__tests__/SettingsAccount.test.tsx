import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import * as api from '@/api/profile';
import { SettingsAccount } from '@/components/settings/SettingsAccount';

const logout = vi.fn();
vi.mock('@/providers/AuthProvider', () => ({ useAuth: () => ({ logout }) }));
vi.mock('@/hooks/useToast', () => ({ useToast: () => ({ push: vi.fn() }) }));
vi.mock('@/api/profile', async (orig) => {
  const real = await orig<typeof import('@/api/profile')>();
  return { ...real, deleteAccount: vi.fn(), exportMyData: vi.fn() };
});

const t = (_k: string, fallback?: string) => fallback ?? _k;

function renderAccount() {
  const client = new QueryClient({ defaultOptions: { mutations: { retry: false } } });
  return render(
    <QueryClientProvider client={client}>
      <SettingsAccount t={t} />
    </QueryClientProvider>
  );
}

/** An error as @stawi/auth-runtime throws it: status in the message, body embedded. */
function apiError(status: number, title: string, detail: string) {
  return new Error(`API ${status}: ${JSON.stringify({ title, status, detail })}`);
}

const createObjectURL = vi.fn(() => 'blob:my-data');
const revokeObjectURL = vi.fn();

beforeEach(() => {
  logout.mockReset();
  logout.mockResolvedValue(undefined);
  vi.mocked(api.deleteAccount).mockReset();
  vi.mocked(api.exportMyData).mockReset();
  URL.createObjectURL = createObjectURL;
  URL.revokeObjectURL = revokeObjectURL;
});

afterEach(() => vi.restoreAllMocks());

describe('SettingsAccount: download my data', () => {
  it('downloads the data as a JSON file and says so', async () => {
    vi.mocked(api.exportMyData).mockResolvedValue({
      exported_at: '2026-12-09T10:00:00Z',
      profile: { name: 'Amina' },
    });
    const click = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => {});
    renderAccount();

    fireEvent.click(screen.getByRole('button', { name: 'Download my data' }));

    expect(await screen.findByRole('status')).toHaveTextContent('stawi-cv-my-data-2026-12-09.json');
    expect(click).toHaveBeenCalledTimes(1);
    const blob = (createObjectURL.mock.calls[0] as unknown as [Blob])[0];
    expect(blob.type).toBe('application/json');
    expect(await blob.text()).toContain('"name": "Amina"');
  });

  it('shows an error the user can act on when the download fails', async () => {
    vi.mocked(api.exportMyData).mockRejectedValue(new Error('NETWORK_ERROR'));
    renderAccount();

    fireEvent.click(screen.getByRole('button', { name: 'Download my data' }));

    expect(await screen.findByRole('alert')).toHaveTextContent(/could not download your data/i);
    expect(screen.getByRole('button', { name: 'Download my data' })).toBeEnabled();
  });
});

describe('SettingsAccount: delete account', () => {
  it('asks first, saying plainly what goes and what stays', async () => {
    renderAccount();

    fireEvent.click(screen.getByRole('button', { name: 'Delete my account' }));

    const confirm = screen.getByRole('region', { name: 'Delete your account?' });
    expect(within(confirm).getByText(/saved jobs/i)).toBeInTheDocument();
    expect(within(confirm).getByText(/work photos/i)).toBeInTheDocument();
    expect(within(confirm).getByText(/Applicant deleted their account/)).toBeInTheDocument();
    expect(within(confirm).getByText(/sign-in account/i)).toBeInTheDocument();
    expect(within(confirm).getByText(/cannot be undone/i)).toBeInTheDocument();
    expect(api.deleteAccount).not.toHaveBeenCalled();

    fireEvent.click(within(confirm).getByRole('button', { name: 'Keep my account' }));
    expect(screen.queryByRole('region', { name: 'Delete your account?' })).toBeNull();
    await waitFor(() =>
      expect(screen.getByRole('button', { name: 'Delete my account' })).toHaveFocus()
    );
  });

  it('deletes, then signs the user out', async () => {
    vi.mocked(api.deleteAccount).mockResolvedValue({ deleted: true, removed: {}, kept: [] });
    renderAccount();

    fireEvent.click(screen.getByRole('button', { name: 'Delete my account' }));
    fireEvent.click(screen.getByRole('button', { name: 'Yes, delete everything' }));

    expect(await screen.findByRole('status')).toHaveTextContent(/account is deleted/i);
    await waitFor(() => expect(logout).toHaveBeenCalledTimes(1));
    expect(api.deleteAccount).toHaveBeenCalledTimes(1);
  });

  it('explains a plan that still renews and links to the plan settings', async () => {
    vi.mocked(api.deleteAccount).mockRejectedValue(
      apiError(
        409,
        'plan_renews',
        'Your plan still renews every month. Cancel it in Settings, Subscription first, then delete your account.'
      )
    );
    renderAccount();

    fireEvent.click(screen.getByRole('button', { name: 'Delete my account' }));
    fireEvent.click(screen.getByRole('button', { name: 'Yes, delete everything' }));

    const alert = await screen.findByRole('alert');
    expect(alert).toHaveTextContent(/still renews every month/);
    expect(within(alert).getByRole('link', { name: /Go to your plan/ })).toHaveAttribute(
      'href',
      '#billing'
    );
    expect(logout).not.toHaveBeenCalled();
    expect(screen.getByRole('button', { name: 'Yes, delete everything' })).toBeEnabled();
  });

  it('asks the user to try again when the delete fails', async () => {
    vi.mocked(api.deleteAccount).mockRejectedValue(apiError(502, 'delete_failed', 'x'));
    renderAccount();

    fireEvent.click(screen.getByRole('button', { name: 'Delete my account' }));
    fireEvent.click(screen.getByRole('button', { name: 'Yes, delete everything' }));

    expect(await screen.findByRole('alert')).toHaveTextContent(/could not delete your account/i);
    expect(logout).not.toHaveBeenCalled();
  });

  it('says nothing was deleted when the employer applications could not be removed', async () => {
    vi.mocked(api.deleteAccount).mockRejectedValue(
      apiError(
        503,
        'employer_applications_unavailable',
        'We could not remove your applications to employers just now, so nothing was deleted. Please try again in a few minutes.'
      )
    );
    renderAccount();

    fireEvent.click(screen.getByRole('button', { name: 'Delete my account' }));
    fireEvent.click(screen.getByRole('button', { name: 'Yes, delete everything' }));

    expect(await screen.findByRole('alert')).toHaveTextContent(/nothing was deleted/);
    expect(logout).not.toHaveBeenCalled();
  });
});
