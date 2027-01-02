import { useState, type FormEvent } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  listManagedQueue,
  parseAdminError,
  recordManagedApplication,
  recordManagedOutcome,
  type ManagedApplicationSummary,
  type ManagedQueueFilter,
  type ManagedSubscriber,
} from "@/api/admin-client";
import {
  Button,
  Card,
  ErrorBlock,
  LoadingSkeleton,
  ScrollTable,
  StatusBadge,
  useToast,
} from "@/components/ui";
import { formatSlaAge, outcomeLabel, planStatusLabel } from "@/utils/managed";

const PAGE = 50;
const FILTERS: { id: ManagedQueueFilter; label: string }[] = [
  { id: "needs_fulfilment", label: "Needs fulfilment" },
  { id: "fulfilled", label: "Fulfilled" },
  { id: "all", label: "All" },
];
const OUTCOME_STAGES = ["in_review", "interview", "offer", "hired", "not_selected", "withdrawn"];

function shortDate(iso?: string): string {
  if (!iso) return "—";
  const d = new Date(iso);
  return Number.isNaN(d.getTime()) ? iso : d.toLocaleDateString();
}

/**
 * Managed-plan workbench: active Managed subscribers, their application
 * progress and SLA age, and the staff-recorded applications/outcomes that
 * fulfil the plan. Staff-recorded applications are ordinary tracker rows,
 * recorded with the signed-in staff profile as the actor.
 */
export function ManagedWorkbench() {
  const [filter, setFilter] = useState<ManagedQueueFilter>("needs_fulfilment");
  const [offset, setOffset] = useState(0);
  const q = useQuery({
    queryKey: ["admin-managed-queue", filter, offset],
    queryFn: () => listManagedQueue(filter, PAGE, offset),
  });

  const items = q.data?.items ?? [];

  return (
    <div className="mx-auto max-w-6xl">
      <header className="mb-4">
        <h1>Managed workbench</h1>
        <p className="text-sm text-secondary">
          Active Managed subscribers and their application progress. Record applications made for subscribers and track
          their outcomes. The SLA target is one business day from the start of the Managed subscription (proposed exit
          measure, reviewed after launch).
        </p>
      </header>

      <div role="group" aria-label="Show subscribers" className="mb-4 flex flex-wrap gap-2">
        {FILTERS.map((f) => (
          <Button
            key={f.id}
            size="sm"
            variant={filter === f.id ? "primary" : "outline"}
            aria-pressed={filter === f.id}
            onClick={() => {
              setFilter(f.id);
              setOffset(0);
            }}
          >
            {f.label}
          </Button>
        ))}
      </div>

      {q.isLoading ? (
        <LoadingSkeleton type="table-row" rows={5} />
      ) : q.error ? (
        <ErrorBlock
          message="Could not load the Managed queue"
          detail={parseAdminError(q.error).message}
          onRetry={() => q.refetch()}
        />
      ) : items.length === 0 ? (
        <Card>
          <p role="status" className="text-secondary">
            No Managed subscribers match this view.
          </p>
        </Card>
      ) : (
        <ol className="grid grid-cols-[minmax(0,1fr)] gap-4" aria-label="Managed subscribers">
          {items.map((s) => (
            <li key={s.candidate_id}>
              <SubscriberCard subscriber={s} />
            </li>
          ))}
        </ol>
      )}

      {(offset > 0 || q.data?.has_more) && (
        <nav aria-label="Pages" className="mt-4 flex justify-center gap-2">
          <Button variant="outline" size="sm" disabled={offset === 0} onClick={() => setOffset((o) => Math.max(0, o - PAGE))}>
            Previous
          </Button>
          <Button variant="outline" size="sm" disabled={!q.data?.has_more} onClick={() => setOffset((o) => o + PAGE)}>
            Next
          </Button>
        </nav>
      )}
    </div>
  );
}

