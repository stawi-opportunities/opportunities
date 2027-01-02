import { describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { SettingsAccount } from '@/components/settings/SettingsAccount';

vi.mock('@/hooks/useToast', () => ({ useToast: () => ({ push: vi.fn() }) }));
vi.mock('@/api/profile', async (orig) => {
  const real = await orig<typeof import('@/api/profile')>();
  return { ...real, fetchEmployerDiscovery: vi.fn(() => new Promise(() => {})) };
});

const t = (_k: string, fallback?: string) => fallback ?? _k;

function renderAccount(onOpenPrivacy = vi.fn()) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={client}>
      <SettingsAccount t={t} onOpenPrivacy={onOpenPrivacy} />
    </QueryClientProvider>
  );
}

describe('SettingsAccount', () => {
  it('keeps account settings and sends data export/delete to Privacy & data', () => {
    const onOpenPrivacy = vi.fn();
    renderAccount(onOpenPrivacy);

    expect(screen.getByRole('heading', { name: 'Help and support' })).toBeInTheDocument();
    expect(screen.getByRole('heading', { name: 'Privacy & data' })).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: 'Download my data' })).toBeNull();
    expect(screen.queryByRole('button', { name: 'Delete my account' })).toBeNull();

    fireEvent.click(screen.getByRole('button', { name: 'Open Privacy & data' }));
    expect(onOpenPrivacy).toHaveBeenCalledTimes(1);
  });
});
