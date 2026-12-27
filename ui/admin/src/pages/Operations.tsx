import { useState, type FormEvent } from "react";
import { Link } from "react-router-dom";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  closedReleaseHidden,
  closedReleaseMessage,
  getExpiryPreview,
  listClosedParks,
  releaseClosedSource,
  type ClosedPark,
  getHowToApply,
  listCatalogCommands,
  parseAdminError,
  refanout,
  refanoutQuery,
  releaseCatalogCommand,
  releaseExpiry,
  retryGivenUp,
  type CatalogCommand,
  type RefanoutMode,
  type RefanoutParams,
  type RefanoutResponse,
} from "@/api/admin-client";
import { Button, Card, ErrorBlock, LoadingSkeleton, ScrollTable, StatusBadge, useToast } from "@/components/ui";
import { ReasonDialog } from "@/components/ReasonDialog";
import { formatNanos } from "@/utils/settings";

export function Operations() {
  return (
    <div className="mx-auto max-w-5xl">
      <header className="mb-5">
        <h1>Operations</h1>
        <p className="text-sm text-secondary">
          Catalogue maintenance: re-fan and retire matches, the how-to-apply backlog, the reconcile and expiry breakers, and takedowns of sources closed to the crawler. Every
          action is written to the <Link className="link" to="/audit">audit log</Link>. The knobs behind them live in{" "}
          <Link className="link" to="/settings">Crawl settings</Link>.
        </p>
      </header>
      <div className="grid grid-cols-[minmax(0,1fr)] gap-5">
        <NeedsAttention />
        <div id="refanout" className="scroll-mt-24"><RefanoutTool /></div>
        <div id="how-to-apply" className="scroll-mt-24"><HowToApplyCard /></div>
        <div id="reconcile" className="scroll-mt-24"><ReconcileBreaker /></div>
        <div id="expiry" className="scroll-mt-24"><ExpiryBreaker /></div>
        <div id="closed" className="scroll-mt-24"><ClosedSources /></div>
      </div>
    </div>
  );
}

// ── Needs attention ───────────────────────────────────────────────────

/**
 * One place that answers "is anything stuck, and where do I fix it?". Every
 * signal reuses the query key of the section that owns the action, so opening
 * this page warms the sections below and a refresh updates both.
 */
function NeedsAttention() {
  const qc = useQueryClient();
  const how = useQuery({ queryKey: ["ops-how-to-apply"], queryFn: getHowToApply, refetchInterval: 60_000 });
  const rec = useQuery({ queryKey: ["ops-parked-reconciles"], queryFn: () => listCatalogCommands("dead", "reconcile_source") });
  const exp = useQuery({ queryKey: ["ops-expiry-preview"], queryFn: getExpiryPreview });
  const closed = useQuery({ queryKey: ["ops-closed-parks"], queryFn: listClosedParks });

  const items = [
    { id: "how-to-apply", label: "Given-up how-to-apply rows", count: how.data?.given_up ?? 0, fix: "Retry them" },
    { id: "reconcile", label: "Parked reconcile commands", count: rec.data?.commands.length ?? 0, fix: "Release when the provider is back" },
    { id: "expiry", label: "Sources the next sweep would hide", count: exp.data?.sources?.length ?? 0, fix: "Review before the sweep" },
    { id: "closed", label: "Closed sources awaiting takedown", count: closed.data?.parks?.length ?? 0, fix: "Release to take them down" },
  ];
  const loading = how.isLoading || rec.isLoading || exp.isLoading || closed.isLoading;
  const failing = [how, rec, exp, closed].filter((q) => q.error).length;
  const total = items.reduce((n, i) => n + i.count, 0);

  return (
    <Card title="Needs attention">
      <div className="mb-3 flex flex-wrap items-center justify-between gap-2">
        {loading ? (
          <LoadingSkeleton rows={1} />
        ) : failing > 0 ? (
          <p className="callout-warn !my-0">{failing} signal(s) could not be read; the sections below show the error.</p>
        ) : total === 0 ? (
          <p role="status" className="!my-0 text-sm text-secondary">
            Nothing is waiting: no given-up rows, parked reconciles, expiring sources or closed parks.
          </p>
        ) : (
          <p className="!my-0 text-sm text-secondary">{total} item(s) need a decision in the sections below.</p>
        )}
        <Button variant="outline" onClick={() => void qc.invalidateQueries({ queryKey: ["ops-"] })}>
          Refresh
        </Button>
      </div>
      <ul className="grid gap-2 sm:grid-cols-2">
        {items.map((i) => (
          <li key={i.id}>
            <a
              href={`#${i.id}`}
              className="flex items-center justify-between gap-3 rounded-lg border border-muted px-3 py-2 text-main hover:bg-surface-muted"
            >
              <span className="min-w-0">
                <span className="block truncate text-sm font-medium">{i.label}</span>
                <span className="block text-xs text-secondary">{i.count > 0 ? i.fix : "none"}</span>
              </span>
              <StatusBadge variant={i.count > 0 ? "warning" : "success"} label={String(i.count)} size="sm" />
            </a>
          </li>
        ))}
      </ul>
    </Card>
  );
}

