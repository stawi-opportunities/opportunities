import { describe, expect, it, vi, beforeEach } from 'vitest';
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react';

const fetchMeCV = vi.fn();
const fetchProfileFields = vi.fn();
const uploadCV = vi.fn();
vi.mock('@/api/profile', async (importOriginal) => {
  const real = await importOriginal<typeof import('@/api/profile')>();
  return {
    ...real,
    fetchMeCV: () => fetchMeCV(),
    fetchProfileFields: () => fetchProfileFields(),
    updateProfileFields: vi.fn(),
    uploadCV: (f: File) => uploadCV(f),
    waitForCVStructure: vi.fn(),
  };
});
vi.mock('@/api/tools', () => ({ purchaseATSReport: vi.fn() }));
const fetchCVFixes = vi.fn();
vi.mock('@/api/cvFixes', () => ({ fetchCVFixes: () => fetchCVFixes() }));
vi.mock('@/components/preference-chat', () => ({ usePreferenceChatOptional: () => null }));
const toast = vi.fn();
vi.mock('@/hooks/useToast', () => ({ useToast: () => ({ push: toast }) }));
// The candidate profile resolves on its own schedule (a separate query).
let profile: { data?: { current_title?: string } } = { data: undefined };
vi.mock('@/hooks/useCandidateProfile', () => ({ useCandidateProfile: () => profile }));

import { CVDetailsTab } from '../CVDetailsTab';

const cvFile = () => new File(['%PDF-1.4'], 'cv.pdf', { type: 'application/pdf' });
const fileInput = () => document.querySelector<HTMLInputElement>('#cv-upload input[type=file]');

describe('CVDetailsTab', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    profile = { data: undefined };
    fetchMeCV.mockResolvedValue({ ok: true, present: true, cv_length: 1200 });
    fetchProfileFields.mockResolvedValue({ name: 'Amina' });
    fetchCVFixes.mockResolvedValue({
      present: true,
      paid: false,
      cv_version: 1,
      total: 2,
      locked_count: 1,
      fixes: [{ id: 'add-summary', title: 'Add a 2-line summary' }],
    });
  });

  it('shows the CV fixes only to a seeker with a CV', async () => {
    render(<CVDetailsTab />);
    expect(await screen.findByTestId('cv-fixes')).toBeTruthy();
  });

  it('a seeker without a CV sees no CV fixes at all', async () => {
    fetchMeCV.mockResolvedValue({ ok: true, present: false });
    fetchProfileFields.mockResolvedValue({});
    render(<CVDetailsTab />);
    await waitFor(() => expect(fileInput()).not.toBeNull());
    expect(screen.queryByTestId('cv-fixes')).toBeNull();
    expect(fetchCVFixes).not.toHaveBeenCalled();
  });

  // e2e flake (app-cv "upload answered 503 reads plainly"): the profile query
  // resolved after the CV loaded, the tab re-fetched and showed "Loading CV…"
  // again, and the file picked in between went to an unmounted input.
  it('the profile arriving later neither reloads the CV nor unmounts the upload input', async () => {
    const view = render(<CVDetailsTab />);
    await waitFor(() => expect(fileInput()).not.toBeNull());
    const input = fileInput();

    profile = { data: { current_title: 'Registered nurse' } };
    view.rerender(<CVDetailsTab />);

    expect(screen.queryByText('Loading CV…')).toBeNull();
    expect(fileInput()).toBe(input);
    expect(fetchMeCV).toHaveBeenCalledTimes(1);
    expect(fetchProfileFields).toHaveBeenCalledTimes(1);
    // The late title still fills an empty headline.
    expect(await screen.findByDisplayValue('Registered nurse')).toBeTruthy();
  });

  it('a late profile title never overwrites a headline the person typed', async () => {
    const view = render(<CVDetailsTab />);
    const headline = await screen.findByLabelText('Headline');
    fireEvent.change(headline, { target: { value: 'Head cook' } });
    profile = { data: { current_title: 'Registered nurse' } };
    view.rerender(<CVDetailsTab />);
    expect((headline as HTMLInputElement).value).toBe('Head cook');
    expect(screen.queryByDisplayValue('Registered nurse')).toBeNull();
  });

  it('a file picked as soon as the tab shows is uploaded, and a 503 reads plainly', async () => {
    uploadCV.mockRejectedValue(
      new Error('API 503: {"title":"enqueue_failed","code":"enqueue_failed"}')
    );
    const view = render(<CVDetailsTab />);
    await waitFor(() => expect(fileInput()).not.toBeNull());
    await act(async () => {
      fireEvent.change(fileInput()!, { target: { files: [cvFile()] } });
      profile = { data: { current_title: 'Registered nurse' } };
      view.rerender(<CVDetailsTab />);
    });
    await waitFor(() => expect(uploadCV).toHaveBeenCalledTimes(1));
    await waitFor(() =>
      expect(toast).toHaveBeenCalledWith(expect.stringMatching(/could not start reading/), 'error')
    );
  });
});
