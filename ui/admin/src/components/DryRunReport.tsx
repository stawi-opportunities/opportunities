import type { DryRunReport as Report } from "@/api/admin-client";
import { Card, ScrollTable, StatusBadge } from "@/components/ui";
import { safeExternalUrl } from "@/utils/safeUrl";

const REFUSALS: Record<string, string> = {
  bad_url: "The URL is not a valid http(s) address.",
  blocked_host: "The host is on the crawl blocklist.",
  non_public_address: "The host resolves to a private or internal address, so it is never contacted.",
  robots_disallowed: "robots.txt disallows the listing page; nothing was fetched.",
  robots_unavailable: "robots.txt could not be read, so the crawler did not fetch anything.",
};

const VERDICTS: Record<string, { variant: "success" | "warning" | "error"; label: string; text: string }> = {
  ok: { variant: "success", label: "Listings found", text: "The crawl produced listings that pass verification." },
  no_listings: { variant: "warning", label: "No listings", text: "Pages were fetched, but no listing passed verification." },
  refused: { variant: "error", label: "Refused", text: "The dry run stopped before fetching." },
  failed: { variant: "error", label: "Failed", text: "The dry run could not complete." },
};

const FIELDS: Array<[string, string]> = [
  ["title", "Title"],
  ["employer", "Employer"],
  ["apply_url", "Apply URL"],
  ["country", "Country"],
  ["location", "Location"],
  ["posted_at", "Posted"],
  ["deadline", "Deadline"],
  ["description", "Description"],
];

export function CompletenessBars({ completeness }: { completeness: Record<string, number> }) {
  return (
    <ul className="grid grid-cols-1 gap-x-6 gap-y-2 sm:grid-cols-2" aria-label="Field completeness">
      {FIELDS.map(([k, label]) => {
        const v = Math.max(0, Math.min(1, completeness[k] ?? 0));
        const pct = Math.round(v * 100);
        const tone = v >= 0.8 ? "bg-success" : v >= 0.4 ? "bg-warning" : "bg-danger";
        return (
          <li key={k} className="text-sm">
            <div className="flex justify-between gap-2">
              <span>{label}</span>
              <span className="tabular-nums text-secondary">{pct}%</span>
            </div>
            <div
              className="mt-1 h-2 overflow-hidden rounded-full bg-surface-muted"
              role="meter"
              aria-label={`${label} completeness`}
              aria-valuemin={0}
              aria-valuemax={100}
              aria-valuenow={pct}
            >
              <div className={`h-full rounded-full ${tone}`} style={{ width: `${pct}%` }} />
            </div>
          </li>
        );
      })}
    </ul>
  );
}

