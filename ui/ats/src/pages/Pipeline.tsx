import { useEffect, useMemo, useState, type FormEvent } from "react";
import { BRAND } from "@design/brand";
import { api, isPersonal, MANAGE_POSTS_URL, NEXT_STAGE, type Application, type Job, type Slot } from "../api";
import { useWorkspace } from "../workspace";
import { navigate } from "../router";
import { useAsync } from "../useAsync";
import { applicantName, candidateName, errorText, sourceLabel, stageLabel, when } from "../format";
import { ConfirmDialog, Dialog } from "../components/Dialog";
import { ApplicantWorkDialog } from "../components/ApplicantWork";
import { EmptyState, ErrorState, PageHeader, SkeletonList, useToast } from "../components/ui";

const STAGES = ["applied", "screen", "interview", "offer", "hired", "rejected"] as const;

type Pending =
  | { kind: "reject"; app: Application }
  | { kind: "hire"; app: Application }
  | null;

export function Pipeline({ jobId }: { jobId: string }) {
  const jobsQ = useAsync(() => api.listJobs().then((r) => r.jobs), []);
  const jobs = jobsQ.data ?? [];
  const selected = jobs.find((j) => j.id === jobId) ?? jobs.find((j) => j.status !== "closed") ?? jobs[0];
  const { state } = useWorkspace();
  const posts = state.status === "ready" && isPersonal(state.current);

  // Keep the URL on the job being shown so reload lands in the same place.
  useEffect(() => {
    if (selected && selected.id !== jobId) navigate("pipeline", selected.id, true);
  }, [selected, jobId]);

  return (
    <>
      <PageHeader title="Pipeline" intro="Candidates for each job, from first look to hired." />
      {jobsQ.error && <ErrorState message={jobsQ.error} onRetry={() => void jobsQ.reload()} />}
      {jobsQ.loading && !jobsQ.data && <SkeletonList label="Loading jobs" />}
      {jobsQ.data && jobs.length === 0 && posts && (
        <EmptyState
          title="Post a job to see applicants"
          action={
            <a href="/post-job/" className="btn-primary btn-sm">
              Post a job for free
            </a>
          }
        >
          The people who apply to your job posts appear here.
        </EmptyState>
      )}
      {jobsQ.data && jobs.length === 0 && !posts && (
        <EmptyState
          title="Post a job to start a pipeline"
          action={
            <button type="button" className="btn-primary btn-sm" onClick={() => navigate("jobs")}>
              Go to Jobs
            </button>
          }
        >
          Every job gets its own list of candidates here.
        </EmptyState>
      )}
      {selected && (
        <div className="grid gap-6 xl:grid-cols-[16rem_minmax(0,1fr)]">
          <div>
            {/* Phones and tablets: a select. Wide screens: a list. */}
            <label htmlFor="job-pick" className="field-label xl:sr-only">
              Job
            </label>
            <select
              id="job-pick"
              className="input-field xl:hidden"
              value={selected.id}
              onChange={(e) => navigate("pipeline", e.target.value)}
            >
              {jobs.map((j) => (
                <option key={j.id} value={j.id}>
                  {j.title}
                  {j.status === "closed" ? " (closed)" : ""}
                </option>
              ))}
            </select>
            <ul className="hidden flex-col gap-1 xl:flex" aria-label="Jobs">
              {jobs.map((j) => (
                <li key={j.id}>
                  <a
                    href={`?job=${encodeURIComponent(j.id)}`}
                    onClick={(e) => {
                      e.preventDefault();
                      navigate("pipeline", j.id);
                    }}
                    aria-current={j.id === selected.id ? "true" : undefined}
                    className={`block rounded-lg px-3 py-2.5 ${
                      j.id === selected.id ? "bg-brand-soft font-semibold text-brand-ink" : "hover:bg-surface-muted"
                    }`}
                  >
                    <span className="block [overflow-wrap:anywhere]">{j.title}</span>
                    <span className="block text-sm text-secondary">{j.status === "closed" ? "Closed" : j.location || "Open"}</span>
                  </a>
                </li>
              ))}
            </ul>
          </div>
          <JobPipeline key={selected.id} job={selected} post={posts} />
        </div>
      )}
    </>
  );
}