// ── Re-fan / retire ─────────────────────────────────────────────────────

const MODES: Array<{ value: RefanoutMode; label: string; help: string }> = [
  { value: "refanout", label: "Re-fan", help: "Re-publish matching for live listings under the current rules. Nobody is alerted." },
  { value: "retire", label: "Retire", help: "Hide existing matches that no longer fit the current rules." },
  { value: "unretire", label: "Unretire", help: "Restore matches retired earlier." },
];

function ResultStats({ r }: { r: RefanoutResponse }) {
  const stats: Array<[string, number | string | undefined]> = [
    ["Scanned", r.scanned],
    [r.dry_run ? "Would publish" : "Published", r.published],
  ];
  if (r.retire) {
    stats.push(["Evaluated", r.evaluated ?? 0], [r.dry_run ? "Would retire" : "Retired", r.dry_run ? (r.would_retire ?? 0) : (r.retired ?? 0)]);
    if (r.skipped) stats.push(["Skipped (no facts)", r.skipped]);
  }
  if (r.unretire) {
    stats.push([r.dry_run ? "Would unretire" : "Unretired", r.dry_run ? (r.would_unretire ?? 0) : (r.unretired ?? 0)]);
    const park = r.dry_run ? r.would_park_overflow : r.parked_overflow;
    if (park) stats.push([r.dry_run ? "Would park (budget)" : "Parked (budget)", park]);
  }
  return (
    <div className="mt-3" data-testid="refanout-result">
      <div className="flex flex-wrap items-center gap-2">
        <StatusBadge variant={r.dry_run ? "info" : "success"} label={r.dry_run ? "Dry run" : "Applied"} size="sm" />
        {r.done ? <StatusBadge variant="neutral" label="done: catalogue exhausted" size="sm" /> : null}
        {r.cap_hit && <StatusBadge variant="warning" label="per-call cap hit" size="sm" />}
        {r.time_budget_hit && <StatusBadge variant="warning" label="time budget hit" size="sm" />}
        {r.truncated && <StatusBadge variant="warning" label="lower bound (breaker cut a listing short)" size="sm" />}
      </div>
      <dl className="mt-2 grid grid-cols-2 gap-2 sm:grid-cols-4">
        {stats.map(([k, v]) => (
          <div key={k} className="rounded-lg bg-surface-muted px-3 py-2">
            <dt className="text-xs font-semibold text-secondary">{k}</dt>
            <dd className="text-lg font-semibold tabular-nums">{v ?? 0}</dd>
          </div>
        ))}
      </dl>
      {r.error && <p className="field-error">{r.error}</p>}
      {r.next_after_id && !r.done && (
        <p className="mt-2 text-xs text-secondary">
          Next page starts after <code className="break-all">{r.next_after_id}</code>
        </p>
      )}
    </div>
  );
}

