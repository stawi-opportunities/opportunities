import { beforeEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import * as api from '@/api/profile';
import { SettingsEmployerDiscovery } from '@/components/settings/SettingsEmployerDiscovery';

const toast = vi.fn();
vi.mock('@/hooks/useToast', () => ({ useToast: () => ({ push: toast }) }));
vi.mock('@/api/profile', () => ({
  fetchEmployerDiscovery: vi.fn(),
  updateEmployerDiscovery: vi.fn(),
  NoProfileError: class NoProfileError extends Error {},
}));

function renderPanel() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={client}>
      <SettingsEmployerDiscovery />
    </QueryClientProvider>
  );
}

beforeEach(() => {
  toast.mockReset();
  vi.mocked(api.fetchEmployerDiscovery).mockReset();
  vi.mocked(api.updateEmployerDiscovery).mockReset();
});

describe('SettingsEmployerDiscovery', () => {
  it('is off by default and says exactly what employers would see', async () => {
    vi.mocked(api.fetchEmployerDiscovery).mockResolvedValue({ discoverable: false });
    renderPanel();

    const sw = await screen.findByRole('switch', { name: 'Employers can find me' });
    await waitFor(() => expect(sw).toBeEnabled());
    expect(sw).toHaveAttribute('aria-checked', 'false');
    expect(screen.getByText(/your name and your job title/i)).toBeInTheDocument();
    expect(screen.getByText(/never see your phone number or email/i)).toBeInTheDocument();
  });

  it('turns on with one tap and shows since when', async () => {
    vi.mocked(api.fetchEmployerDiscovery).mockResolvedValue({ discoverable: false });
    vi.mocked(api.updateEmployerDiscovery).mockResolvedValue({
      discoverable: true,
      since: '2026-12-10T08:00:00Z',
    });
    renderPanel();

    const sw = await screen.findByRole('switch', { name: 'Employers can find me' });
    await waitFor(() => expect(sw).toBeEnabled());
    fireEvent.click(sw);

    await waitFor(() => expect(api.updateEmployerDiscovery).toHaveBeenCalledWith(true));
    await waitFor(() => expect(sw).toHaveAttribute('aria-checked', 'true'));
    expect(screen.getByText(/On since 10 Dec 2026/)).toBeInTheDocument();
    expect(toast).toHaveBeenCalledWith('Employers can now find you.', 'success');
  });

  it('turns off and confirms employers can no longer find you', async () => {
    vi.mocked(api.fetchEmployerDiscovery).mockResolvedValue({
      discoverable: true,
      since: '2026-12-01T08:00:00Z',
    });
    vi.mocked(api.updateEmployerDiscovery).mockResolvedValue({ discoverable: false });
    renderPanel();

    const sw = await screen.findByRole('switch', { name: 'Employers can find me' });
    await waitFor(() => expect(sw).toHaveAttribute('aria-checked', 'true'));
    fireEvent.click(sw);

    await waitFor(() => expect(api.updateEmployerDiscovery).toHaveBeenCalledWith(false));
    await waitFor(() => expect(sw).toHaveAttribute('aria-checked', 'false'));
    expect(toast).toHaveBeenCalledWith('Employers can no longer find you.', 'success');
  });

  it('keeps the old state and says so when saving fails', async () => {
    vi.mocked(api.fetchEmployerDiscovery).mockResolvedValue({ discoverable: false });
    vi.mocked(api.updateEmployerDiscovery).mockRejectedValue(new Error('502'));
    renderPanel();

    const sw = await screen.findByRole('switch', { name: 'Employers can find me' });
    await waitFor(() => expect(sw).toBeEnabled());
    fireEvent.click(sw);

    await waitFor(() =>
      expect(toast).toHaveBeenCalledWith(expect.stringMatching(/could not save/i), 'error')
    );
    expect(sw).toHaveAttribute('aria-checked', 'false');
  });

  it('cannot be switched until the current state has loaded', async () => {
    vi.mocked(api.fetchEmployerDiscovery).mockReturnValue(new Promise(() => {}));
    renderPanel();

    expect(await screen.findByRole('switch', { name: 'Employers can find me' })).toBeDisabled();
  });

  it('explains what is shared before the switch, and what happens after turning it off', async () => {
    vi.mocked(api.fetchEmployerDiscovery).mockResolvedValue({ discoverable: false });
    renderPanel();

    const sw = await screen.findByRole('switch', { name: 'Employers can find me' });
    const shared = screen.getByText(/your name and your job title/i);
    expect(shared.compareDocumentPosition(sw) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(screen.getByText(/stay with that employer/i)).toBeInTheDocument();
    expect(screen.getByText(/may still get emails about those jobs/i)).toBeInTheDocument();
  });

  it('asks a seeker with no profile yet to finish it first', async () => {
    vi.mocked(api.fetchEmployerDiscovery).mockResolvedValue({ discoverable: false });
    vi.mocked(api.updateEmployerDiscovery).mockRejectedValue(new api.NoProfileError('no profile'));
    renderPanel();

    const sw = await screen.findByRole('switch', { name: 'Employers can find me' });
    await waitFor(() => expect(sw).toBeEnabled());
    fireEvent.click(sw);

    await waitFor(() =>
      expect(toast).toHaveBeenCalledWith(
        'Finish your profile first, then you can turn this on.',
        'error'
      )
    );
    expect(api.updateEmployerDiscovery).toHaveBeenCalledTimes(1);
    await waitFor(() => expect(sw).toBeEnabled());
  });

  it('offers to try again when the setting failed to load', async () => {
    vi.mocked(api.fetchEmployerDiscovery)
      .mockRejectedValueOnce(new Error('503'))
      .mockResolvedValueOnce({ discoverable: true, since: '2026-12-01T08:00:00Z' });
    renderPanel();

    fireEvent.click(await screen.findByRole('button', { name: 'Try again' }));

    const sw = await screen.findByRole('switch', { name: 'Employers can find me' });
    await waitFor(() => expect(sw).toHaveAttribute('aria-checked', 'true'));
    expect(screen.queryByRole('button', { name: 'Try again' })).not.toBeInTheDocument();
  });
});