/** post: a free job post (personal workspace), changed on the Post a job page. */
function JobPipeline({ job, post }: { job: Job; post: boolean }) {
  const appsQ = useAsync(() => api.listApplications(job.id).then((r) => r.applications), [job.id]);
  const talentQ = useAsync(() => api.listTalent(job.id).then((r) => r.talent).catch(() => []), [job.id]);
  const [stage, setStage] = useState<string>("all");
  const [pending, setPending] = useState<Pending>(null);
  const [busy, setBusy] = useState("");
  const [adding, setAdding] = useState(false);
  const [summary, setSummary] = useState<{ name: string; text: string } | null>(null);
  const [booking, setBooking] = useState<{ id: string; slots: Slot[]; name: string } | null>(null);
  const [work, setWork] = useState<{ id: string; name: string } | null>(null);
  const toast = useToast();

  const apps = appsQ.data ?? [];
  const counts = useMemo(() => {
    const c: Record<string, number> = {};
    for (const a of apps) c[a.stage] = (c[a.stage] ?? 0) + 1;
    return c;
  }, [apps]);
  const shown = stage === "all" ? apps : apps.filter((a) => a.stage === stage);
  const inPipeline = new Set(apps.map((a) => a.profile_id));
  const suggestions = (talentQ.data ?? []).filter((t) => !inPipeline.has(t.profile_id)).slice(0, 5);

  const act = async (key: string, fn: () => Promise<unknown>, done: string) => {
    setBusy(key);
    try {
      await fn();
      await appsQ.reload();
      if (done) toast(done);
      return true;
    } catch (e) {
      toast(errorText(e), "error");
      return false;
    } finally {
      setBusy("");
    }
  };

  const advance = (a: Application) => {
    const next = NEXT_STAGE[a.stage];
    if (!next) return;
    if (next === "hired") setPending({ kind: "hire", app: a });
    else void act(a.id, () => api.advance(a.id, next), `${applicantName(a)} moved to ${stageLabel(next)}.`);
  };

  const schedule = (a: Application) =>
    void act(
      a.id,
      async () => {
        const iv = await api.proposeInterview(a.id, 30);
        const s = await api.listSlots(iv.id);
        setBooking({ id: iv.id, slots: s.slots || [], name: applicantName(a) });
      },
      "",
    );

  return (
    <section aria-labelledby="job-h" className="min-w-0">
      <div className="rounded-xl bg-surface-muted p-5">
        <h2 id="job-h" className="text-2xl [overflow-wrap:anywhere]">
          {job.title}
        </h2>
        <p className="mt-1 line-clamp-3 text-secondary">{job.description || "No description yet."}</p>
        {post && (
          <a href={MANAGE_POSTS_URL} className="btn-secondary btn-sm mt-3">
            Manage this post
          </a>
        )}
      </div>

      <div className="mt-5 flex flex-wrap items-center justify-between gap-3">
        <div className="flex flex-wrap gap-2" role="group" aria-label="Filter by stage">
          {["all", ...STAGES].map((s) => (
            <button
              key={s}
              type="button"
              className="chip"
              aria-pressed={stage === s}
              onClick={() => setStage(s)}
            >
              {s === "all" ? "All" : stageLabel(s)}
              <span className="tabular-nums opacity-80">{s === "all" ? apps.length : counts[s] ?? 0}</span>
            </button>
          ))}
        </div>
        <button type="button" className="btn-secondary btn-sm" onClick={() => setAdding(true)}>
          Add a candidate
        </button>
      </div>

      <div className="mt-5">
        {appsQ.error && <ErrorState message={appsQ.error} onRetry={() => void appsQ.reload()} />}
        {appsQ.loading && !appsQ.data && <SkeletonList label="Loading candidates" />}
        {appsQ.data && shown.length === 0 && (
          <EmptyState title={stage === "all" ? "No candidates yet" : `No one at ${stageLabel(stage)}`}>
            {stage === "all"
              ? post
                ? "When people apply to this post, they appear here. We will let you know."
                : `Add a suggested candidate below, or list the job on ${BRAND.name} so people can apply.`
              : "Pick another stage to see the rest of the pipeline."}
          </EmptyState>
        )}
        {shown.length > 0 && (
          <ul className="flex flex-col gap-3" aria-label="Candidates">
            {shown.map((a) => {
              const name = applicantName(a);
              const next = a.status === "active" ? NEXT_STAGE[a.stage] : undefined;
              const open = a.status === "active" && a.stage !== "hired" && a.stage !== "rejected";
              return (
                <li key={a.id} className="card p-4 sm:p-5" data-testid="candidate">
                  <div className="flex flex-wrap items-start justify-between gap-2">
                    <div className="min-w-0">
                      <h3 className="text-lg">{name}</h3>
                      <p className="text-sm text-secondary">{sourceLabel(a.source)}</p>
                    </div>
                    <span className={a.stage === "rejected" ? "tag-danger" : a.stage === "hired" ? "tag-brand" : "tag"}>
                      {stageLabel(a.stage)}
                    </span>
                  </div>
                  {a.cover_note && (
                    <blockquote className="mt-2 border-l-2 border-brand pl-3 text-secondary" data-testid="cover-note">
                      {a.cover_note}
                    </blockquote>
                  )}
                  {a.consent_at && !a.applicant_deleted && (
                    <p className="mt-1 text-xs text-secondary">
                      Shared their profile with you on {when(a.consent_at)}
                    </p>
                  )}
                  {a.applicant_deleted && (
                    <p className="mt-2 text-sm text-secondary" data-testid="applicant-deleted">
                      They deleted their {BRAND.name} account, so their details and message are no longer shown.
                    </p>
                  )}
                  {a.summary && <p className="mt-2 line-clamp-2 text-secondary">{a.summary}</p>}
                  <div className="mt-4 flex flex-wrap gap-2">
                    {next && (
                      <button type="button" className="btn-primary btn-sm" disabled={busy === a.id} onClick={() => advance(a)}>
                        {next === "hired" ? "Hire" : `Move to ${stageLabel(next)}`}
                      </button>
                    )}
                    {open && (
                      <button type="button" className="btn-secondary btn-sm" disabled={busy === a.id} onClick={() => schedule(a)}>
                        Schedule interview
                      </button>
                    )}
                    {!a.applicant_deleted && (
                      <button
                        type="button"
                        className="btn-secondary btn-sm"
                        disabled={busy === a.id}
                        onClick={() =>
                          void act(
                            a.id,
                            async () => setSummary({ name, text: (await api.screenSummary(a.id)).summary }),
                            "",
                          )
                        }
                      >
                        Summarise CV
                      </button>
                    )}
                    {a.consent_at && !a.applicant_deleted && (
                      <button type="button" className="btn-secondary btn-sm" onClick={() => setWork({ id: a.id, name })}>
                        Their work
                      </button>
                    )}
                    {open && (
                      <button type="button" className="btn-ghost btn-sm text-danger-ink" disabled={busy === a.id} onClick={() => setPending({ kind: "reject", app: a })}>
                        Reject
                      </button>
                    )}
                  </div>
                </li>
              );
            })}
          </ul>
        )}
      </div>

      <section className="mt-10" aria-labelledby="suggest-h">
        <h2 id="suggest-h" className="text-xl">
          Suggested from {BRAND.name}
        </h2>
        <p className="mt-1 text-secondary">People whose profiles match this job, best fit first.</p>
        <div className="mt-4">
          {talentQ.loading && !talentQ.data && <SkeletonList rows={2} label="Loading suggestions" />}
          {talentQ.data && suggestions.length === 0 && (
            <EmptyState title="No suggestions yet">
              Suggestions appear as people with matching profiles join {BRAND.name}. A clear title and description help.
            </EmptyState>
          )}
          {suggestions.length > 0 && (
            <ul className="flex flex-col gap-3">
              {suggestions.map((t) => (
                <li key={t.profile_id} className="card flex flex-wrap items-center justify-between gap-3 p-4 sm:p-5">
                  <div className="min-w-0">
                    <h3 className="text-lg">{candidateName(t.profile_id)}</h3>
                    <p className="text-sm text-secondary">
                      {t.score != null ? `${Math.round(t.score * 100)}% fit` : "Good fit"}
                      {t.summary ? ` · ${t.summary}` : ""}
                    </p>
                  </div>
                  <button
                    type="button"
                    className="btn-secondary btn-sm"
                    disabled={busy === t.profile_id}
                    onClick={() =>
                      void act(t.profile_id, () => api.addTalent(job.id, t), `${candidateName(t.profile_id)} added to the pipeline.`)
                    }
                  >
                    Add to pipeline
                  </button>
                </li>
              ))}
            </ul>
          )}
        </div>
      </section>

      <ConfirmDialog
        open={pending?.kind === "reject"}
        title={`Reject ${pending ? applicantName(pending.app) : ""}?`}
        message="They leave this job's pipeline. You cannot undo this here."
        confirmLabel="Reject"
        danger
        busy={!!pending && busy === pending.app.id}
        onCancel={() => setPending(null)}
        onConfirm={() => {
          const a = pending!.app;
          void act(a.id, () => api.advance(a.id, "rejected"), `${applicantName(a)} rejected.`).then((ok) => ok && setPending(null));
        }}
      />
      <ConfirmDialog
        open={pending?.kind === "hire"}
        title={`Hire ${pending ? applicantName(pending.app) : ""}?`}
        message={`This marks them as hired for ${job.title}.`}
        confirmLabel="Hire"
        busy={!!pending && busy === pending.app.id}
        onCancel={() => setPending(null)}
        onConfirm={() => {
          const a = pending!.app;
          void act(a.id, () => api.hire(a.id), `${applicantName(a)} hired.`).then((ok) => ok && setPending(null));
        }}
      />
      <AddCandidateDialog
        open={adding}
        job={job}
        onClose={() => setAdding(false)}
        onAdded={async () => {
          setAdding(false);
          await appsQ.reload();
          toast("Candidate added.");
        }}
      />
      <Dialog open={!!summary} title={`CV summary: ${summary?.name ?? ""}`} onClose={() => setSummary(null)}>
        <p className="whitespace-pre-wrap pb-4 text-main">{summary?.text}</p>
      </Dialog>
      <ApplicantWorkDialog applicationId={work?.id ?? null} name={work?.name ?? ""} onClose={() => setWork(null)} />
      <SlotDialog
        booking={booking}
        onClose={() => setBooking(null)}
        onBooked={() => {
          setBooking(null);
          toast("Interview booked. We sent the invite.");
        }}
      />
    </section>
  );
}

