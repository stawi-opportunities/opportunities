import { useState, type FormEvent } from "react";
import { Link, useSearchParams } from "react-router-dom";
import { useInfiniteQuery } from "@tanstack/react-query";
import { listAudit, parseAdminError, type AuditEntry, type AuditFilter } from "@/api/admin-client";
import { Button, Card, ErrorBlock, LoadingSkeleton } from "@/components/ui";
import { jsonDiff, showValue } from "@/utils/diff";

const PAGE = 50;
const FILTER_KEYS = ["resource_type", "resource_id", "actor", "action"] as const;
const RESOURCE_TYPES = ["setting", "source", "recipe", "catalog_command", "matches", "how_to_apply", "opportunity", "catalog_quality_campaign"];

export function AuditLog() {
  const [params, setParams] = useSearchParams();
  const filter: AuditFilter = Object.fromEntries(FILTER_KEYS.map((k) => [k, params.get(k) ?? ""]));

  const q = useInfiniteQuery({
    queryKey: ["admin-audit", filter],
    // The cursor is (created_at, id), so entries sharing a timestamp are never skipped.
    queryFn: ({ pageParam }) =>
      listAudit({ ...filter, before: pageParam.before || undefined, before_id: pageParam.id || undefined, limit: PAGE }),
    initialPageParam: { before: "", id: "" },
    getNextPageParam: (last) =>
      last.entries.length >= PAGE && last.next_before ? { before: last.next_before, id: last.next_before_id ?? "" } : undefined,
  });

  const onSubmit = (e: FormEvent<HTMLFormElement>) => {
    e.preventDefault();
    const data = new FormData(e.currentTarget);
    const next = new URLSearchParams();
    for (const k of FILTER_KEYS) {
      const v = String(data.get(k) ?? "").trim();
      if (v) next.set(k, v);
    }
    setParams(next);
  };

  const entries = q.data?.pages.flatMap((p) => p.entries) ?? [];
  const active = FILTER_KEYS.some((k) => filter[k]);

  return (
    <div className="mx-auto max-w-5xl">
      <header className="mb-4">
        <h1>Audit log</h1>
        <p className="text-sm text-secondary">Every admin change, newest first: who, when, what it was before and after, and why.</p>
      </header>

      <Card>
        <form onSubmit={onSubmit} className="grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-4" key={params.toString()}>
          <div>
            <label className="field-label !text-xs" htmlFor="f-type">
              Resource type
            </label>
            <input id="f-type" name="resource_type" list="audit-types" className="input-field !min-h-[40px] text-sm" defaultValue={filter.resource_type} />
            <datalist id="audit-types">
              {RESOURCE_TYPES.map((t) => (
                <option key={t} value={t} />
              ))}
            </datalist>
          </div>
          <div>
            <label className="field-label !text-xs" htmlFor="f-id">
              Resource id
            </label>
            <input id="f-id" name="resource_id" className="input-field !min-h-[40px] text-sm" defaultValue={filter.resource_id} />
          </div>
          <div>
            <label className="field-label !text-xs" htmlFor="f-actor">
              Actor
            </label>
            <input id="f-actor" name="actor" className="input-field !min-h-[40px] text-sm" defaultValue={filter.actor} />
          </div>
          <div>
            <label className="field-label !text-xs" htmlFor="f-action">
              Action
            </label>
            <input
              id="f-action"
              name="action"
              className="input-field !min-h-[40px] text-sm"
              placeholder="setting.update"
              defaultValue={filter.action}
            />
          </div>
          <div className="flex flex-wrap gap-2 sm:col-span-2 lg:col-span-4">
            <Button type="submit" size="sm">
              Filter
            </Button>
            {active && (
              <Button type="button" size="sm" variant="ghost" onClick={() => setParams(new URLSearchParams())}>
                Clear filters
              </Button>
            )}
          </div>
        </form>
      </Card>

      <div className="mt-4">
        {q.isLoading ? (
          <LoadingSkeleton type="table-row" rows={6} />
        ) : q.error ? (
          <ErrorBlock message="Could not load the audit log" detail={parseAdminError(q.error).message} onRetry={() => q.refetch()} />
        ) : entries.length === 0 ? (
          <Card>
            <p role="status" className="text-secondary">
              No audit entries{active ? " match these filters" : " yet"}.
            </p>
          </Card>
        ) : (
          <ol className="grid grid-cols-[minmax(0,1fr)] gap-3" aria-label="Audit entries">
            {entries.map((e) => (
              <li key={e.id}>
                <AuditRow entry={e} />
              </li>
            ))}
          </ol>
        )}
        {q.hasNextPage && (
          <div className="mt-4 flex justify-center">
            <Button variant="outline" loading={q.isFetchingNextPage} onClick={() => q.fetchNextPage()}>
              Load older entries
            </Button>
          </div>
        )}
      </div>
    </div>
  );
}