function SubscriberCard({ subscriber: s }: { subscriber: ManagedSubscriber }) {
  const qc = useQueryClient();
  const { toast } = useToast();
  const [jobTitle, setJobTitle] = useState("");
  const [employer, setEmployer] = useState("");
  const [opportunityId, setOpportunityId] = useState("");
  const [jobUrl, setJobUrl] = useState("");
  const [jobSource, setJobSource] = useState("");
  const [channel, setChannel] = useState<"online" | "phone" | "in_person">("online");

  const record = useMutation({
    mutationFn: () =>
      recordManagedApplication(s.candidate_id, {
        job_title: jobTitle.trim(),
        employer_name: employer.trim() || undefined,
        opportunity_id: opportunityId.trim() || undefined,
        job_url: jobUrl.trim() || undefined,
        job_source: jobSource.trim() || undefined,
        channel,
      }),
    onSuccess: (res) => {
      toast(res.created ? "Application recorded." : "That application was already recorded.", { type: "success" });
      setJobTitle("");
      setEmployer("");
      setOpportunityId("");
      setJobUrl("");
      setJobSource("");
      void qc.invalidateQueries({ queryKey: ["admin-managed-queue"] });
    },
    onError: (e) => toast(`Could not record: ${parseAdminError(e).message}`, { type: "error" }),
  });

  const onSubmit = (e: FormEvent<HTMLFormElement>) => {
    e.preventDefault();
    if (!jobTitle.trim()) return;
    record.mutate();
  };

  const progress = s.application_progress;
  const requestsOutstanding = s.status === "needs_fulfilment";

  return (
    <article className="rounded-xl border border-muted bg-surface p-4" data-testid="managed-subscriber">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h2 className="text-base font-semibold">
            {s.display_name || "(no name)"}
            <span className="ml-2 font-mono text-xs text-secondary">{s.candidate_id}</span>
          </h2>
          <p className="text-xs text-secondary">
            Managed since {shortDate(s.managed_since)} ·{" "}
            {s.plan.cancel_at_period_end ? "cancels at period end" : "renews"} · period ends {shortDate(s.plan.period_end)}
          </p>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <StatusBadge size="sm" variant={s.plan.status === "paid" || s.plan.status === "active" ? "success" : "warning"} label={planStatusLabel(s.plan.status)} />
          <StatusBadge size="sm" variant={requestsOutstanding ? "warning" : "success"} label={requestsOutstanding ? "Needs fulfilment" : "Fulfilled"} />
          <StatusBadge
            size="sm"
            variant={s.sla_overdue ? "error" : "neutral"}
            label={`SLA ${formatSlaAge(s.sla_age_seconds)}`}
          />
        </div>
      </div>

      <p className="mt-2 text-xs text-secondary">
        {progress.total} application{progress.total === 1 ? "" : "s"} · {progress.active} active · {progress.staff_recorded} staff-recorded
        {s.sla_overdue && ` · over the ${formatSlaAge(s.sla_target_seconds)} target`}
      </p>

      {progress.applications.length > 0 && (
        <div className="mt-3 overflow-x-auto">
          <ScrollTable label="Subscriber applications">
            <thead>
              <tr>
                <th>Job</th>
                <th>Status</th>
                <th>Outcome</th>
                <th>Source</th>
                <th>Recorded</th>
                <th>Update outcome</th>
              </tr>
            </thead>
            <tbody>
              {progress.applications.map((a) => (
                <ApplicationRow key={a.application_id} candidateId={s.candidate_id} app={a} />
              ))}
            </tbody>
          </ScrollTable>
        </div>
      )}

      <Card title="Record a staff-made application">
        <form onSubmit={onSubmit} className="grid grid-cols-1 gap-3 sm:grid-cols-6">
          <div className="sm:col-span-3">
            <label className="field-label" htmlFor={`job-title-${s.candidate_id}`}>
              Job title
            </label>
            <input
              id={`job-title-${s.candidate_id}`}
              className="input-field"
              required
              maxLength={200}
              value={jobTitle}
              onChange={(e) => setJobTitle(e.target.value)}
            />
          </div>
          <div className="sm:col-span-2">
            <label className="field-label" htmlFor={`employer-${s.candidate_id}`}>
              Employer
            </label>
            <input
              id={`employer-${s.candidate_id}`}
              className="input-field"
              maxLength={200}
              value={employer}
              onChange={(e) => setEmployer(e.target.value)}
            />
          </div>
          <div>
            <label className="field-label" htmlFor={`channel-${s.candidate_id}`}>
              Channel
            </label>
            <select
              id={`channel-${s.candidate_id}`}
              className="input-field"
              value={channel}
              onChange={(e) => setChannel(e.target.value as "online" | "phone" | "in_person")}
            >
              <option value="online">Online</option>
              <option value="phone">Phone</option>
              <option value="in_person">In person</option>
            </select>
          </div>
          <div className="sm:col-span-2">
            <label className="field-label" htmlFor={`opportunity-${s.candidate_id}`}>
              Opportunity ID <span className="font-normal text-secondary">(optional)</span>
            </label>
            <input
              id={`opportunity-${s.candidate_id}`}
              className="input-field font-mono"
              value={opportunityId}
              onChange={(e) => setOpportunityId(e.target.value)}
            />
          </div>
          <div className="sm:col-span-2">
            <label className="field-label" htmlFor={`job-source-${s.candidate_id}`}>
              Job source
            </label>
            <input
              id={`job-source-${s.candidate_id}`}
              className="input-field"
              maxLength={120}
              value={jobSource}
              onChange={(e) => setJobSource(e.target.value)}
            />
          </div>
          <div className="sm:col-span-2">
            <label className="field-label" htmlFor={`job-url-${s.candidate_id}`}>
              Job URL
            </label>
            <input
              id={`job-url-${s.candidate_id}`}
              type="url"
              className="input-field"
              maxLength={2000}
              value={jobUrl}
              onChange={(e) => setJobUrl(e.target.value)}
            />
          </div>
          <div className="sm:col-span-6">
            <Button type="submit" disabled={record.isPending || !jobTitle.trim()}>
              Record application
            </Button>
          </div>
        </form>
      </Card>
    </article>
  );
}