function AddCandidateDialog({
  open,
  job,
  onClose,
  onAdded,
}: {
  open: boolean;
  job: Job;
  onClose: () => void;
  onAdded: () => Promise<void>;
}) {
  const [pid, setPid] = useState("");
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const submit = async (e: FormEvent) => {
    e.preventDefault();
    if (!pid.trim()) {
      setError("Enter the candidate's profile ID.");
      return;
    }
    setBusy(true);
    setError("");
    try {
      await api.createApplication(job.id, pid.trim());
      setPid("");
      await onAdded();
    } catch (err) {
      setError(errorText(err));
    } finally {
      setBusy(false);
    }
  };
  return (
    <Dialog
      open={open}
      title="Add a candidate"
      onClose={onClose}
      footer={
        <>
          <button type="button" className="btn-secondary" onClick={onClose}>
            Cancel
          </button>
          <button type="submit" form="add-cand" className="btn-primary" disabled={busy} aria-busy={busy || undefined}>
            {busy ? "Adding…" : "Add to pipeline"}
          </button>
        </>
      }
    >
      <form id="add-cand" onSubmit={(e) => void submit(e)} noValidate>
        <label htmlFor="cand-id" className="field-label">
          Candidate profile ID
        </label>
        <input
          id="cand-id"
          className="input-field"
          value={pid}
          onChange={(e) => setPid(e.target.value)}
          aria-invalid={error ? true : undefined}
          aria-describedby="cand-hint"
          autoComplete="off"
          data-autofocus
        />
        <p id="cand-hint" className="field-hint">
          For someone who reached you outside {BRAND.hireName}. Suggested candidates can be added with one tap instead.
        </p>
        {error && (
          <p role="alert" className="field-error">
            {error}
          </p>
        )}
      </form>
    </Dialog>
  );
}

