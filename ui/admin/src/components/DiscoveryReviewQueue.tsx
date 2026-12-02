import { useState } from "react";
import { Link } from "react-router-dom";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  listSources,
  rejectSourceWithReason,
  sourceLifecycle,
  type DiscoveryEvidence,
  type SourceListItem,
} from "@/api/admin-client";
import { Button, Card, ErrorBlock, LoadingSkeleton, ScrollTable, StatusBadge, useToast } from "@/components/ui";
import { ReasonDialog } from "@/components/ReasonDialog";
import { safeExternalUrl } from "@/utils/safeUrl";

const PAGE_SIZE = 50;

/** Discovery methods an operator can filter the queue by. */
export const DISCOVERY_METHODS: ReadonlyArray<[value: string, label: string]> = [
  ["", "Every discovery"],
  ["ats:", "ATS boards"],
  ["sitemap_jsonld", "Employer career sites"],
  ["crawl_link", "Links on crawled pages"],
];

/** "KE 3 · UG 1" — the countries of the sampled African jobs, most first. */
export function countrySummary(ev?: DiscoveryEvidence, max = 4): string {
  const entries = Object.entries(ev?.countries ?? {}).sort((a, b) => b[1] - a[1] || a[0].localeCompare(b[0]));
  if (entries.length === 0) return "—";
  const shown = entries.slice(0, max).map(([c, n]) => `${c} ${n}`);
  return entries.length > max ? `${shown.join(" · ")} +${entries.length - max}` : shown.join(" · ");
}

/**
 * The evidence's terms page as an href: absolute http(s) only. Discovery
 * reads it off third-party pages, so a javascript:, data: or relative URL
 * is never rendered as a link ("" then).
 */
export function termsHref(ev?: DiscoveryEvidence): string {
  return safeExternalUrl(ev?.terms_url);
}

/** A short label for where a discovered source came from. */
export function discoveryLabel(s: Pick<SourceListItem, "discovered_by" | "discovery_evidence">): string {
  const ev = s.discovery_evidence;
  if (ev?.platform) return ev.tenant ? `${ev.platform} · ${ev.tenant}` : ev.platform;
  switch (s.discovered_by) {
    case "sitemap_jsonld":
      return "career site (JSON-LD)";
    case "crawl_link":
      return "link on a crawled page";
    default:
      return s.discovered_by || "—";
  }
}

/**
 * Discovered sources waiting for an operator: automatic discovery inserts
 * them paused, with what it saw (sampled jobs, countries, robots and terms
 * checks). Approve starts crawling; Reject keeps them out for good.
 */
