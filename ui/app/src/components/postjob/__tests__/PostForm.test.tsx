import { describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen } from '@testing-library/react';
import { PostForm } from '../PostForm';
import { emptyForm } from '@/postjob/form';
import type { PostingConfig } from '@/api/posts';

const CONFIG: PostingConfig = {
  enabled: true,
  blocker: '',
  verifiedPhones: ['+254712345678', '+254700111222'],
  durationDays: [14, 21, 30],
  defaultDurationDays: 21,
  postsPerDay: 3,
  openPostsMax: 10,
  descriptionMin: 20,
  descriptionMax: 1000,
};

function setup(over: Partial<Parameters<typeof PostForm>[0]> = {}) {
  const onSubmit = vi.fn();
  render(
    <PostForm
      config={CONFIG}
      initial={emptyForm(CONFIG)}
      mode="create"
      busy={false}
      onSubmit={onSubmit}
      {...over}
    />
  );
  return onSubmit;
}

describe('PostForm', () => {
  it('shows what is missing and focuses the first problem', () => {
    const onSubmit = setup();
    fireEvent.click(screen.getByRole('button', { name: 'Post the job' }));
    expect(onSubmit).not.toHaveBeenCalled();
    expect(screen.getByText('Pick the job or type it under "Another job".')).toBeInTheDocument();
    expect(screen.getByText('Tell people where the job is.')).toBeInTheDocument();
    expect(document.activeElement).toBe(screen.getByLabelText('Another job'));
  });

  it('sends a filled form with one pick, the chosen run and contact way', () => {
    const onSubmit = setup();
    fireEvent.click(screen.getByRole('radio', { name: /House help/ }));
    expect(screen.getByRole('radio', { name: /House help/ })).toHaveAttribute(
      'aria-checked',
      'true'
    );
    // Single choice: another tap moves the pick.
    fireEvent.click(screen.getByRole('radio', { name: /^Cook/ }));
    expect(screen.getByRole('radio', { name: /House help/ })).toHaveAttribute(
      'aria-checked',
      'false'
    );
    fireEvent.change(screen.getByLabelText('Town or area'), { target: { value: 'Kisumu' } });
    fireEvent.change(screen.getByLabelText('Describe the job'), {
      target: { value: 'Cook lunch and dinner for a family of five.' },
    });
    fireEvent.click(screen.getByRole('radio', { name: 'WhatsApp' }));
    fireEvent.click(screen.getByRole('radio', { name: '30 days' }));
    fireEvent.change(screen.getByLabelText('Your phone number'), {
      target: { value: '+254700111222' },
    });
    fireEvent.click(screen.getByRole('button', { name: 'Post the job' }));
    expect(onSubmit).toHaveBeenCalledWith(
      expect.objectContaining({
        occupation: 'Cook',
        town: 'Kisumu',
        contactMethod: 'whatsapp',
        durationDays: 30,
        contactPhone: '+254700111222',
      })
    );
  });

  it('counts the description and warns about a number in it without blocking', () => {
    const onSubmit = setup();
    fireEvent.click(screen.getByRole('radio', { name: /House help/ }));
    fireEvent.change(screen.getByLabelText('Town or area'), { target: { value: 'Nairobi' } });
    fireEvent.change(screen.getByLabelText('Describe the job'), {
      target: { value: 'Need help at home. Call 0712 345 678.' },
    });
    expect(screen.getByText(/of 1000/)).toHaveTextContent('37 of 1000');
    expect(screen.getByRole('status')).toHaveTextContent(/Remove phone numbers/);
    fireEvent.click(screen.getByRole('button', { name: 'Post the job' }));
    expect(onSubmit).toHaveBeenCalled();
  });

  it('keeps the verified phone numbers out of analytics (ph-no-capture on the picker)', () => {
    setup();
    const picker = screen.getByLabelText('Your phone number');
    expect(picker).toHaveClass('ph-no-capture');
    expect(picker.tagName).toBe('SELECT');
    // The numbers appear only as the picker's option labels.
    for (const o of Array.from(document.querySelectorAll('option'))) {
      if (/\d{3} \d{3}/.test(o.textContent ?? ''))
        expect(o.closest('.ph-no-capture')).not.toBeNull();
    }
  });

  it('opens the business name only when asked, and shows server errors on fields', () => {
    setup({
      serverErrors: { contactPhone: 'Use the phone number you signed in with.' },
      formError: 'Check the fields marked in red.',
    });
    expect(screen.queryByLabelText(/Business name/)).toBeNull();
    fireEvent.click(screen.getByRole('button', { name: 'Posting for a business?' }));
    expect(screen.getByLabelText(/Business name/)).toBeInTheDocument();
    expect(screen.getByText('Use the phone number you signed in with.')).toBeInTheDocument();
    expect(screen.getByTestId('post-form-error')).toHaveTextContent('Check the fields');
  });

  it('asks for a date only when "On a date" is chosen; edit mode has no run length', () => {
    setup({ mode: 'edit' });
    expect(screen.queryByLabelText('Start date')).toBeNull();
    fireEvent.click(screen.getByRole('radio', { name: 'On a date' }));
    expect(screen.getByLabelText('Start date')).toHaveAttribute('type', 'date');
    expect(screen.queryByRole('radio', { name: '21 days' })).toBeNull();
    expect(screen.getByRole('button', { name: 'Save changes' })).toBeInTheDocument();
  });
});
