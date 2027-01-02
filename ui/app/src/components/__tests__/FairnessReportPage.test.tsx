import { beforeEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import * as api from '@/api/fairness';
import type { FairnessReport } from '@/api/fairness';
import FairnessReportPage from '@/components/FairnessReportPage';

vi.mock('@/api/fairness', () => ({
  fetchPublicFairnessReport: vi.fn(),
}));

function baseReport(): FairnessReport {
  return {
    generated_at: '2027-01-02T12:00:00Z',
    status: 'insufficient_data',
    summary:
      'Insufficient data / no gaps measurable yet: no proxy-group cells meet the k>=5 suppression threshold.',
    methodology: {
      version: 'fairness-v1',
      thresholds: {
        min_group_size: 5,
        gap_threshold_percentage_points: 5,
        shortlist_floor: 0.7,
      },
      reference_rule: 'Largest publishable group is the reference.',
      suppression_rule: 'Groups below 5 are withheld.',
      outcome_evidence_rule: 'ATS-reported or corroborated only for the headline.',
      exposure_rule: 'Comparable listing exposure shares.',
      mitigation_rule: 'Candidates require human review and are never auto-applied.',
      definitions: [
        { name: 'match_rate', description: 'Share of seekers with a visible match.' },
        {
          name: 'verified_interview_rate',
          description: 'Share of applications with a verified interview.',
        },
      ],
      proxy_attributes: [
        {
          name: 'school_tier',
          source: 'not stored',
          derivation: 'unknown only',
          available: false,
          missing_data_note: 'School tier is unavailable.',
        },
      ],
    },
    window: { days: 90, since: '2026-10-04T00:00:00Z', until: '2027-01-02T00:00:00Z' },
    coverage: [
      {
        attribute: 'school_tier',
        status: 'unknown_only',
        note: 'No school-tier field exists; 0% tier coverage.',
        buckets: [{ value: 'unknown', seekers: 12 }],
      },
    ],
    dimensions: [],
    gaps: [],
    exposure: { definition: 'Visible match exposures.', suppressed: false, cells: [] },
    mitigations: [],
    limitations: ['School tier is not stored and is never inferred.'],
  };
}

function renderPage() {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  return render(
    <QueryClientProvider client={client}>
      <FairnessReportPage />
    </QueryClientProvider>
  );
}

beforeEach(() => {
  vi.mocked(api.fetchPublicFairnessReport).mockReset();
});

describe('FairnessReportPage', () => {
  it('truthfully shows insufficient data and missing methodology when no cell is measurable', async () => {
    vi.mocked(api.fetchPublicFairnessReport).mockResolvedValue(baseReport());
    renderPage();

    expect(
      await screen.findByText('Insufficient data / no gaps measurable yet')
    ).toBeInTheDocument();
    expect(
      screen.getByText(/no proxy-group cells meet the k>=5 suppression threshold/i)
    ).toBeInTheDocument();
    expect(
      screen.getByText(/School tier is not stored and is never inferred/i)
    ).toBeInTheDocument();
    expect(screen.getByText(/No comparable published groups are available/i)).toBeInTheDocument();
    expect(screen.getByText(/No mitigation candidates are triggered/i)).toBeInTheDocument();
  });

  it('renders measured aggregate cells, gaps, exposure and mitigation candidates', async () => {
    const report = baseReport();
    report.status = 'measured';
    report.summary =
      'Measured aggregate fairness metrics; 1 mitigation candidate requires human review.';
    report.dimensions = [
      {
        dimension: 'graduation_year_band',
        suppressed: true,
        cells: [
          {
            occupation: 'teacher',
            group: '2015-2019',
            seekers: 10,
            match: { numerator: 7, denominator: 10, rate: 0.7 },
            verified_interview: { numerator: 6, denominator: 10, rate: 0.6 },
            email_only_interview: { numerator: 0, denominator: 10, rate: 0 },
          },
        ],
      },
    ];
    report.gaps = [
      {
        dimension: 'graduation_year_band',
        metric: 'verified_interview_rate',
        occupation: 'teacher',
        group: '2015-2019',
        reference_group: '2020-2024',
        cell_rate: 0.6,
        reference_rate: 0.41,
        gap_pp: 19,
        exceeds_threshold: true,
      },
    ];
    report.exposure = {
      definition: 'Visible match exposures.',
      suppressed: false,
      cells: [
        {
          occupation: 'teacher',
          seniority: 'senior',
          location: 'KE',
          exposures: 20,
          distinct_seekers: 10,
          listings: 2,
          max_listing_share: 0.5,
          min_listing_share: 0.5,
          exposure_gap_pp: 0,
          exceeds_threshold: false,
        },
      ],
    };
    report.mitigations = [
      {
        id: 'verified_interview_gap_review|graduation_year_band|teacher|2015-2019|verified_interview_rate',
        kind: 'verified_interview_gap_review',
        status: 'candidate_review',
        metric: 'verified_interview_rate',
        dimension: 'graduation_year_band',
        group: '2015-2019',
        occupation: 'teacher',
        reference_group: '2020-2024',
        gap_pp: 19,
        threshold_pp: 5,
        applied: false,
        requires_human_review: true,
        action:
          'Review application funnel and evidence coverage; no outcome was changed automatically.',
      },
    ];
    vi.mocked(api.fetchPublicFairnessReport).mockResolvedValue(report);
    renderPage();

    expect(await screen.findByText(/70% \(7\/10\)/)).toBeInTheDocument();
    expect(screen.getByText(/60% \(6\/10\)/)).toBeInTheDocument();
    expect(screen.getByText('+19.00 pp')).toBeInTheDocument();
    expect(screen.getByText(/0.00 pp/)).toBeInTheDocument();
    expect(screen.getByText(/verified interview gap review — \+19.00 pp/i)).toBeInTheDocument();
    expect(screen.getByText(/applied: no; human review required: yes/i)).toBeInTheDocument();
    expect(
      screen.getByText(/At least one cell was withheld under the k>=5 suppression rule/i)
    ).toBeInTheDocument();
  });

  it('shows a retryable error when the public API fails', async () => {
    vi.mocked(api.fetchPublicFairnessReport)
      .mockRejectedValueOnce(new Error('HTTP 502'))
      .mockResolvedValueOnce(baseReport());
    renderPage();

    expect(await screen.findByRole('alert')).toHaveTextContent(
      /could not load the fairness report/i
    );
    fireEvent.click(screen.getByRole('button', { name: 'Try again' }));
    expect(
      await screen.findByText('Insufficient data / no gaps measurable yet')
    ).toBeInTheDocument();
  });
});