export function DiscoveryReviewQueue({ search }: { search: string }) {
  const qc = useQueryClient();
  const { toast } = useToast();
  const [method, setMethod] = useState("");
  const [page, setPage] = useState(0);
  const [rejecting, setRejecting] = useState<SourceListItem | null>(null);

  const queue = useQuery({
    queryKey: ["sources-review", method, page],
    queryFn: () =>
      listSources({ review: "pending", discoveredBy: method || undefined, limit: PAGE_SIZE, offset: page * PAGE_SIZE }),
    refetchInterval: 60_000,
  });

  const done = (verb: string) => {
    qc.invalidateQueries({ queryKey: ["sources-review"] });
    qc.invalidateQueries({ queryKey: ["sources"] });
    qc.invalidateQueries({ queryKey: ["sources-discovered"] });
    toast(verb, { type: "success" });
  };
  const approve = useMutation({
    mutationFn: (id: string) => sourceLifecycle(id, "approve", "approved from the discovery review queue"),
    onSuccess: () => done("Approved: the source is active and will be crawled"),
    onError: (e: Error) => toast(`Approve failed: ${e.message}`, { type: "error" }),
  });
  const reject = useMutation({
    mutationFn: ({ id, reason }: { id: string; reason: string }) =>
      rejectSourceWithReason(id, reason || "rejected from the discovery review queue"),
    onSuccess: () => {
      setRejecting(null);
      done("Rejected");
    },
    onError: (e: Error) => toast(`Reject failed: ${e.message}`, { type: "error" }),
  });

  const rows = (queue.data?.sources ?? []).filter((s) => {
    const q = search.trim().toLowerCase();
    if (!q) return true;
    return [s.name, s.base_url, s.country, s.discovered_by, discoveryLabel(s)]
      .some((v) => (v || "").toLowerCase().includes(q));
  });
  const total = queue.data?.total ?? 0;
  const pages = Math.max(1, Math.ceil(total / PAGE_SIZE));

  return (
    <>
      <div style={{ display: "flex", gap: "0.5rem", marginBottom: "0.75rem", alignItems: "center", flexWrap: "wrap" }}>
        <select
          aria-label="Filter discovery"
          value={method}
          onChange={(e) => {
            setMethod(e.target.value);
            setPage(0);
          }}
          style={{ padding: "0.3rem 0.5rem", borderRadius: "var(--radius-sm)", border: "1px solid var(--c-border)" }}
        >
          {DISCOVERY_METHODS.map(([v, label]) => (
            <option key={v} value={v}>
              {label}
            </option>
          ))}
        </select>
        <span className="text-xs text-secondary">
          Paused until reviewed. Open a source to dry-run it before approving.
        </span>
      </div>
      {queue.isLoading ? (
        <LoadingSkeleton type="table-row" rows={8} />
      ) : queue.error ? (
        <ErrorBlock message="Failed to load the discovery queue" detail={String(queue.error)} />
      ) : rows.length === 0 ? (
        <Card>
          <p role="status" style={{ color: "var(--c-text-secondary)", margin: 0 }}>
            No discovered sources are waiting for review.
          </p>
        </Card>
      ) : (
        <Card padding={false}>
          <ScrollTable>
            <thead>
              <tr>
                <th>Source</th>
                <th>Found by</th>
                <th>African jobs</th>
                <th>Countries</th>
                <th>Checks</th>
                <th></th>
              </tr>
            </thead>
            <tbody>
              {rows.map((s) => {
                const ev = s.discovery_evidence;
                return (
                  <tr key={s.id}>
                    <td>
                      <Link to={`/sources/${encodeURIComponent(s.id)}`}>
                        <strong>{s.name || s.base_url}</strong>
                      </Link>
                      <div className="text-xs text-secondary" style={{ maxWidth: 300, overflow: "hidden", textOverflow: "ellipsis", whiteSpace: "nowrap" }}>
                        {s.base_url}
                      </div>
                      {ev?.sample_titles?.length ? (
                        <div className="text-xs text-secondary" title={ev.sample_titles.join("\n")}>
                          e.g. {ev.sample_titles.slice(0, 2).join("; ")}
                        </div>
                      ) : null}
                    </td>
                    <td>
                      <code>{discoveryLabel(s)}</code>
                    </td>
                    <td>{ev ? `${ev.african_jobs} of ${ev.sampled_jobs}` : "—"}</td>
                    <td>{countrySummary(ev)}</td>
                    <td style={{ whiteSpace: "nowrap" }}>
                      {ev ? (
                        <>
                          <StatusBadge variant={ev.robots_allowed ? "success" : "error"} label={ev.robots_allowed ? "robots ok" : "robots block"} size="sm" />{" "}
                          <StatusBadge
                            variant={ev.terms_verdict === "no_restriction" ? "success" : "neutral"}
                            label={`terms: ${(ev.terms_verdict || "unchecked").replace("_", " ")}`}
                            size="sm"
                          />
                          {termsHref(ev) ? (
                            <a href={termsHref(ev)} target="_blank" rel="noreferrer noopener" className="text-xs" style={{ marginLeft: 4 }}>
                              read
                            </a>
                          ) : null}
                        </>
                      ) : (
                        "—"
                      )}
                    </td>
                    <td style={{ whiteSpace: "nowrap" }}>
                      {s.status === "paused" ? (
                        <Button size="sm" disabled={approve.isPending} onClick={() => approve.mutate(s.id)}>
                          Approve
                        </Button>
                      ) : (
                        <Link to={`/sources/${encodeURIComponent(s.id)}`} className="btn-secondary btn-sm">
                          Verify
                        </Link>
                      )}{" "}
                      <Button size="sm" variant="outline" disabled={reject.isPending} onClick={() => setRejecting(s)}>
                        Reject
                      </Button>
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </ScrollTable>
          <div style={{ display: "flex", justifyContent: "space-between", padding: "0.75rem 1rem", borderTop: "1px solid var(--c-border)", fontSize: "0.85rem" }}>
            <span>
              {total} waiting · page {page + 1} / {pages}
            </span>
            <div style={{ display: "flex", gap: "0.5rem" }}>
              <Button variant="outline" size="sm" disabled={page <= 0} onClick={() => setPage((p) => p - 1)}>
                Prev
              </Button>
              <Button variant="outline" size="sm" disabled={page + 1 >= pages} onClick={() => setPage((p) => p + 1)}>
                Next
              </Button>
            </div>
          </div>
        </Card>
      )}
      <ReasonDialog
        open={rejecting !== null}
        title="Reject this discovered source?"
        message="It is marked rejected and never crawled; discovery will not propose it again."
        confirmLabel="Reject"
        busy={reject.isPending}
        onConfirm={(reason) => rejecting && reject.mutate({ id: rejecting.id, reason })}
        onCancel={() => setRejecting(null)}
      />
    </>
  );
}