export function DryRunReport({ report }: { report: Report }) {
  const v = VERDICTS[report.verdict] ?? VERDICTS.failed!;
  const reasons = Object.entries(report.reject_reasons ?? {}).sort((a, b) => b[1] - a[1]);
  return (
    <div className="grid grid-cols-[minmax(0,1fr)] gap-4" data-testid="dry-run-report">
      <Card>
        <div className="flex flex-wrap items-center gap-2">
          <h2 className="!mb-0 text-lg">Dry run</h2>
          <StatusBadge variant={v.variant} label={v.label} />
          <span className="tag">{report.mode}</span>
        </div>
        <p className="mt-2 text-sm text-secondary">{v.text}</p>
        {report.refused && (
          <p className="callout-warn mt-3" role="status">
            <strong>{report.refused}</strong>: {REFUSALS[report.refused] ?? "Refused."}
            {report.detail ? <span className="mt-1 block break-words font-mono text-xs">{report.detail}</span> : null}
          </p>
        )}
        {!report.refused && report.detail && <p className="callout mt-3 break-words text-sm">{report.detail}</p>}
        <dl className="mt-3 grid grid-cols-3 gap-2 text-center sm:max-w-md">
          {(
            [
              ["Found", report.found],
              ["Accepted", report.accepted],
              ["Rejected", report.rejected],
            ] as const
          ).map(([k, n]) => (
            <div key={k} className="rounded-lg bg-surface-muted px-2 py-2">
              <dt className="text-xs font-semibold text-secondary">{k}</dt>
              <dd className="text-xl font-semibold tabular-nums">{n}</dd>
            </div>
          ))}
        </dl>
        {report.truncated && (
          <p className="mt-2 text-sm text-secondary">
            Stopped short of the whole board: <code>{report.truncated}</code>
          </p>
        )}
      </Card>

      {report.robots.length > 0 && (
        <Card title="robots.txt">
          <ul className="list-rows text-sm">
            {report.robots.map((r, i) => (
              <li key={i} className="flex flex-wrap items-center gap-2 py-1.5">
                <StatusBadge variant={r.allowed ? "success" : "error"} label={r.allowed ? "allowed" : "disallowed"} size="sm" />
                <span className="min-w-0 break-all font-mono text-xs">{r.url}</span>
                {r.error && <span className="text-xs text-danger-ink">{r.error}</span>}
              </li>
            ))}
          </ul>
        </Card>
      )}

      {report.pages.length > 0 && (
        <Card title="Pages" padding={false}>
          <ScrollTable label="Pages fetched">
            <thead>
              <tr>
                <th>Page</th>
                <th>HTTP</th>
                <th>Items</th>
                <th>Error</th>
              </tr>
            </thead>
            <tbody>
              {report.pages.map((p) => (
                <tr key={p.index}>
                  <td>{p.index + 1}</td>
                  <td>{p.status || "—"}</td>
                  <td className="tabular-nums">{p.items}</td>
                  <td className="break-words">{p.error || ""}</td>
                </tr>
              ))}
            </tbody>
          </ScrollTable>
        </Card>
      )}

      {report.accepted > 0 && (
        <Card title="Field completeness">
          <CompletenessBars completeness={report.completeness} />
        </Card>
      )}

      {reasons.length > 0 && (
        <Card title="Reject reasons">
          <ul className="flex flex-wrap gap-2">
            {reasons.map(([r, n]) => (
              <li key={r} className="tag-warn">
                {r} × {n}
              </li>
            ))}
          </ul>
        </Card>
      )}

      {report.samples.length > 0 && (
        <Card title={`Sample listings (${report.samples.length})`}>
          <ul className="list-rows">
            {report.samples.map((s, i) => {
              const href = safeExternalUrl(s.apply_url);
              return (
                <li key={i} className="py-3 text-sm">
                  <div className="flex flex-wrap items-baseline gap-2">
                    <strong className="break-words">{s.title || "(no title)"}</strong>
                    <span className="tag">{s.kind}</span>
                    {s.remote && <span className="tag-brand">remote</span>}
                  </div>
                  <p className="meta mt-0.5">
                    {[s.issuing_entity, s.location, s.country, s.posted_at && `posted ${s.posted_at}`, s.deadline && `closes ${s.deadline}`]
                      .filter(Boolean)
                      .join(" · ")}
                  </p>
                  {s.description && <p className="mt-1 line-clamp-2 break-words text-secondary">{s.description}</p>}
                  {href && (
                    <a className="link mt-1 inline-block break-all text-xs" href={href} target="_blank" rel="noreferrer noopener">
                      {s.apply_url}
                    </a>
                  )}
                </li>
              );
            })}
          </ul>
        </Card>
      )}
    </div>
  );
}

/** Progress shown while a dry run is in flight (it can take ~100s). */
export function DryRunProgress({ pages }: { pages: number }) {
  return (
    <div role="status" aria-live="polite" className="callout flex items-center gap-3">
      <span aria-hidden="true" className="inline-block h-4 w-4 animate-spin rounded-full border-2 border-current border-t-transparent" />
      <span>
        Dry run in progress: checking robots.txt and fetching up to {pages} page{pages === 1 ? "" : "s"} with polite spacing. This can
        take up to two minutes.
      </span>
    </div>
  );
}