function ApplicationRow({ candidateId, app }: { candidateId: string; app: ManagedApplicationSummary }) {
  const qc = useQueryClient();
  const { toast } = useToast();
  const [stage, setStage] = useState<string>(app.stage === "applied" ? "in_review" : app.stage);

  const outcome = useMutation({
    mutationFn: () => recordManagedOutcome(candidateId, app.application_id, { stage }),
    onSuccess: (res) => {
      toast(res.recorded ? `Outcome recorded: ${outcomeLabel(res.outcome)}.` : "Outcome already recorded.", { type: "success" });
      void qc.invalidateQueries({ queryKey: ["admin-managed-queue"] });
    },
    onError: (e) => toast(`Could not record outcome: ${parseAdminError(e).message}`, { type: "error" }),
  });

  return (
    <tr>
      <td>
        <div>{app.job_title || "(untitled)"}</div>
        <div className="text-xs text-secondary">{app.employer_name || app.opportunity_id}</div>
      </td>
      <td>
        <StatusBadge size="sm" variant="neutral" label={outcomeLabel(app.stage)} />
      </td>
      <td>
        {app.outcome ? outcomeLabel(app.outcome) : "—"}
        {app.outcome_verification && <span className="ml-1 font-mono text-xs text-secondary">{app.outcome_verification}</span>}
      </td>
      <td>{app.job_source || "—"}</td>
      <td className="text-xs">
        {app.recorded_by ? (
          <>
            {app.recorded_by.type} <span className="font-mono">{app.recorded_by.id}</span>
          </>
        ) : (
          "candidate"
        )}
      </td>
      <td>
        <div className="flex items-center gap-2">
          <label className="sr-only" htmlFor={`stage-${app.application_id}`}>
            Stage for {app.job_title || app.application_id}
          </label>
          <select
            id={`stage-${app.application_id}`}
            className="input-field"
            value={stage}
            onChange={(e) => setStage(e.target.value)}
          >
            {OUTCOME_STAGES.map((s) => (
              <option key={s} value={s}>
                {outcomeLabel(s)}
              </option>
            ))}
          </select>
          <Button size="sm" variant="outline" disabled={outcome.isPending} onClick={() => outcome.mutate()}>
            Save
          </Button>
        </div>
      </td>
    </tr>
  );
}