function RefanoutTool() {
  const { toast } = useToast();
  const [p, setP] = useState<RefanoutParams>({ mode: "retire", kind: "job", limit: 50, posted_since: "", seen_since: "", after_id: "" });
  const [dry, setDry] = useState<{ key: string; r: RefanoutResponse } | null>(null);
  const [applied, setApplied] = useState<RefanoutResponse | null>(null);
  const [confirming, setConfirming] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const key = refanoutQuery(p, true);
  const canApply = dry?.key === key;

  const run = useMutation({
    mutationFn: (dryRun: boolean) => refanout(p, dryRun),
    onSuccess: (r, dryRun) => {
      setError(null);
      if (dryRun) {
        setDry({ key, r });
        setApplied(null);
      } else {
        setApplied(r);
        setDry(null);
        setConfirming(false);
        toast("Applied", { type: "success" });
      }
    },
    onError: (e) => {
      setConfirming(false);
      const err = parseAdminError(e);
      setError(
        err.code === "matching_unavailable"
          ? "The matching service is not connected to this api (MATCHING_ADMIN_URL is not set), so re-fan and retire are unavailable."
          : err.message,
      );
    },
  });

  const set = (patch: Partial<RefanoutParams>) => setP((x) => ({ ...x, ...patch }));
  const onDry = (e: FormEvent) => {
    e.preventDefault();
    run.mutate(true);
  };
  const last = applied ?? dry?.r;
  const mode = MODES.find((m) => m.value === p.mode)!;
  const affected = dry?.r ? (p.mode === "retire" ? dry.r.would_retire ?? 0 : p.mode === "unretire" ? dry.r.would_unretire ?? 0 : dry.r.published) : 0;

  return (
    <Card title="Re-fan and retire matches">
      <form onSubmit={onDry} noValidate>
        <fieldset>
          <legend className="field-label">Action</legend>
          <div className="flex flex-wrap gap-2" role="radiogroup">
            {MODES.map((m) => (
              <button
                key={m.value}
                type="button"
                role="radio"
                aria-checked={p.mode === m.value}
                className="chip"
                onClick={() => set({ mode: m.value })}
              >
                {m.label}
              </button>
            ))}
          </div>
          <p className="field-hint">{mode.help}</p>
        </fieldset>
        <div className="mt-3 grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-4">
          <div>
            <label className="field-label !text-xs" htmlFor="rf-kind">
              Kind
            </label>
            <input id="rf-kind" list="rf-kinds" className="input-field !min-h-[40px] text-sm" value={p.kind} onChange={(e) => set({ kind: e.target.value })} />
            <datalist id="rf-kinds">
              {["job", "scholarship", "tender", "funding", "deal"].map((k) => (
                <option key={k} value={k} />
              ))}
            </datalist>
          </div>
          <div>
            <label className="field-label !text-xs" htmlFor="rf-limit">
              Listings per call
            </label>
            <input
              id="rf-limit"
              inputMode="numeric"
              className="input-field !min-h-[40px] text-sm"
              value={p.limit ?? ""}
              onChange={(e) => set({ limit: Number(e.target.value.replace(/\D/g, "")) || undefined })}
            />
          </div>
          <div>
            <label className="field-label !text-xs" htmlFor="rf-posted">
              Posted since
            </label>
            <input id="rf-posted" type="date" className="input-field !min-h-[40px] text-sm" value={p.posted_since} onChange={(e) => set({ posted_since: e.target.value })} />
          </div>
          <div>
            <label className="field-label !text-xs" htmlFor="rf-seen">
              Seen since
            </label>
            <input id="rf-seen" type="date" className="input-field !min-h-[40px] text-sm" value={p.seen_since} onChange={(e) => set({ seen_since: e.target.value })} />
          </div>
          <div className="sm:col-span-2 lg:col-span-4">
            <label className="field-label !text-xs" htmlFor="rf-after">
              Start after listing id <span className="font-normal text-secondary">(cursor; empty starts at the beginning)</span>
            </label>
            <input id="rf-after" className="input-field !min-h-[40px] font-mono text-sm" value={p.after_id} onChange={(e) => set({ after_id: e.target.value })} />
          </div>
        </div>
        <div className="mt-3 flex flex-wrap items-center gap-2">
          <Button type="submit" variant="outline" loading={run.isPending && run.variables === true}>
            Dry run
          </Button>
          <Button type="button" variant="danger" disabled={!canApply || run.isPending} onClick={() => setConfirming(true)}>
            Apply
          </Button>
          {last?.next_after_id && !last.done && (
            <Button type="button" variant="ghost" onClick={() => set({ after_id: last.next_after_id })}>
              Continue from next page
            </Button>
          )}
          {!canApply && <span className="text-xs text-secondary">Apply unlocks after a dry run with exactly these parameters.</span>}
        </div>
      </form>
      {error && (
        <div className="mt-3">
          <ErrorBlock message={error} />
        </div>
      )}
      {last && <ResultStats r={last} />}
      <ReasonDialog
        open={confirming}
        title={`${mode.label} for real?`}
        message={`The dry run with these parameters reported ${affected} ${
          p.mode === "refanout" ? "listings to re-publish" : "matches affected"
        } after scanning ${dry?.r.scanned ?? 0} listings. Apply runs the same call without dry_run.`}
        confirmLabel={mode.label}
        busy={run.isPending}
        onConfirm={() => run.mutate(false)}
        onCancel={() => setConfirming(false)}
      />
    </Card>
  );
}

