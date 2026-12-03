import { useEffect, useState, type FormEvent } from "react";
import { BRAND } from "@design/brand";
import { api, isPersonal, MANAGE_POSTS_URL, type Job } from "../api";
import { useWorkspace } from "../workspace";
import { navigate } from "../router";
import { useAsync } from "../useAsync";
import { errorText } from "../format";
import { ConfirmDialog, Dialog } from "../components/Dialog";
import { EmptyState, ErrorState, PageHeader, SkeletonList, useToast } from "../components/ui";

function statusText(j: Job, post: boolean): string {
  if (j.status === "closed") return "Closed";
  if (post) return "Open";
  return j.visibility === "published" ? `Open · Listed on ${BRAND.name}` : "Open · Not listed yet";
}

export function Jobs() {
  const { data, error, loading, reload } = useAsync(() => api.listJobs().then((r) => r.jobs), []);
  const [posting, setPosting] = useState(false);
  const [closing, setClosing] = useState<Job | null>(null);
  const [busy, setBusy] = useState("");
  const toast = useToast();
  const { state } = useWorkspace();
  // A personal workspace holds free job posts: they are created, changed and
  // closed on the Post a job page (the ATS refuses it here).
  const posts = state.status === "ready" && isPersonal(state.current);

  const act = async (id: string, fn: () => Promise<unknown>, done: string) => {
    setBusy(id);
    try {
      await fn();
      await reload();
      toast(done);
      return true;
    } catch (e) {
      toast(errorText(e), "error");
      return false;
    } finally {
      setBusy("");
    }
  };

  const jobs = data ?? [];
  return (
    <>
      {posts ? (
        <PageHeader
          title="Jobs"
          intro="Your free job posts. See who applied, or change a post on the Post a job page."
          action={
            <a href={MANAGE_POSTS_URL} className="btn-primary">
              Manage my posts
            </a>
          }
        />
      ) : (
        <PageHeader
          title="Jobs"
          intro={`Post a job, then list it on ${BRAND.name} job search when you are ready.`}
          action={
            <button type="button" className="btn-primary" onClick={() => setPosting(true)}>
              Post a job
            </button>
          }
        />
      )}
      {error && <ErrorState message={error} onRetry={() => void reload()} />}
      {loading && !data && <SkeletonList label="Loading jobs" />}
      {data && jobs.length === 0 && posts && (
        <EmptyState
          title="No job posts yet"
          action={
            <a href="/post-job/" className="btn-primary btn-sm">
              Post a job for free
            </a>
          }
        >
          When you post a job, the people who apply appear here.
        </EmptyState>
      )}
      {data && jobs.length === 0 && !posts && (
        <EmptyState
          title="No jobs yet"
          action={
            <button type="button" className="btn-primary btn-sm" onClick={() => setPosting(true)}>
              Post your first job
            </button>
          }
        >
          Your jobs appear here. Each one gets its own pipeline of candidates.
        </EmptyState>
      )}
      {jobs.length > 0 && (
        <ul className="flex flex-col gap-3" aria-label="Your jobs">
          {jobs.map((j) => (
            <li key={j.id} className="card p-4 sm:p-5">
              <div className="flex flex-wrap items-start justify-between gap-3">
                <div className="min-w-0">
                  <h2 className="text-lg [overflow-wrap:anywhere]">{j.title}</h2>
                  <p className="text-secondary">
                    {[j.location, statusText(j, posts)].filter(Boolean).join(" · ")}
                  </p>
                </div>
                <div className="flex flex-wrap gap-2">
                  <button type="button" className="btn-primary btn-sm" onClick={() => navigate("pipeline", j.id)}>
                    Candidates
                  </button>
                  {posts && (
                    <a href={MANAGE_POSTS_URL} className="btn-secondary btn-sm">
                      Manage this post
                    </a>
                  )}
                  {!posts &&
                    j.status !== "closed" &&
                    (j.visibility === "published" ? (
                      <button
                        type="button"
                        className="btn-secondary btn-sm"
                        disabled={busy === j.id}
                        onClick={() => void act(j.id, () => api.unpublishJob(j.id), `Removed from ${BRAND.name} job search.`)}
                      >
                        Unlist
                      </button>
                    ) : (
                      <button
                        type="button"
                        className="btn-secondary btn-sm"
                        disabled={busy === j.id}
                        onClick={() => void act(j.id, () => api.publishJob(j.id), `Listed. It now shows on ${BRAND.name} job search.`)}
                      >
                        List on {BRAND.name}
                      </button>
                    ))}
                  {!posts && j.status !== "closed" && (
                    <button type="button" className="btn-ghost btn-sm" onClick={() => setClosing(j)}>
                      Close job
                    </button>
                  )}
                </div>
              </div>
            </li>
          ))}
        </ul>
      )}

      <PostJobDialog
        open={posting && !posts}
        defaultEmployer={jobs.find((j) => j.employer_name)?.employer_name ?? ""}
        onClose={() => setPosting(false)}
        onPosted={async (job) => {
          setPosting(false);
          await reload();
          toast(`"${job.title}" is posted. Next: list it on ${BRAND.name}, or add candidates.`);
        }}
      />
      <ConfirmDialog
        open={!!closing}
        title="Close this job?"
        message={`"${closing?.title}" stops taking candidates and leaves ${BRAND.name} job search. People already in the pipeline stay.`}
        confirmLabel="Close job"
        danger
        busy={busy === closing?.id}
        onCancel={() => setClosing(null)}
        onConfirm={() => {
          const j = closing!;
          void act(j.id, () => api.closeJob(j.id), "Job closed.").then((ok) => ok && setClosing(null));
        }}
      />
    </>
  );
}