export function SlotDialog({
  booking,
  onClose,
  onBooked,
  audience = "employer",
}: {
  /** applicationId is set on the candidate side (their own application). */
  booking: { id: string; slots: Slot[]; name: string; applicationId?: string } | null;
  onClose: () => void;
  onBooked: () => void;
  /** Who is picking: the employer sets hours; a candidate can only wait for new times. */
  audience?: "employer" | "candidate";
}) {
  const [busy, setBusy] = useState("");
  const [error, setError] = useState("");
  const pick = async (s: Slot) => {
    if (!booking) return;
    setBusy(s.start);
    setError("");
    try {
      if (audience === "candidate" && booking.applicationId) {
        await api.bookMyInterview(booking.applicationId, booking.id, s.start, s.end);
      } else {
        await api.bookInterview(booking.id, s.start, s.end);
      }
      onBooked();
    } catch (e) {
      setError(errorText(e));
    } finally {
      setBusy("");
    }
  };
  return (
    <Dialog open={!!booking} title={`Pick a time with ${booking?.name ?? ""}`} onClose={onClose} sheet>
      {booking && booking.slots.length === 0 ? (
        audience === "candidate" ? (
          <EmptyState
            title="No times open yet"
            action={
              <button type="button" className="btn-secondary btn-sm" onClick={onClose}>
                Close
              </button>
            }
          >
            The employer has no open interview times right now. Check back later, or wait for them to
            contact you.
          </EmptyState>
        ) : (
          <EmptyState
            title="No free times"
            action={
              <button type="button" className="btn-primary btn-sm" onClick={() => navigate("settings")}>
                Set your hours
              </button>
            }
          >
            Set the hours you can interview in Settings, then try again.
          </EmptyState>
        )
      ) : (
        <ul className="grid grid-cols-1 gap-2 pb-4 sm:grid-cols-2">
          {booking?.slots.slice(0, 12).map((s) => (
            <li key={s.start}>
              <button
                type="button"
                className="btn-secondary w-full justify-start"
                disabled={!!busy}
                aria-busy={busy === s.start || undefined}
                onClick={() => void pick(s)}
              >
                {when(s.start)}
              </button>
            </li>
          ))}
        </ul>
      )}
      {error && (
        <p role="alert" className="field-error pb-4">
          {error}
        </p>
      )}
    </Dialog>
  );
}