// ── How-to-apply backlog ───────────────────────────────────────────────

function HowToApplyCard() {
  const qc = useQueryClient();
  const { toast } = useToast();
  const q = useQuery({ queryKey: ["ops-how-to-apply"], queryFn: getHowToApply, refetchInterval: 60_000 });
  const [limit, setLimit] = useState(100);
  const [confirming, setConfirming] = useState(false);
  const retry = useMutation({
    mutationFn: (reason: string) => retryGivenUp(limit, reason),
    onSuccess: (r) => {
      toast(`${r.requeued} rows back in the backlog`, { type: "success" });
      setConfirming(false);
      qc.invalidateQueries({ queryKey: ["ops-how-to-apply"] });
    },
    onError: (e) => {
      setConfirming(false);
      toast(parseAdminError(e).message, { type: "error" });
    },
  });
  return (
    <Card title="How-to-apply backlog">
      <p className="mb-3 text-sm text-secondary">
        Listings waiting for the peel that separates the description from paywalled apply instructions. The rate is set by the{" "}
        <Link className="link" to="/settings">how-to-apply settings</Link>.
      </p>
      {q.isLoading ? (
        <LoadingSkeleton rows={2} />
      ) : q.error ? (
        <ErrorBlock message="Could not load the backlog" detail={parseAdminError(q.error).message} onRetry={() => q.refetch()} />
      ) : q.data ? (
        <>
          <dl className="grid grid-cols-2 gap-2 sm:grid-cols-5">
            {(
              [
                ["Pending", q.data.backlog?.pending ?? 0],
                ["Stale", q.data.backlog?.stale ?? 0],
                ["Legacy", q.data.backlog?.legacy ?? 0],
                ["Total", q.data.total ?? 0],
                ["Given up", q.data.given_up ?? 0],
              ] as const
            ).map(([k, v]) => (
              <div key={k} className="rounded-lg bg-surface-muted px-3 py-2">
                <dt className="text-xs font-semibold text-secondary">{k}</dt>
                <dd className="text-lg font-semibold tabular-nums">{v}</dd>
              </div>
            ))}
          </dl>
          <div className="mt-3 flex flex-wrap items-end gap-2">
            <div>
              <label className="field-label !text-xs" htmlFor="gu-limit">
                Rows to retry (1–1000)
              </label>
              <input
                id="gu-limit"
                inputMode="numeric"
                className="input-field !min-h-[40px] w-32 text-sm"
                value={limit}
                onChange={(e) => setLimit(Math.min(1000, Number(e.target.value.replace(/\D/g, "")) || 0))}
              />
            </div>
            <Button variant="outline" disabled={!q.data.given_up || limit < 1} onClick={() => setConfirming(true)}>
              Retry given-up rows
            </Button>
          </div>
        </>
      ) : null}
      <ReasonDialog
        open={confirming}
        title="Retry given-up rows?"
        message={`Up to ${limit} of the newest given-up rows go back into the backlog and are peeled again.`}
        confirmLabel="Retry"
        variant="primary"
        busy={retry.isPending}
        onConfirm={(r) => retry.mutate(r)}
        onCancel={() => setConfirming(false)}
      />
    </Card>
  );
}

