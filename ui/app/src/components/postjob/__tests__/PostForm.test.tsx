import { describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen } from '@testing-library/react';
import { PostForm } from '../PostForm';
import { emptyForm } from '@/postjob/form';
import type { PostingConfig } from '@/api/posts';

const CONFIG: PostingConfig = {
  enabled: true,
  blocker: '',
  workspaceId: '',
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

  it('sends a filled form with one pick and the chosen run', () => {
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
    fireEvent.click(screen.getByRole('radio', { name: '30 days' }));
    fireEvent.click(screen.getByRole('button', { name: 'Post the job' }));
    expect(onSubmit).toHaveBeenCalledWith(
      expect.objectContaining({
        occupation: 'Cook',
        town: 'Kisumu',
        durationDays: 30,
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

  it('asks for no phone number or contact method (people apply on the site)', () => {
    setup();
    expect(screen.queryByLabelText(/phone/i)).toBeNull();
    expect(screen.queryByRole('radio', { name: /WhatsApp|Call/ })).toBeNull();
    expect(screen.queryByText(/How should people reach you/)).toBeNull();
    expect(document.querySelector('select option[value^="+"]')).toBeNull();
  });

  it('opens the business name only when asked, and shows server errors on fields', () => {
    setup({
      serverErrors: { town: 'Tell people where the job is.' },
      formError: 'Check the fields marked in red.',
    });
    expect(screen.queryByLabelText(/Business name/)).toBeNull();
    fireEvent.click(screen.getByRole('button', { name: 'Posting for a business?' }));
    expect(screen.getByLabelText(/Business name/)).toBeInTheDocument();
    expect(screen.getByText('Tell people where the job is.')).toBeInTheDocument();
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
