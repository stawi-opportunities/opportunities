import { describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';

const updateProfileFields = vi.fn();
vi.mock('@/api/profile', () => ({
  fetchProfileFields: () =>
    Promise.resolve({ target_job_title: 'Driver', preferred_countries: ['KE'] }),
  updateProfileFields: (p: unknown) => updateProfileFields(p),
}));
vi.mock('@/hooks/useMatchingProfileGate', () => ({
  useMatchingProfileGate: () => ({ checking: false, readiness: null }),
}));
vi.mock('@/components/dashboard/PreferencesPanel', () => ({ PreferencesPanel: () => null }));
vi.mock('@/hooks/useToast', () => ({ useToast: () => ({ push: vi.fn() }) }));

import { CVPreferencesTab } from '../CVPreferencesTab';
import { QUERY_KEYS } from '@/constants/queryKeys';

describe('CVPreferencesTab', () => {
  it('saving refreshes the cached preferences the matches page link-out reads', async () => {
    updateProfileFields.mockResolvedValue({ ok: true });
    const client = new QueryClient();
    client.setQueryData(QUERY_KEYS.PROFILE_FIELDS, { target_job_title: 'Driver' });
    const invalidate = vi.spyOn(client, 'invalidateQueries');
    render(
      <QueryClientProvider client={client}>
        <CVPreferencesTab />
      </QueryClientProvider>
    );
    fireEvent.change(await screen.findByDisplayValue('Driver'), { target: { value: 'Nurse' } });
    fireEvent.click(screen.getByRole('button', { name: 'Save match preferences' }));
    await waitFor(() =>
      expect(invalidate).toHaveBeenCalledWith({ queryKey: QUERY_KEYS.PROFILE_FIELDS })
    );
    expect(updateProfileFields).toHaveBeenCalledWith(
      expect.objectContaining({ target_job_title: 'Nurse' })
    );
    expect(client.getQueryState(QUERY_KEYS.PROFILE_FIELDS)?.isInvalidated).toBe(true);
  });

  it('a failed save leaves the cache alone', async () => {
    updateProfileFields.mockRejectedValue(new Error('nope'));
    const client = new QueryClient();
    const invalidate = vi.spyOn(client, 'invalidateQueries');
    render(
      <QueryClientProvider client={client}>
        <CVPreferencesTab />
      </QueryClientProvider>
    );
    fireEvent.change(await screen.findByDisplayValue('Driver'), { target: { value: 'Nurse' } });
    fireEvent.click(screen.getByRole('button', { name: 'Save match preferences' }));
    await waitFor(() => expect(updateProfileFields).toHaveBeenCalled());
    expect(invalidate).not.toHaveBeenCalled();
  });
});