// ── Reconcile breaker ──────────────────────────────────────────────────

function ReconcileBreaker() {
  const qc = useQueryClient();
  const { toast } = useToast();
  const q = useQuery({ queryKey: ["ops-parked-reconciles"], queryFn: () => listCatalogCommands("dead", "reconcile_source") });
  const [target, setTarget] = useState<CatalogCommand | null>(null);
  const release = useMutation({
    mutationFn: (v: { id: string; reason: string }) => releaseCatalogCommand(v.id, v.reason),
    onSuccess: () => {
      toast("Reconcile released", { type: "success" });
      setTarget(null);
      qc.invalidateQueries({ queryKey: ["ops-parked-reconciles"] });
    },
    onError: (e) => {
      setTarget(null);
      toast(parseAdminError(e).message, { type: "error" });
    },
  });
  const cmds = q.data?.commands ?? [];
  return (
    <Card title="Reconcile breaker" padding={false}>
      <p className="px-4 pt-1 text-sm text-secondary">
        Reconciles the breaker parked because they would hide too many of a source’s listings at once. Release re-queues one with the
        breaker bypassed; the grace period and missed-passes rule still apply.
      </p>
      <div className="p-4 pt-3">
        {q.isLoading ? (
          <LoadingSkeleton type="table-row" rows={3} />
        ) : q.error ? (
          <ErrorBlock message="Could not load parked reconciles" detail={parseAdminError(q.error).message} onRetry={() => q.refetch()} />
        ) : cmds.length === 0 ? (
          <p role="status" className="text-sm text-secondary">
            Nothing parked.
          </p>
        ) : (
          <ScrollTable label="Parked reconciles">
            <thead>
              <tr>
                <th>Source</th>
                <th>Why parked</th>
                <th>Created</th>
                <th></th>
              </tr>
            </thead>
            <tbody>
              {cmds.map((c) => (
                <tr key={c.id}>
                  <td>
                    <Link className="link font-mono text-xs" to={`/sources/${encodeURIComponent(c.source_id)}`}>
                      {c.source_id}
                    </Link>
                  </td>
                  <td className="min-w-[200px] text-xs">{c.last_error || c.outcome || "—"}</td>
                  <td className="whitespace-nowrap text-xs">{new Date(c.created_at).toLocaleString()}</td>
                  <td>
                    <Button size="sm" variant="danger" onClick={() => setTarget(c)}>
                      Release
                    </Button>
                  </td>
                </tr>
              ))}
            </tbody>
          </ScrollTable>
        )}
      </div>
      <ReasonDialog
        open={!!target}
        title="Release this reconcile?"
        message={`The reconcile for ${target?.source_id ?? ""} runs again with the breaker bypassed and hides the listings the board no longer shows.`}
        confirmLabel="Release"
        busy={release.isPending}
        onConfirm={(r) => target && release.mutate({ id: target.id, reason: r })}
        onCancel={() => setTarget(null)}
      />
    </Card>
  );
}

// ── Expiry breaker ─────────────────────────────────────────────────────

function policyValue(k: string, v: string | number): string {
  if (typeof v === "number" && /Age$/.test(k)) return v ? formatNanos(v) : "off";
  return String(v);
}

