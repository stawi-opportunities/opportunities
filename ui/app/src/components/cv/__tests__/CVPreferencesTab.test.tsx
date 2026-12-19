import { beforeEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';

const updateProfileFields = vi.fn();
let saved: Record<string, unknown> = { target_job_title: 'Driver', preferred_countries: ['KE'] };
vi.mock('@/api/profile', () => ({
  fetchProfileFields: () => Promise.resolve(saved),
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
  beforeEach(() => {
    saved = { target_job_title: 'Driver', preferred_countries: ['KE'] };
  });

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

  it('informal work: plain questions that fit the work, no office fields until asked', async () => {
    saved = {
      target_job_title: 'Driver',
      preferred_countries: ['KE'],
      work_details: { years: '3to5' },
    };
    updateProfileFields.mockResolvedValue({ ok: true });
    render(
      <QueryClientProvider client={new QueryClient()}>
        <CVPreferencesTab />
      </QueryClientProvider>
    );
    await screen.findByTestId('work-preferences');
    expect(screen.queryByText(/salary|time ?zones|sponsorship|authorized to work/i)).toBeNull();
    expect(screen.getByLabelText('How long have you done this work?')).toHaveValue('3to5');
    fireEvent.change(screen.getByLabelText('Do you have a driving licence?'), {
      target: { value: 'yes' },
    });
    fireEvent.click(screen.getByRole('button', { name: 'Save match preferences' }));
    await waitFor(() =>
      expect(updateProfileFields).toHaveBeenLastCalledWith(
        expect.objectContaining({ work_details: { years: '3to5', driving_licence: 'yes' } })
      )
    );
    fireEvent.click(screen.getByRole('button', { name: 'Show more options' }));
    expect(await screen.findByText('Salary min')).toBeInTheDocument();
  });

  it('office work keeps the full form', async () => {
    saved = { target_job_title: 'Accountant' };
    render(
      <QueryClientProvider client={new QueryClient()}>
        <CVPreferencesTab />
      </QueryClientProvider>
    );
    expect(await screen.findByText('Salary min')).toBeInTheDocument();
    expect(screen.queryByTestId('work-preferences')).toBeNull();
  });

  it('informal: lists can be typed freely, and "Not answered" clears an answer', async () => {
    saved = {
      target_job_title: 'Driver',
      preferred_countries: ['KE'],
      work_details: { years: '3to5' },
    };
    updateProfileFields.mockResolvedValue({ ok: true });
    render(
      <QueryClientProvider client={new QueryClient()}>
        <CVPreferencesTab />
      </QueryClientProvider>
    );
    await screen.findByTestId('work-preferences');
    const countries = screen.getByLabelText('Countries (two-letter codes)');
    fireEvent.change(countries, { target: { value: 'KE,' } });
    expect(countries).toHaveValue('KE,');
    fireEvent.change(countries, { target: { value: 'KE, ug' } });
    fireEvent.change(screen.getByLabelText('How long have you done this work?'), {
      target: { value: '' },
    });
    fireEvent.click(screen.getByRole('button', { name: 'Save match preferences' }));
    await waitFor(() => expect(updateProfileFields).toHaveBeenCalled());
    const body = updateProfileFields.mock.calls.at(-1)![0];
    expect(body.preferred_countries).toEqual(['KE', 'UG']);
    expect(body.work_details).toEqual({ years: '' });
    expect(body.years_experience).toBeUndefined();
  });
});
