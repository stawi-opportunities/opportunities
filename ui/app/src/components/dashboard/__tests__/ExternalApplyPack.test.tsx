import { beforeEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { ExternalApplyPack } from '../ExternalApplyPack';
import * as api from '@/api/applications';

vi.mock('@/api/applications', async (orig) => {
  const actual = await orig<typeof import('@/api/applications')>();
  return {
    ...actual,
    prepareExternalApplyPack: vi.fn(),
  };
});

const prepare = api.prepareExternalApplyPack as ReturnType<typeof vi.fn>;

const groundedPack: api.ExternalApplyPack = {
  opportunity_id: 'opp_1',
  job_title: 'Operations Supervisor',
  employer: 'Acme Logistics',
  target_kind: 'external',
  adapter_key: 'external',
  mode: 'external_deeplink',
  eligible: true,
  apply_url: 'https://careers.acme.test/jobs/1',
  facts: [
    { label: 'Role', value: 'Operations Supervisor', source: 'job_listing' },
    { label: 'Employer', value: 'Acme Logistics', source: 'job_listing' },
    { label: 'Name', value: 'Amina', source: 'profile' },
    { label: 'Education', value: 'Diploma in Logistics', source: 'profile' },
  ],
  checklist: [
    'Prepare: CV/profile pack',
    "Open the employer's official application page and submit the application yourself",
    'After you send it, confirm in your tracker that you submitted the application',
  ],
  required_info: ['Explicit confirmation before leaving Stawi CV'],
  required_documents: ['CV/profile pack'],
  missing: ['Your name is not recorded'],
  warnings: ['Stawi CV does not submit this application.'],
  text: 'Application pack\nRole: Operations Supervisor\nEmployer: Acme Logistics\nName: Amina\n',
  notice:
    "Stawi CV prepared this pack from your stored profile/CV and this job's details. It has not submitted anything; complete and send the application yourself on the employer's site.",
  generated_at: '2026-12-30T12:00:00Z',
};

beforeEach(() => {
  vi.clearAllMocks();
  prepare.mockResolvedValue(groundedPack);
});

describe('ExternalApplyPack', () => {
  it('prepares a grounded pack only on explicit request and shows its facts and checklist', async () => {
    render(<ExternalApplyPack applicationId="app_1" />);
    expect(prepare).not.toHaveBeenCalled();
    expect(screen.queryByTestId('apply-pack-result')).toBeNull();

    fireEvent.click(screen.getByTestId('prepare-apply-pack'));
    await screen.findByTestId('apply-pack-result');
    expect(prepare).toHaveBeenCalledWith('app_1');
    expect(screen.getByTestId('apply-pack-notice')).toHaveTextContent('has not submitted anything');
    expect(screen.getByTestId('apply-pack-facts')).toHaveTextContent('Amina');
    expect(screen.getByTestId('apply-pack-facts')).toHaveTextContent('Diploma in Logistics');
    expect(screen.getByTestId('apply-pack-facts')).toHaveTextContent('Operations Supervisor');
    expect(screen.getByTestId('apply-pack-checklist')).toHaveTextContent(
      'submit the application yourself'
    );
    expect(screen.getByTestId('apply-pack-missing')).toHaveTextContent('Your name is not recorded');
    expect(screen.getByTestId('apply-pack-text')).toHaveValue(groundedPack.text);
    // This is a pack and checklist, not an autonomous submission control.
    expect(screen.queryByRole('button', { name: /submit application/i })).toBeNull();
  });

  it('shows only returned grounded facts and never invents contact details', async () => {
    prepare.mockResolvedValue({
      ...groundedPack,
      facts: [{ label: 'Role', value: 'Clerk', source: 'job_listing' }],
      text: 'Application pack\nRole: Clerk\n',
      missing: ['Your name', 'CV summary or skills'],
    });
    render(<ExternalApplyPack applicationId="app_2" />);
    fireEvent.click(screen.getByTestId('prepare-apply-pack'));
    const facts = await screen.findByTestId('apply-pack-facts');
    expect(facts).toHaveTextContent('Role: Clerk');
    expect(facts).not.toHaveTextContent('Amina');
    expect(screen.getByTestId('apply-pack-text')).not.toHaveValue(expect.stringContaining('@'));
    expect(screen.getByTestId('apply-pack-missing')).toHaveTextContent('Your name');
  });

  it('copies the pack text to the clipboard', async () => {
    const writeText = vi.fn().mockResolvedValue(undefined);
    const original = navigator.clipboard;
    Object.defineProperty(navigator, 'clipboard', { value: { writeText }, configurable: true });
    render(<ExternalApplyPack applicationId="app_3" />);
    fireEvent.click(screen.getByTestId('prepare-apply-pack'));
    await screen.findByTestId('apply-pack-result');
    fireEvent.click(screen.getByTestId('copy-apply-pack'));
    await waitFor(() => expect(writeText).toHaveBeenCalledWith(groundedPack.text));
    Object.defineProperty(navigator, 'clipboard', { value: original, configurable: true });
  });

  it('shows an error instead of a pack when preparation fails', async () => {
    prepare.mockRejectedValue(new Error('boom'));
    render(<ExternalApplyPack applicationId="app_4" />);
    fireEvent.click(screen.getByTestId('prepare-apply-pack'));
    await screen.findByTestId('apply-pack-error');
    expect(screen.queryByTestId('apply-pack-result')).toBeNull();
  });
});
