import type { ReactElement } from 'react';
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { render, screen } from '@testing-library/react';
import { JobRow } from '../JobRow';
import type { SearchResult } from '@/types/search';
import { I18nProvider } from '@/i18n/I18nProvider';

function wrap(ui: ReactElement) {
  return render(<I18nProvider>{ui}</I18nProvider>);
}

const base: SearchResult = {
  id: '1',
  slug: 'senior-engineer-acme',
  title: 'Senior Engineer',
  apply_url: 'https://example.com/apply',
  company: 'Acme',
  location_text: 'Nairobi',
  country: 'KE',
  remote_type: 'remote',
  category: 'engineering',
  kind: 'job',
  salary_min: 0,
  salary_max: 0,
  currency: 'USD',
  posted_at: '2026-01-01T00:00:00Z',
  deadline: '2026-12-01T00:00:00Z',
  quality_score: 0.9,
  snippet: '',
  is_featured: false,
};

describe('JobRow', () => {
  beforeEach(() => {
    vi.useFakeTimers();
    vi.setSystemTime(new Date('2026-11-20T12:00:00Z'));
  });
  afterEach(() => {
    vi.useRealTimers();
  });

  it('shows the days left to a real deadline, not the posting date', () => {
    wrap(<JobRow result={base} />);
    expect(screen.getByText('11 days left')).toBeInTheDocument();
    expect(screen.queryByText(/posted/i)).not.toBeInTheDocument();
    expect(document.querySelector('time[data-date-source="deadline"]')).toHaveAttribute(
      'datetime',
      base.deadline!
    );
  });

  it('marks a past deadline as closed', () => {
    wrap(<JobRow result={{ ...base, deadline: '2026-11-01T00:00:00Z' }} />);
    expect(screen.getByText('Closed')).toBeInTheDocument();
  });

  it('falls back to the posting age when the source gave no deadline', () => {
    wrap(<JobRow result={{ ...base, deadline: null, posted_at: '2026-11-17T08:00:00Z' }} />);
    expect(screen.getByText('Posted 3 days ago')).toBeInTheDocument();
    expect(document.querySelector('time[data-date-source="posted"]')).toBeTruthy();
  });

  it('links a job row to /jobs/<slug>/, named by its visible text, title first', () => {
    wrap(
      <ul>
        <JobRow result={base} />
      </ul>
    );
    const link = screen.getByRole('link');
    expect(link).toHaveAttribute('href', '/jobs/senior-engineer-acme/');
    // label-content-name-mismatch: no aria-label(ledby) narrowing the name
    // to part of what the row shows.
    expect(link).not.toHaveAttribute('aria-label');
    expect(link).not.toHaveAttribute('aria-labelledby');
    expect(link).toHaveAccessibleName(/^Senior Engineer/);
    expect(link).toHaveAccessibleName(/Nairobi, Kenya/);
    expect(link).toHaveAccessibleName(/Acme/);
  });

  it('shows a readable place, salary and remote label', () => {
    wrap(
      <JobRow
        result={{
          ...base,
          location_text: 'Nairobi, Nairobi, KE',
          salary_min: 1000,
          salary_max: 2000,
        }}
      />
    );
    expect(screen.getByText(/Nairobi, Kenya/)).toBeInTheDocument();
    expect(screen.getByText('USD 1,000–2,000')).toBeInTheDocument();
    expect(screen.getByText(/Remote/)).toBeInTheDocument();
  });

  it('calms a shouting title', () => {
    wrap(<JobRow result={{ ...base, title: 'SENIOR ACCOUNTANT' }} />);
    expect(screen.getByTestId('job-row-title')).toHaveTextContent('Senior Accountant');
  });

  it.each([
    ['scholarship', '/scholarships/senior-engineer-acme/'],
    ['tender', '/tenders/senior-engineer-acme/'],
    ['deal', '/deals/senior-engineer-acme/'],
    ['funding', '/funding/senior-engineer-acme/'],
  ] as const)('links a %s row to its own section', (kind, href) => {
    wrap(
      <ul>
        <JobRow result={{ ...base, kind }} showKind />
      </ul>
    );
    expect(screen.getByRole('link')).toHaveAttribute('href', href);
  });
});