function resourceLink(e: AuditEntry): string | null {
  if (!e.resource_id) return null;
  if (e.resource_type === "source" || e.resource_type === "recipe") return `/sources/${encodeURIComponent(e.resource_id)}`;
  if (e.resource_type === "setting") return `/settings`;
  return null;
}

function AuditRow({ entry: e }: { entry: AuditEntry }) {
  const [raw, setRaw] = useState(false);
  const rows = jsonDiff(e.before ?? null, e.after ?? null);
  const link = resourceLink(e);
  return (
    <article className="rounded-xl border border-muted bg-surface p-4" data-testid="audit-entry">
      <div className="flex flex-wrap items-center gap-2">
        <span className="tag-brand font-mono">{e.action}</span>
        <span className="text-sm">
          {e.resource_type}
          {e.resource_id && (
            <>
              {" "}
              {link ? (
                <Link className="link break-all font-mono text-xs" to={link}>
                  {e.resource_id}
                </Link>
              ) : (
                <code className="break-all">{e.resource_id}</code>
              )}
            </>
          )}
        </span>
      </div>
      <p className="meta mt-1">
        <time dateTime={e.created_at}>{new Date(e.created_at).toLocaleString()}</time> · by{" "}
        <span className="break-all font-mono text-xs">{e.actor_id || "unknown"}</span>
      </p>
      {e.reason && <p className="callout mt-2 break-words">“{e.reason}”</p>}

      {rows.length > 0 && !raw && (
        <dl className="mt-3 grid gap-2 text-sm" aria-label="Changes">
          {rows.map((r) => (
            <div key={r.path} className="grid gap-1 rounded-lg bg-surface-muted px-3 py-2 sm:grid-cols-[minmax(0,12rem)_minmax(0,1fr)]">
              <dt className="break-all font-mono text-xs font-semibold">{r.path}</dt>
              <dd className="flex min-w-0 flex-wrap items-baseline gap-x-2 gap-y-1">
                {r.kind !== "added" && (
                  <del className="break-all rounded-xs bg-danger-soft px-1 font-mono text-xs text-danger-ink" aria-label="before">
                    {showValue(r.before)}
                  </del>
                )}
                {r.kind === "changed" && <span aria-hidden="true">→</span>}
                {r.kind !== "removed" && (
                  <ins className="break-all rounded-xs bg-success-soft px-1 font-mono text-xs text-success-ink no-underline" aria-label="after">
                    {showValue(r.after)}
                  </ins>
                )}
              </dd>
            </div>
          ))}
        </dl>
      )}
      {raw && (
        <div className="mt-3 grid gap-2 md:grid-cols-2">
          {(
            [
              ["Before", e.before],
              ["After", e.after],
            ] as const
          ).map(([label, v]) => (
            <div key={label} className="min-w-0">
              <p className="text-xs font-semibold text-secondary">{label}</p>
              <pre className="max-h-80 overflow-auto rounded-lg bg-surface-muted p-2 text-xs">{v == null ? "—" : JSON.stringify(v, null, 2)}</pre>
            </div>
          ))}
        </div>
      )}
      {(e.before != null || e.after != null) && (
        <button type="button" className="link mt-2 min-h-[36px] text-xs" aria-pressed={raw} onClick={() => setRaw((x) => !x)}>
          {raw ? "Show changed fields" : "Show full before and after"}
        </button>
      )}
    </article>
  );
}
