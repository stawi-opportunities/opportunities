import { describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen } from '@testing-library/react';
import { PostForm } from '../PostForm';
import { emptyForm } from '@/postjob/form';
import type { PostingConfig } from '@/api/posts';

const CONFIG: PostingConfig = {
  enabled: true,
  blocker: '',
  workspaceId: '',
  durationDays: [7, 14, 30],
  defaultDurationDays: 7,
  postsPerDay: 3,
  openPostsMax: 10,
  descriptionMin: 20,
  descriptionMax: 1000,
  freePostAvailable: true,
  freePostDays: 7,
  prices: [
    {
      productId: 'post_7d',
      days: 7,
      posts: 1,
      usdCents: 500,
      discountPercent: 0,
      amountMinor: 0,
      currency: '',
      display: '',
    },
    {
      productId: 'post_14d',
      days: 14,
      posts: 1,
      usdCents: 800,
      discountPercent: 0,
      amountMinor: 0,
      currency: '',
      display: '',
    },
    {
      productId: 'post_30d',
      days: 30,
      posts: 1,
      usdCents: 1200,
      discountPercent: 0,
      amountMinor: 0,
      currency: '',
      display: '',
    },
  ],
  credits: [],
  currency: 'USD',
  usdCard: false,
  paidAvailable: true,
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
    fireEvent.click(screen.getByRole('radio', { name: /^30 days/ }));
    fireEvent.click(screen.getByRole('button', { name: 'Post the job and pay US$12' }));
    expect(onSubmit).toHaveBeenCalledWith(
      expect.objectContaining({
        occupation: 'Cook',
        town: 'Kisumu',
        durationDays: 30,
      }),
      undefined
    );
    expect(screen.queryByTestId('pay-usd-card')).toBeNull();
  });

  it('shows the local price and offers card in USD instead (Kenya)', () => {
    const kenya: PostingConfig = {
      ...CONFIG,
      currency: 'KES',
      usdCard: true,
      prices: CONFIG.prices.map((p) => ({
        ...p,
        amountMinor: (p.days === 30 ? 1550 : p.days === 14 ? 1050 : 650) * 100,
        currency: 'KES',
        display: `KES ${p.days === 30 ? '1,550' : p.days === 14 ? '1,050' : '650'}`,
      })),
    };
    const onSubmit = setup({ config: kenya, initial: emptyForm(kenya) });
    fireEvent.click(screen.getByRole('radio', { name: /^Cook/ }));
    fireEvent.change(screen.getByLabelText('Town or area'), { target: { value: 'Kisumu' } });
    fireEvent.change(screen.getByLabelText('Describe the job'), {
      target: { value: 'Cook lunch and dinner for a family of five.' },
    });
    fireEvent.click(screen.getByRole('radio', { name: '30 days KES 1,550' }));
    expect(screen.getByTestId('cost-note')).toHaveTextContent('You pay KES 1,550 once');
    expect(
      screen.getByRole('button', { name: 'Post the job and pay KES 1,550' })
    ).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'Pay by card in USD instead (US$12)' }));
    expect(onSubmit).toHaveBeenCalledWith(expect.objectContaining({ durationDays: 30 }), 'USD');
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
    expect(screen.queryByRole('radio', { name: /14 days/ })).toBeNull();
    expect(screen.getByRole('button', { name: 'Save changes' })).toBeInTheDocument();
  });

  it('shows what each length costs: the free post, then prices', () => {
    setup();
    expect(screen.getByRole('radio', { name: '7 days Free' })).toHaveAttribute(
      'aria-checked',
      'true'
    );
    expect(screen.getByRole('radio', { name: '14 days US$8' })).toBeInTheDocument();
    expect(screen.getByRole('radio', { name: '30 days US$12' })).toBeInTheDocument();
    expect(screen.getByTestId('cost-note')).toHaveTextContent(
      'Your first job post is free for 7 days.'
    );
    expect(screen.getByRole('button', { name: 'Post the job' })).toBeInTheDocument();
    fireEvent.click(screen.getByRole('radio', { name: /^14 days/ }));
    expect(screen.getByTestId('cost-note')).toHaveTextContent('You pay US$8 once');
    expect(screen.getByRole('button', { name: 'Post the job and pay US$8' })).toBeInTheDocument();
  });

  it('uses a paid post the poster has, and prices 7 days once the free post is used', () => {
    setup({
      config: { ...CONFIG, freePostAvailable: false, credits: [{ days: 14, count: 2 }] },
    });
    expect(screen.getByRole('radio', { name: '7 days US$5' })).toBeInTheDocument();
    expect(
      screen.getByRole('radio', { name: '14 days Uses 1 of your paid posts' })
    ).toBeInTheDocument();
    fireEvent.click(screen.getByRole('radio', { name: /^14 days/ }));
    expect(screen.getByTestId('cost-note')).toHaveTextContent(
      'You have paid for 2 posts of 14 days'
    );
    expect(screen.getByRole('button', { name: 'Post the job' })).toBeInTheDocument();
  });

  it('says it is going to the payment once saved', () => {
    const onSubmit = setup({ redirecting: true });
    expect(screen.getByRole('button', { name: /Taking you to payment/ })).toBeInTheDocument();
    expect(onSubmit).not.toHaveBeenCalled();
  });
});
