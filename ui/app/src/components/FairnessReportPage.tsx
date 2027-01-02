import { useQuery } from '@tanstack/react-query';
import {
  fetchPublicFairnessReport,
  type FairnessCoverage,
  type FairnessDimensionReport,
  type FairnessRateValue,
  type FairnessReport,
} from '@/api/fairness';

function percent(rate: FairnessRateValue): string {
  if (rate.denominator <= 0) return 'no eligible base';
  const pct = Math.round(rate.rate * 1000) / 10;
  return `${pct}% (${rate.numerator}/${rate.denominator})`;
}

function pp(value: number): string {
  return `${value > 0 ? '+' : ''}${value.toFixed(2)} pp`;
}

function DimensionTable({ dim }: { dim: FairnessDimensionReport }) {
  return (
    <section className="mt-6" aria-labelledby={`fairness-${dim.dimension}`}>
      <h3 id={`fairness-${dim.dimension}`} className="text-xl">
        {dim.dimension.replaceAll('_', ' ')}
      </h3>
      {dim.suppressed && (
        <p className="mt-1 text-sm text-secondary">
          At least one cell was withheld under the k&gt;=5 suppression rule; no totals or
          suppressed-cell counts are published.
        </p>
      )}
      {dim.cells.length === 0 ? (
        <p className="mt-2 text-secondary">No cell in this dimension meets the suppression rule.</p>
      ) : (
        <div className="mt-3 overflow-x-auto">
          <table className="w-full text-left text-sm">
            <thead>
              <tr className="border-b border-muted">
                <th className="py-2 pr-4">Occupation</th>
                <th className="py-2 pr-4">Group</th>
                <th className="py-2 pr-4">Seekers</th>
                <th className="py-2 pr-4">Match rate</th>
                <th className="py-2 pr-4">Verified interview rate</th>
                <th className="py-2">Email-only interviews</th>
              </tr>
            </thead>
            <tbody>
              {dim.cells.map((cell) => (
                <tr
                  key={`${dim.dimension}-${cell.occupation ?? ''}-${cell.group}`}
                  className="border-b border-muted/50"
                >
                  <td className="py-2 pr-4">{cell.occupation || '—'}</td>
                  <td className="py-2 pr-4">{cell.group}</td>
                  <td className="py-2 pr-4">{cell.seekers}</td>
                  <td className="py-2 pr-4">{percent(cell.match)}</td>
                  <td className="py-2 pr-4">{percent(cell.verified_interview)}</td>
                  <td className="py-2">{percent(cell.email_only_interview)}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </section>
  );
}

function CoverageList({ coverage }: { coverage: FairnessCoverage[] }) {
  return (
    <ul className="mt-3 space-y-2 text-sm text-secondary">
      {coverage.map((entry) => (
        <li key={entry.attribute}>
          <span className="font-medium text-main">{entry.attribute.replaceAll('_', ' ')}:</span>{' '}
          {entry.status}
          {entry.buckets &&
            entry.buckets.length > 0 &&
            ` — ${entry.buckets.map((b) => `${b.value} (${b.seekers})`).join(', ')}`}
          {entry.note ? ` — ${entry.note}` : ''}
        </li>
      ))}
    </ul>
  );
}

function ReportBody({ report }: { report: FairnessReport }) {
  const insufficient = report.status !== 'measured';
  return (
    <div className="mt-6">
      {insufficient && (
        <div role="status" className="callout mt-2">
          <p className="font-semibold">Insufficient data / no gaps measurable yet</p>
          <p className="mt-1 text-sm">{report.summary}</p>
        </div>
      )}
      {!insufficient && (
        <p role="status" className="mt-2 text-main">
          {report.summary}
        </p>
      )}
      <p className="mt-3 text-sm text-secondary">
        Window: {report.window.days} days ({report.window.since.slice(0, 10)} to{' '}
        {report.window.until.slice(0, 10)}). Methodology {report.methodology.version}. Groups
        smaller than {report.methodology.thresholds.min_group_size} and positive counts below that
        threshold are suppressed; no figures are invented or filled in.
      </p>

      <section className="mt-8" aria-labelledby="fairness-coverage">
        <h2 id="fairness-coverage" className="text-2xl">
          Data coverage and missing attributes
        </h2>
        <CoverageList coverage={report.coverage} />
      </section>

      <section className="mt-8" aria-labelledby="fairness-proxy">
        <h2 id="fairness-proxy" className="text-2xl">
          Match and verified interview rates
        </h2>
        {report.dimensions.map((dim) => (
          <DimensionTable key={dim.dimension} dim={dim} />
        ))}
      </section>

      <section className="mt-8" aria-labelledby="fairness-gaps">
        <h2 id="fairness-gaps" className="text-2xl">
          Gaps over {report.methodology.thresholds.gap_threshold_percentage_points} percentage
          points
        </h2>
        {report.gaps.length === 0 ? (
          <p className="mt-2 text-secondary">
            No comparable published groups are available to compute a gap.
          </p>
        ) : (
          <div className="mt-3 overflow-x-auto">
            <table className="w-full text-left text-sm">
              <thead>
                <tr className="border-b border-muted">
                  <th className="py-2 pr-4">Dimension</th>
                  <th className="py-2 pr-4">Scope</th>
                  <th className="py-2 pr-4">Group</th>
                  <th className="py-2 pr-4">Metric</th>
                  <th className="py-2 pr-4">Reference</th>
                  <th className="py-2 pr-4">Gap</th>
                  <th className="py-2">Flagged</th>
                </tr>
              </thead>
              <tbody>
                {report.gaps.map((g) => (
                  <tr
                    key={`${g.dimension}-${g.occupation ?? ''}-${g.group}-${g.metric}`}
                    className="border-b border-muted/50"
                  >
                    <td className="py-2 pr-4">{g.dimension.replaceAll('_', ' ')}</td>
                    <td className="py-2 pr-4">{g.occupation || 'all'}</td>
                    <td className="py-2 pr-4">{g.group}</td>
                    <td className="py-2 pr-4">{g.metric.replaceAll('_', ' ')}</td>
                    <td className="py-2 pr-4">{g.reference_group}</td>
                    <td className="py-2 pr-4">{pp(g.gap_pp)}</td>
                    <td className="py-2">{g.exceeds_threshold ? 'Yes' : 'No'}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </section>

      <section className="mt-8" aria-labelledby="fairness-exposure">
        <h2 id="fairness-exposure" className="text-2xl">
          Exposure across comparable listings
        </h2>
        <p className="mt-1 text-sm text-secondary">{report.exposure.definition}</p>
        {report.exposure.cells.length === 0 ? (
          <p className="mt-2 text-secondary">
            No comparable listing cell meets the suppression rule.
          </p>
        ) : (
          <div className="mt-3 overflow-x-auto">
            <table className="w-full text-left text-sm">
              <thead>
                <tr className="border-b border-muted">
                  <th className="py-2 pr-4">Occupation</th>
                  <th className="py-2 pr-4">Seniority</th>
                  <th className="py-2 pr-4">Location</th>
                  <th className="py-2 pr-4">Exposures</th>
                  <th className="py-2 pr-4">Seekers</th>
                  <th className="py-2 pr-4">Listings</th>
                  <th className="py-2">Exposure gap</th>
                </tr>
              </thead>
              <tbody>
                {report.exposure.cells.map((cell) => (
                  <tr
                    key={`${cell.occupation}-${cell.seniority}-${cell.location}`}
                    className="border-b border-muted/50"
                  >
                    <td className="py-2 pr-4">{cell.occupation}</td>
                    <td className="py-2 pr-4">{cell.seniority}</td>
                    <td className="py-2 pr-4">{cell.location}</td>
                    <td className="py-2 pr-4">{cell.exposures}</td>
                    <td className="py-2 pr-4">{cell.distinct_seekers}</td>
                    <td className="py-2 pr-4">{cell.listings}</td>
                    <td className="py-2">
                      {cell.exposure_gap_pp.toFixed(2)} pp
                      {cell.exceeds_threshold ? ' (flagged)' : ''}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </section>

      <section className="mt-8" aria-labelledby="fairness-mitigations">
        <h2 id="fairness-mitigations" className="text-2xl">
          Mitigation candidates
        </h2>
        <p className="mt-1 text-sm text-secondary">{report.methodology.mitigation_rule}</p>
        {report.mitigations.length === 0 ? (
          <p className="mt-2 text-secondary">No mitigation candidates are triggered.</p>
        ) : (
          <ul className="mt-3 space-y-3">
            {report.mitigations.map((m) => (
              <li key={m.id} className="rounded-xl border border-muted bg-surface px-4 py-3">
                <p className="text-sm font-medium text-main">
                  {m.kind.replaceAll('_', ' ')} — {pp(m.gap_pp)}
                </p>
                <p className="mt-1 text-sm text-secondary">{m.action}</p>
                <p className="mt-1 text-xs text-secondary">
                  Status: {m.status}; applied: {m.applied ? 'yes' : 'no'}; human review required:{' '}
                  {m.requires_human_review ? 'yes' : 'no'}
                </p>
              </li>
            ))}
          </ul>
        )}
      </section>

      <section className="mt-8" aria-labelledby="fairness-methodology">
        <h2 id="fairness-methodology" className="text-2xl">
          Methodology and limitations
        </h2>
        <ul className="mt-3 list-disc space-y-2 pl-5 text-sm text-secondary">
          {report.methodology.definitions.map((d) => (
            <li key={d.name}>
              <span className="font-medium text-main">{d.name}:</span> {d.description}
            </li>
          ))}
          <li>{report.methodology.reference_rule}</li>
          <li>{report.methodology.suppression_rule}</li>
          <li>{report.methodology.outcome_evidence_rule}</li>
          <li>{report.methodology.exposure_rule}</li>
        </ul>
        <h3 className="mt-5 text-lg">Limitations</h3>
        <ul className="mt-2 list-disc space-y-1 pl-5 text-sm text-secondary">
          {report.limitations.map((item) => (
            <li key={item}>{item}</li>
          ))}
        </ul>
      </section>
    </div>
  );
}

/**
 * Public fairness report: rendered from the live aggregate endpoint only.
 * When data or suppression prevents a measurement the page says so explicitly
 * and does not show invented numbers.
 */
export default function FairnessReportPage() {
  const query = useQuery({
    queryKey: ['public', 'fairness-report'],
    queryFn: () => fetchPublicFairnessReport(),
    staleTime: 0,
    refetchOnWindowFocus: true,
  });

  return (
    <section aria-labelledby="fairness-report-title" className="mt-10">
      <h2 id="fairness-report-title" className="text-2xl">
        Fairness report
      </h2>
      <p className="mt-2 max-w-2xl text-secondary">
        Aggregate-only measurements by graduation year band, occupation and school tier where
        available, plus exposure across comparable listings. Cells below the k&gt;=5 suppression
        threshold are withheld and missing attributes are shown explicitly.
      </p>

      {query.isLoading && (
        <p role="status" className="mt-6 text-secondary">
          Loading fairness report…
        </p>
      )}
      {query.isError && (
        <div role="alert" className="callout-danger mt-6">
          <p>
            We could not load the fairness report just now. Check your connection and try again.
          </p>
          <button type="button" className="btn-secondary mt-3" onClick={() => void query.refetch()}>
            Try again
          </button>
        </div>
      )}
      {query.isSuccess && <ReportBody report={query.data} />}
    </section>
  );
}