function PostJobDialog({
  open,
  onClose,
  onPosted,
  defaultEmployer,
}: {
  open: boolean;
  onClose: () => void;
  onPosted: (j: Job) => Promise<void>;
  /** The company from the last job, so it is typed once. */
  defaultEmployer: string;
}) {
  const [title, setTitle] = useState("");
  const [employer, setEmployer] = useState(defaultEmployer);
  useEffect(() => {
    if (open && !employer) setEmployer(defaultEmployer);
  }, [open, defaultEmployer]);
  const [location, setLocation] = useState("");
  const [desc, setDesc] = useState("");
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    if (!title.trim()) {
      setError("Give the job a title.");
      return;
    }
    setBusy(true);
    setError("");
    try {
      const job = await api.createJob(title.trim(), desc.trim(), location.trim(), employer.trim());
      setTitle("");
      setLocation("");
      setDesc("");
      await onPosted(job);
    } catch (err) {
      setError(errorText(err));
    } finally {
      setBusy(false);
    }
  };

  return (
    <Dialog
      open={open}
      title="Post a job"
      onClose={onClose}
      sheet
      footer={
        <>
          <button type="button" className="btn-secondary" onClick={onClose}>
            Cancel
          </button>
          <button type="submit" form="post-job" className="btn-primary" disabled={busy} aria-busy={busy || undefined}>
            {busy ? "Posting…" : "Post job"}
          </button>
        </>
      }
    >
      <form id="post-job" onSubmit={(e) => void submit(e)} className="flex flex-col gap-4" noValidate>
        <div>
          <label htmlFor="job-title" className="field-label">
            Job title
          </label>
          <input
            id="job-title"
            className="input-field"
            value={title}
            onChange={(e) => setTitle(e.target.value)}
            placeholder="For example: Accounts assistant"
            aria-invalid={error && !title.trim() ? true : undefined}
            aria-describedby={error ? "job-error" : undefined}
            data-autofocus
            required
          />
        </div>
        <div>
          <label htmlFor="job-employer" className="field-label">
            Company name
          </label>
          <input
            id="job-employer"
            className="input-field"
            value={employer}
            onChange={(e) => setEmployer(e.target.value)}
            placeholder="As candidates should see it"
            autoComplete="organization"
          />
        </div>
        <div>
          <label htmlFor="job-location" className="field-label">
            Where
          </label>
          <input
            id="job-location"
            className="input-field"
            value={location}
            onChange={(e) => setLocation(e.target.value)}
            placeholder="For example: Nairobi, or Remote"
          />
        </div>
        <div>
          <label htmlFor="job-desc" className="field-label">
            What the work is
          </label>
          <textarea
            id="job-desc"
            className="input-field min-h-[8rem]"
            value={desc}
            onChange={(e) => setDesc(e.target.value)}
            placeholder="A few lines on the role, what they will do and what they need."
          />
          <p className="field-hint">The job starts unlisted. You choose when it shows on {BRAND.name}.</p>
        </div>
        {error && (
          <p id="job-error" role="alert" className="field-error">
            {error}
          </p>
        )}
      </form>
    </Dialog>
  );
}
