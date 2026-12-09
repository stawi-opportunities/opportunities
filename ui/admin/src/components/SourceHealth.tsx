import type { SourceHealth } from "@/api/admin-client";
import { StatusBadge } from "@/components/ui";

/** Error codes that need an operator to understand why a source is idle. */
export const ERROR_EXPLANATIONS: Record<string, { label: string; text: string }> = {
  authorization_pending: {
    label: "Awaiting API access",
    text: "The provider has not approved our API key or app name yet (or none is configured). It is not crawled until access is granted.",
  },
  opted_out: {
    label: "Opted out",
    text: "The site asked us to stop crawling it and is on the opt-out list (Opt-outs page). Nothing is fetched from it.",
  },
};

export function RunStatusBadge({ status }: { status: string }) {
  if (!status) return <StatusBadge variant="neutral" label="never run" size="sm" />;
  const variant =
    status === "completed" ? "success" : status === "failed" ? "error" : status === "running" || status === "paused" ? "info" : "neutral";
  return <StatusBadge variant={variant} label={status} size="sm" />;
}

export function ErrorCodeBadge({ code, message }: { code: string; message?: string }) {
  if (!code) return null;
  const known = ERROR_EXPLANATIONS[code];
  return (
    <span className="mt-1 block max-w-[260px] text-xs">
      <StatusBadge variant={known ? "warning" : "error"} label={known ? known.label : code} size="sm" />
      <span className="mt-0.5 block text-secondary">{known ? known.text : message}</span>
    </span>
  );
}

/** Compact health block for a list row. */
export function HealthCell({ h, listingsAvailable }: { h?: SourceHealth; listingsAvailable: boolean }) {
  if (!h) return <span className="text-secondary">—</span>;
  return (
    <div className="min-w-[180px] text-xs">
      <div className="flex flex-wrap items-center gap-1.5">
        <RunStatusBadge status={h.last_run_status} />
        {h.last_run_at && <span className="text-secondary">{new Date(h.last_run_at).toLocaleString()}</span>}
      </div>
      <ErrorCodeBadge code={h.last_error_code} message={h.last_error_message} />
      <div className="mt-1 tabular-nums text-secondary">
        7d: {h.runs_7d} runs{h.failed_7d ? `, ${h.failed_7d} failed` : ""} · {h.emitted_7d}/{h.found_7d} kept
        {listingsAvailable && h.active_listings !== null ? ` · ${h.active_listings} live` : ""}
      </div>
    </div>
  );
}