function ExpiryBreaker() {
  const qc = useQueryClient();
  const { toast } = useToast();
  const q = useQuery({ queryKey: ["ops-expiry-preview"], queryFn: getExpiryPreview });
  const [target, setTarget] = useState<string | null>(null);
  const release = useMutation({
    mutationFn: (v: { id: string; reason: string }) => releaseExpiry(v.id, v.reason),
    onSuccess: () => {
      toast("Expiry released", { type: "success" });
      setTarget(null);
      qc.invalidateQueries({ queryKey: ["ops-expiry-preview"] });
    },
    onError: (e) => {
      setTarget(null);
      toast(parseAdminError(e).message, { type: "error" });
    },
  });
  const enforcing = q.data?.mode === "enforce";
  const sources = q.data?.sources ?? [];
  const row = sources.find((s) => s.source_id === target);
  return (
    <Card title="Expiry preview" padding={false}>
      <div className="px-4 pt-1">
        <p className="text-sm text-secondary">
          What the next retention sweep would hide, per source, with the stored policy. Nothing changes until a sweep runs or you release a
          parked source.
        </p>
        {q.data && (
          <div className="mt-2 flex flex-wrap items-center gap-2 text-xs">
            <StatusBadge variant={enforcing ? "success" : "warning"} label={`mode: ${q.data.mode}`} size="sm" />
            {Object.entries(q.data.policy ?? {})
              .filter(([k]) => k !== "Mode")
              .map(([k, v]) => (
                <span key={k} className="tag">
                  {k} {policyValue(k, v)}
                </span>
              ))}
          </div>
        )}
        {q.data && !enforcing && (
          <p className="callout-warn mt-2">Release is off while expiry mode is {q.data.mode}. Switch it to enforce in Crawl settings first.</p>
        )}
        {q.data?.partial_error && <p className="callout-warn mt-2">{q.data.partial_error}</p>}
      </div>
      <div className="p-4 pt-3">
        {q.isLoading ? (
          <LoadingSkeleton type="table-row" rows={3} />
        ) : q.error ? (
          <ErrorBlock message="Could not compute the expiry preview" detail={parseAdminError(q.error).message} onRetry={() => q.refetch()} />
        ) : sources.length === 0 ? (
          <p role="status" className="text-sm text-secondary">
            The next sweep would hide nothing.
          </p>
        ) : (
          <ScrollTable label="Expiry preview">
            <thead>
              <tr>
                <th>Source</th>
                <th>Active</th>
                <th>Would hide</th>
                <th>Unseen before</th>
                <th>State</th>
                <th></th>
              </tr>
            </thead>
            <tbody>
              {sources.map((s) => (
                <tr key={s.source_id}>
                  <td>
                    <Link className="link font-mono text-xs" to={`/sources/${encodeURIComponent(s.source_id)}`}>
                      {s.source_id}
                    </Link>
                  </td>
                  <td className="tabular-nums">{s.active}</td>
                  <td className="tabular-nums">{s.would_expire}</td>
                  <td className="whitespace-nowrap text-xs">{new Date(s.stale_before).toLocaleString()}</td>
                  <td>
                    {s.parked ? (
                      <StatusBadge variant="warning" label="parked by breaker" size="sm" />
                    ) : s.skipped ? (
                      <StatusBadge variant="neutral" label="skipped" size="sm" />
                    ) : (
                      <StatusBadge variant="info" label="will expire" size="sm" />
                    )}
                  </td>
                  <td>
                    {s.parked && (
                      <Button size="sm" variant="danger" disabled={!enforcing} onClick={() => setTarget(s.source_id)}>
                        Release
                      </Button>
                    )}
                  </td>
                </tr>
              ))}
            </tbody>
          </ScrollTable>
        )}
      </div>
      <ReasonDialog
        open={!!target}
        title="Release the expiry breaker?"
        message={`Up to ${row?.would_expire ?? 0} of ${row?.active ?? 0} active listings from ${target ?? ""} are hidden now, with the breaker bypassed. The staleness rules still apply.`}
        confirmLabel="Hide them"
        busy={release.isPending}
        onConfirm={(r) => target && release.mutate({ id: target, reason: r })}
        onCancel={() => setTarget(null)}
      />
    </Card>
  );
}

// ── Closed sources ─────────────────────────────────────────────────────

const CLOSED_REASONS: Record<string, { label: string; help: string }> = {
  opted_out: { label: "opted out", help: "The site asked us to stop crawling it; it is on the opt-out list." },
  robots_disallowed: {
    label: "robots.txt (old rule)",
    help: "Closed under the robots.txt rule that no longer applies (2026-12-09). Its next crawl clears this; release only if the site also asked us to stop.",
  },
  terms_forbidden: {
    label: "site terms (old rule)",
    help: "Closed under the site-terms rule that no longer applies (2026-12-09). Its next crawl clears this; release only if the site also asked us to stop.",
  },
};

