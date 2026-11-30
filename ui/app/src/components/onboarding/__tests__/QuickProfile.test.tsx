import { describe, expect, it, vi, beforeEach } from 'vitest';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { QuickProfile } from '../QuickProfile';
import * as profile from '@/api/profile';

// The upload endpoint is a network boundary; its responses are stubbed.
vi.mock('@/api/profile', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/api/profile')>()),
  uploadCV: vi.fn(),
}));
const upload = profile.uploadCV as ReturnType<typeof vi.fn>;

beforeEach(() => vi.clearAllMocks());

function setup(initial = {}) {
  const onContinue = vi.fn();
  render(<QuickProfile initial={initial} cvOnFile={false} onContinue={onContinue} />);
  return { onContinue };
}

const fileInput = () => document.querySelector<HTMLInputElement>('input[type=file]')!;
const pick = (f: File) => fireEvent.change(fileInput(), { target: { files: [f] } });

describe('QuickProfile', () => {
  it('requires a role and a country, says why, and focuses the first gap', () => {
    const { onContinue } = setup();
    fireEvent.click(screen.getByTestId('profile-continue'));
    expect(onContinue).not.toHaveBeenCalled();
    expect(screen.getByText(/Tell us the job you want/)).toBeInTheDocument();
    expect(screen.getByText('Choose where you want to work.')).toBeInTheDocument();
    expect(screen.getByLabelText('What job do you want?')).toHaveFocus();
    expect(screen.getByLabelText('What job do you want?')).toHaveAttribute('aria-invalid', 'true');
  });

  it('continues with the answers mapped to profile fields', () => {
    const { onContinue } = setup({ job_types: ['Full-time'] });
    fireEvent.change(screen.getByLabelText('What job do you want?'), {
      target: { value: '  Nurse ' },
    });
    fireEvent.change(screen.getByLabelText('Where?'), { target: { value: 'UG' } });
    fireEvent.change(screen.getByLabelText(/Experience/), { target: { value: 'mid' } });
    fireEvent.click(screen.getByTestId('profile-continue'));
    expect(onContinue).toHaveBeenCalledWith(
      expect.objectContaining({
        target_job_title: 'Nurse',
        preferred_countries: ['UG'],
        country: 'UG',
        experience_level: 'mid',
        job_types: ['Full-time'],
      }),
      false
    );
  });

  it('"Anywhere (remote)" sends a remote region, not a country', () => {
    const { onContinue } = setup();
    fireEvent.change(screen.getByLabelText('What job do you want?'), {
      target: { value: 'Designer' },
    });
    fireEvent.change(screen.getByLabelText('Where?'), { target: { value: 'REMOTE' } });
    fireEvent.click(screen.getByTestId('profile-continue'));
    expect(onContinue.mock.calls[0]![0]).toMatchObject({
      preferred_countries: [],
      preferred_regions: ['remote'],
    });
  });

  it('a returning remote-only user stays remote, not their home country', () => {
    const { onContinue } = setup({
      target_job_title: 'Designer',
      country: 'KE',
      preferred_countries: [],
      preferred_regions: ['remote'],
    });
    expect(screen.getByLabelText('Where?')).toHaveValue('REMOTE');
    fireEvent.click(screen.getByTestId('profile-continue'));
    expect(onContinue.mock.calls[0]![0]).toMatchObject({
      country: 'KE',
      preferred_countries: [],
      preferred_regions: ['remote'],
    });
  });

  it('choosing a country drops the remote region but keeps others', () => {
    const { onContinue } = setup({
      target_job_title: 'Designer',
      country: 'KE',
      preferred_countries: [],
      preferred_regions: ['east_africa', 'remote'],
    });
    fireEvent.change(screen.getByLabelText('Where?'), { target: { value: 'UG' } });
    fireEvent.click(screen.getByTestId('profile-continue'));
    expect(onContinue.mock.calls[0]![0]).toMatchObject({
      country: 'UG',
      preferred_countries: ['UG'],
      preferred_regions: ['east_africa'],
    });
  });

  it('a saved country wins over the remote region', () => {
    setup({ country: 'KE', preferred_countries: ['TZ'], preferred_regions: ['remote'] });
    expect(screen.getByLabelText('Where?')).toHaveValue('TZ');
  });

  it('uploads a CV straight away and reports success', async () => {
    let resolve!: () => void;
    upload.mockReturnValue(new Promise<void>((r) => (resolve = r)));
    const { onContinue } = setup();
    pick(new File(['cv'], 'cv.pdf', { type: 'application/pdf' }));
    expect(await screen.findByText(/Reading cv.pdf/)).toBeInTheDocument();
    expect(screen.getByTestId('profile-continue')).toBeDisabled();
    resolve();
    expect(await screen.findByText(/cv.pdf added/)).toBeInTheDocument();
    fireEvent.change(screen.getByLabelText('What job do you want?'), {
      target: { value: 'Nurse' },
    });
    fireEvent.change(screen.getByLabelText('Where?'), { target: { value: 'KE' } });
    fireEvent.click(screen.getByTestId('profile-continue'));
    expect(onContinue).toHaveBeenCalledWith(expect.anything(), true);
  });

  it('shows an upload failure with the cause and lets the user try again', async () => {
    upload.mockRejectedValueOnce(new Error('API 413: {"code":"document_too_large"}'));
    setup();
    pick(new File(['cv'], 'big.pdf'));
    expect(await screen.findByRole('alert')).toHaveTextContent(
      'big.pdf: That file is too large or too complex to read.'
    );
    upload.mockResolvedValueOnce({});
    pick(new File(['cv'], 'small.pdf'));
    await waitFor(() => expect(screen.getByText(/small.pdf added/)).toBeInTheDocument());
  });

  it('rejects unsupported files before uploading', async () => {
    setup();
    pick(new File(['x'], 'photo.png'));
    expect(await screen.findByRole('alert')).toHaveTextContent(/Use a PDF, Word/);
    expect(upload).not.toHaveBeenCalled();
  });
});