function closedReason(state: string): { label: string; help: string } {
  return (
    CLOSED_REASONS[state] ?? {
      label: state ? state.replace(/_/g, " ") : "closed",
      help: "The source is closed to the crawler, so its listings can no longer be checked.",
    }
  );
}

function ClosedSources() {
  const qc = useQueryClient();
  const { toast } = useToast();
  const q = useQuery({ queryKey: ["ops-closed-parks"], queryFn: listClosedParks });
  const [target, setTarget] = useState<ClosedPark | null>(null);
  const [refusal, setRefusal] = useState<string | null>(null);
  const release = useMutation({
    mutationFn: (v: { id: string; reason: string }) => releaseClosedSource(v.id, v.reason),
    onSuccess: (r, v) => {
      const n = closedReleaseHidden(r.result);
      toast(`${n} ${n === 1 ? "listing" : "listings"} of ${v.id} taken down`, { type: "success" });
      setTarget(null);
      setRefusal(null);
      qc.invalidateQueries({ queryKey: ["ops-closed-parks"] });
      qc.invalidateQueries({ queryKey: ["ops-expiry-preview"] });
    },
    onError: (e) => {
      const msg = closedReleaseMessage(e);
      setTarget(null);
      setRefusal(msg);
      toast(msg, { type: "error" });
      qc.invalidateQueries({ queryKey: ["ops-closed-parks"] });
    },
  });
  const parks = q.data?.parks ?? [];
  return (
    <Card title="Closed sources" padding={false}>
      <p className="px-4 pt-1 text-sm text-secondary">
        Sources the opt-out list closed to the crawler for longer than the closed-source grace. Their listings can no longer be
        checked, so they stay public until you release them here; release takes them down.
      </p>
      {refusal && (
        <p className="callout-warn mx-4 mt-2" role="alert" data-testid="closed-refusal">
          {refusal}
        </p>
      )}
      <div className="p-4 pt-3">
        {q.isLoading ? (
          <LoadingSkeleton type="table-row" rows={3} />
        ) : q.error ? (
          <ErrorBlock message="Could not load closed sources" detail={parseAdminError(q.error).message} onRetry={() => q.refetch()} />
        ) : parks.length === 0 ? (
          <p role="status" className="text-sm text-secondary">
            No closed source is waiting for a takedown.
          </p>
        ) : (
          <ScrollTable label="Closed sources">
            <thead>
              <tr>
                <th>Source</th>
                <th>Why closed</th>
                <th>Closed since</th>
                <th>Parked</th>
                <th>Would hide</th>
                <th></th>
              </tr>
            </thead>
            <tbody>
              {parks.map((p) => {
                const why = closedReason(p.waiting_state);
                return (
                  <tr key={p.source_id}>
                    <td>
                      <Link className="link font-mono text-xs" to={`/sources/${encodeURIComponent(p.source_id)}`}>
                        {p.source_id}
                      </Link>
                    </td>
                    <td className="min-w-[220px]">
                      <StatusBadge variant="warning" label={why.label} size="sm" />
                      <p className="mt-1 text-xs text-secondary">{why.help}</p>
                    </td>
                    <td className="whitespace-nowrap text-xs">{new Date(p.waiting_since).toLocaleString()}</td>
                    <td className="whitespace-nowrap text-xs">{new Date(p.parked_at).toLocaleString()}</td>
                    <td className="whitespace-nowrap tabular-nums">
                      <span className="font-semibold">{p.would_hide}</span>
                      <span className="text-xs text-secondary"> of {p.active} active</span>
                    </td>
                    <td>
                      <Button size="sm" variant="danger" onClick={() => setTarget(p)}>
                        Release
                      </Button>
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </ScrollTable>
        )}
      </div>
      <ReasonDialog
        open={!!target}
        title="Take down this closed source?"
        message={`Takes down ${target?.would_hide ?? 0} listings of ${target?.source_id ?? ""} (last seen before it closed). Cannot be undone from here.`}
        confirmLabel="Take them down"
        busy={release.isPending}
        onConfirm={(r) => target && release.mutate({ id: target.source_id, reason: r })}
        onCancel={() => setTarget(null)}
      />
    </Card>
  );
}
