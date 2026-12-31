import { useCallback, useEffect, useMemo, useState, type FormEvent } from 'react';
import { setApplicationStage } from '@/api/candidates';
import {
  TRACKER_CHANNELS,
  TRACKER_STAGES,
  addTrackerNote,
  addTrackerReminder,
  confirmTrackerApplication,
  createExternalApplication,
  deleteTrackerNote,
  deleteTrackerReminder,
  fetchTrackerApplications,
  fetchTrackerDetail,
  patchTrackerApplication,
  updateTrackerReminder,
  type TrackerApplication,
  type TrackerDetail,
  type TrackerSource,
  type TrackerStage,
} from '@/api/applications';
import { Button } from '@/components/ui/Button';
import { Badge } from '@/components/ui/Badge';
import { Field } from '@/components/ui/Field';
import { useToast } from '@/hooks/useToast';
import { safeExternalUrl } from '@/utils/listing';
import {
  isChannel,
  migrateLocalStages,
  stageLabel as legacyStageLabel,
  type ApplicationStage,
  type ApplyChannel,
} from '@/utils/applicationStages';

/** Moves stages older versions kept in this browser to the server, once. */
let migration: Promise<void> | null = null;
function migrateOnce(): Promise<void> {
  migration ??= migrateLocalStages((id, stage) =>
    setApplicationStage(id, { stage, if_unset: true })
  ).catch(() => undefined);
  return migration;
}

function trackerStageLabel(stage: string): string {
  if (!stage) return 'Opened — not confirmed';
  return (
    TRACKER_STAGES.find((s) => s.id === stage)?.label ?? legacyStageLabel(stage as ApplicationStage)
  );
}

function formatDate(iso?: string): string {
  if (!iso) return '';
  const t = Date.parse(iso);
  if (!Number.isFinite(t)) return '';
  return new Date(t).toLocaleDateString('en-GB', {
    day: 'numeric',
    month: 'short',
    year: 'numeric',
  });
}

function provenanceLabel(app: TrackerApplication): string {
  if (!app.submission_confirmed) return 'Opened, not confirmed';
  switch (app.provenance) {
    case 'stawi_hire_platform':
      return 'Updated through Stawi Hire';
    case 'candidate_update':
      return 'Corrected by you';
    case 'candidate':
      return 'Confirmed by you';
    default:
      return 'Your update';
  }
}

function sourceVariant(source: TrackerSource): 'info' | 'neutral' {
  return source === 'stawi_hire' ? 'info' : 'neutral';
}

function replaceItem(
  items: TrackerApplication[],
  updated: TrackerApplication
): TrackerApplication[] {
  const i = items.findIndex((x) => x.application_id === updated.application_id);
  if (i < 0) return [updated, ...items];
  const next = [...items];
  next[i] = updated;
  return next;
}

/**
 * Unified Stawi CV application tracker: Stawi Hire and External
 * applications appear in one list with source labels, provenance, stage
 * correction and explicit external submission confirmation.
 */
export function ApplicationsPanel() {
  const { push: toast } = useToast();
  const [items, setItems] = useState<TrackerApplication[]>([]);
  const [loading, setLoading] = useState(true);
  const [hasError, setHasError] = useState(false);
  const [sourceFilter, setSourceFilter] = useState<'all' | TrackerSource>('all');
  const [saving, setSaving] = useState<Set<string>>(new Set());
  const [expanded, setExpanded] = useState<string | null>(null);
  const updateItem = useCallback((updated: TrackerApplication) => {
    setItems((prev) => replaceItem(prev, updated));
  }, []);

  const load = useCallback(async () => {
    setLoading(true);
    setHasError(false);
    try {
      await migrateOnce();
      const list = await fetchTrackerApplications();
      setItems(list);
    } catch {
      setHasError(true);
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    void load();
  }, [load]);

  const counts = useMemo(
    () => ({
      all: items.length,
      stawi_hire: items.filter((a) => a.source === 'stawi_hire').length,
      external: items.filter((a) => a.source === 'external').length,
    }),
    [items]
  );
  const visible = useMemo(
    () => (sourceFilter === 'all' ? items : items.filter((a) => a.source === sourceFilter)),
    [items, sourceFilter]
  );

  const withSaving = async (id: string, fn: () => Promise<void>) => {
    setSaving((prev) => new Set(prev).add(id));
    try {
      await fn();
    } finally {
      setSaving((prev) => {
        const next = new Set(prev);
        next.delete(id);
        return next;
      });
    }
  };

  const saveStage = (app: TrackerApplication, stage: TrackerStage) =>
    withSaving(app.application_id, async () => {
      if (!stage || stage === app.stage) return;
      const before = app.stage;
      setItems((prev) =>
        prev.map((x) => (x.application_id === app.application_id ? { ...x, stage } : x))
      );
      try {
        const updated = await patchTrackerApplication(app.application_id, { stage });
        setItems((prev) => replaceItem(prev, updated));
        toast(`Moved to ${trackerStageLabel(stage)}.`, 'success');
      } catch {
        setItems((prev) =>
          prev.map((x) => (x.application_id === app.application_id ? { ...x, stage: before } : x))
        );
        toast('Could not save that. Check your connection and try again.', 'error');
      }
    });

  const saveChannel = (app: TrackerApplication, channel: string) =>
    withSaving(app.application_id, async () => {
      const before = app.channel ?? '';
      if (channel === before) return;
      setItems((prev) =>
        prev.map((x) => (x.application_id === app.application_id ? { ...x, channel } : x))
      );
      try {
        const updated = await patchTrackerApplication(app.application_id, { channel });
        setItems((prev) => replaceItem(prev, updated));
        toast('Saved how you applied.', 'success');
      } catch {
        setItems((prev) =>
          prev.map((x) => (x.application_id === app.application_id ? { ...x, channel: before } : x))
        );
        toast('Could not save that. Check your connection and try again.', 'error');
      }
    });

  const confirmSubmission = (app: TrackerApplication) =>
    withSaving(app.application_id, async () => {
      try {
        const updated = await confirmTrackerApplication(app.application_id);
        setItems((prev) => replaceItem(prev, updated));
        toast('Marked as submitted.', 'success');
      } catch {
        toast('Could not confirm that application. Try again.', 'error');
      }
    });

  return (
    <div
      className="space-y-6"
      data-testid="site-applications"
      data-testid-tracker="applications-tracker"
    >
      <div>
        <h2 className="text-lg font-semibold text-main">Application pipeline</h2>
        <p className="mt-1 text-sm text-secondary">
          {items.length} application{items.length === 1 ? '' : 's'} in one place. Stawi Hire and
          external applications are labelled by where they came from.
        </p>
      </div>

      <AddExternalForm
        onCreated={(created) => {
          setItems((prev) => replaceItem(prev, created));
          toast(
            created.submission_confirmed
              ? 'External application added.'
              : 'External application saved as opened — confirm once submitted.',
            'success'
          );
        }}
      />

      {loading ? (
        <div className="space-y-3" aria-busy="true">
          {[1, 2, 3].map((i) => (
            <div key={i} className="animate-pulse rounded-lg border border-muted bg-surface p-4">
              <div className="h-4 w-3/4 rounded bg-surface-hover" />
            </div>
          ))}
        </div>
      ) : hasError ? (
        <div
          role="alert"
          className="rounded-md border border-warning/30 bg-warning-soft p-4 text-sm text-warning-ink"
        >
          We could not load your applications just now. Check your connection and try again.
          <div className="mt-3">
            <Button size="sm" variant="secondary" onClick={() => void load()}>
              Try again
            </Button>
          </div>
        </div>
      ) : (
        <>
          <div className="flex flex-wrap gap-2" role="tablist" aria-label="Application source">
            {(
              [
                ['all', 'All'],
                ['stawi_hire', 'Stawi Hire'],
                ['external', 'External'],
              ] as const
            ).map(([id, label]) => (
              <button
                key={id}
                type="button"
                role="tab"
                aria-selected={sourceFilter === id}
                onClick={() => setSourceFilter(id)}
                className={`rounded-full px-3 py-1.5 text-sm font-medium ${
                  sourceFilter === id
                    ? 'bg-brand text-on-brand'
                    : 'bg-surface-muted text-secondary hover:bg-surface-hover'
                }`}
              >
                {label} ({counts[id]})
              </button>
            ))}
          </div>

          {visible.length === 0 ? (
            <div className="rounded-lg border border-muted bg-surface p-8 text-center">
              <h3 className="text-base font-semibold text-main">
                {items.length === 0 ? 'No applications yet' : 'No applications in this source'}
              </h3>
              <p className="mt-2 text-sm text-secondary">
                {items.length === 0
                  ? 'Apply on Stawi CV or add an external job you applied to above, and track every step here.'
                  : 'Try another source filter or add an external application above.'}
              </p>
            </div>
          ) : (
            <ul className="flex flex-col gap-3" data-testid="tracker-list">
              {visible.map((app) => {
                const busy = saving.has(app.application_id);
                const title = app.job_title || 'Untitled job';
                const url = safeExternalUrl(app.job_url);
                const stageControlId = `tracker-stage-${app.application_id}`;
                const channelControlId = `tracker-channel-${app.application_id}`;
                return (
                  <li
                    key={app.application_id}
                    className="rounded-lg border border-muted bg-surface p-4 shadow-sm"
                    data-testid="application-item"
                    data-source={app.source}
                  >
                    <div className="flex flex-wrap items-start justify-between gap-3">
                      <div className="min-w-0">
                        <div className="flex flex-wrap items-center gap-2">
                          <Badge variant={sourceVariant(app.source)} data-testid="tracker-source">
                            {app.source_label ||
                              (app.source === 'stawi_hire' ? 'Stawi Hire' : 'External')}
                          </Badge>
                          {!app.submission_confirmed && (
                            <Badge variant="warning" data-testid="submission-state">
                              Opened — not confirmed submitted
                            </Badge>
                          )}
                          {app.submission_confirmed && (
                            <Badge variant="success" data-testid="submission-state">
                              Sent
                            </Badge>
                          )}
                          {app.outcome_verification === 'platform_confirmed' && (
                            <Badge variant="info">Confirmed by Stawi Hire</Badge>
                          )}
                        </div>
                        <h3 className="mt-2 break-words text-base font-semibold text-main">
                          {title}
                        </h3>
                        {app.employer && <p className="text-sm text-secondary">{app.employer}</p>}
                        <p className="mt-1 text-xs text-secondary">
                          {app.submission_confirmed && app.applied_at
                            ? `Applied ${formatDate(app.applied_at)}`
                            : `Opened ${formatDate(app.opened_at)}`}
                          {' · '}Updated {formatDate(app.last_update_at)}
                          {app.last_employer_event_at
                            ? ` · Stawi Hire update ${formatDate(app.last_employer_event_at)}`
                            : ''}
                        </p>
                        <p className="mt-1 text-xs text-secondary">
                          {provenanceLabel(app)}
                          {app.job_source ? ` · Found on ${app.job_source}` : ''}
                          {app.job_url ? ` · ${app.job_url}` : ''}
                        </p>
                        <div className="mt-2 flex flex-wrap items-center gap-3">
                          {url && (
                            <a
                              href={url}
                              target="_blank"
                              rel="noopener noreferrer"
                              className="text-sm font-medium text-brand-ink hover:underline"
                            >
                              View job
                            </a>
                          )}
                          <button
                            type="button"
                            className="text-sm font-medium text-brand-ink hover:underline"
                            aria-expanded={expanded === app.application_id}
                            onClick={() =>
                              setExpanded((cur) =>
                                cur === app.application_id ? null : app.application_id
                              )
                            }
                          >
                            {expanded === app.application_id ? 'Hide details' : 'Details'}
                          </button>
                        </div>
                      </div>

                      {!app.submission_confirmed && (
                        <Button
                          type="button"
                          size="sm"
                          onClick={() => void confirmSubmission(app)}
                          loading={busy}
                        >
                          I submitted this application
                        </Button>
                      )}
                    </div>

                    <div className="mt-4 grid grid-cols-1 gap-3 border-t border-muted pt-3 sm:grid-cols-2">
                      <label className="flex flex-col gap-1 text-xs font-medium text-secondary">
                        Where it stands
                        <select
                          id={stageControlId}
                          aria-label={`Where it stands: ${title}`}
                          className="min-h-[44px] w-full rounded-md border border-muted bg-surface px-2 text-sm text-main focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus focus-visible:ring-offset-2 focus-visible:ring-offset-page"
                          value={app.stage || ''}
                          disabled={busy || !app.submission_confirmed}
                          onChange={(e) => void saveStage(app, e.target.value as TrackerStage)}
                        >
                          {!app.stage && <option value="">Not confirmed</option>}
                          {TRACKER_STAGES.map((s) => (
                            <option key={s.id} value={s.id}>
                              {s.label}
                            </option>
                          ))}
                        </select>
                        {!app.submission_confirmed && (
                          <span className="text-xs text-secondary">
                            Confirm you submitted it before setting a stage.
                          </span>
                        )}
                      </label>
                      <label className="flex flex-col gap-1 text-xs font-medium text-secondary">
                        How you applied
                        <select
                          id={channelControlId}
                          aria-label={`How you applied: ${title}`}
                          className="min-h-[44px] w-full rounded-md border border-muted bg-surface px-2 text-sm text-main focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus focus-visible:ring-offset-2 focus-visible:ring-offset-page"
                          value={isChannel(app.channel) ? app.channel : ''}
                          disabled={busy || !app.submission_confirmed}
                          onChange={(e) => void saveChannel(app, e.target.value as ApplyChannel)}
                        >
                          <option value="">Choose…</option>
                          {TRACKER_CHANNELS.map((c) => (
                            <option key={c.id} value={c.id}>
                              {c.label}
                            </option>
                          ))}
                        </select>
                      </label>
                    </div>

                    {expanded === app.application_id && (
                      <ApplicationDetail
                        key={app.application_id}
                        app={app}
                        onApplicationChange={updateItem}
                      />
                    )}
                  </li>
                );
              })}
            </ul>
          )}
        </>
      )}
    </div>
  );
}

function AddExternalForm({ onCreated }: { onCreated: (app: TrackerApplication) => void }) {
  const [jobTitle, setJobTitle] = useState('');
  const [employer, setEmployer] = useState('');
  const [jobUrl, setJobUrl] = useState('');
  const [jobSource, setJobSource] = useState('');
  const [submitted, setSubmitted] = useState(false);
  const [stage, setStage] = useState<TrackerStage>('applied');
  const [adding, setAdding] = useState(false);
  const [error, setError] = useState('');
  const { push: toast } = useToast();

  async function submit(e: FormEvent) {
    e.preventDefault();
    setError('');
    if (!jobTitle.trim()) {
      setError('Add the job title.');
      return;
    }
    setAdding(true);
    try {
      const created = await createExternalApplication({
        job_title: jobTitle.trim(),
        employer: employer.trim(),
        job_url: jobUrl.trim(),
        job_source: jobSource.trim(),
        confirmed: submitted,
        ...(submitted ? { stage } : {}),
      });
      onCreated(created);
      setJobTitle('');
      setEmployer('');
      setJobUrl('');
      setJobSource('');
      setSubmitted(false);
      setStage('applied');
    } catch {
      setError('Could not add that application. Check the fields and try again.');
      toast('Could not add that application. Try again.', 'error');
    } finally {
      setAdding(false);
    }
  }

  return (
    <section
      aria-labelledby="add-external-heading"
      className="rounded-lg border border-muted bg-surface p-4"
      data-testid="add-external-form"
    >
      <h3 id="add-external-heading" className="text-base font-semibold text-main">
        Add an external application
      </h3>
      <p className="mt-1 text-sm text-secondary">
        Track a job you applied to outside Stawi CV. You can mark it as opened first and confirm
        after you send it.
      </p>
      <form
        className="mt-4 grid grid-cols-1 gap-3 sm:grid-cols-2"
        onSubmit={(e) => void submit(e)}
        noValidate
      >
        <Field label="Job title">
          {(id) => (
            <input
              id={id}
              className="input"
              value={jobTitle}
              onChange={(e) => setJobTitle(e.target.value)}
              maxLength={200}
              placeholder="e.g. Operations Supervisor"
            />
          )}
        </Field>
        <Field label="Employer">
          {(id) => (
            <input
              id={id}
              className="input"
              value={employer}
              onChange={(e) => setEmployer(e.target.value)}
              maxLength={200}
              placeholder="Company name"
            />
          )}
        </Field>
        <Field label="Job link">
          {(id) => (
            <input
              id={id}
              className="input"
              type="url"
              value={jobUrl}
              onChange={(e) => setJobUrl(e.target.value)}
              placeholder="https://"
            />
          )}
        </Field>
        <Field label="Where you found it">
          {(id) => (
            <input
              id={id}
              className="input"
              value={jobSource}
              onChange={(e) => setJobSource(e.target.value)}
              maxLength={120}
              placeholder="e.g. LinkedIn, company site"
            />
          )}
        </Field>
        <Field label="Have you submitted it?">
          {(id) => (
            <select
              id={id}
              className="input min-h-[44px]"
              value={submitted ? 'submitted' : 'opened'}
              onChange={(e) => setSubmitted(e.target.value === 'submitted')}
            >
              <option value="opened">Opened — not submitted yet</option>
              <option value="submitted">Submitted — confirmed</option>
            </select>
          )}
        </Field>
        {submitted && (
          <Field label="Stage">
            {(id) => (
              <select
                id={id}
                className="input min-h-[44px]"
                value={stage}
                onChange={(e) => setStage(e.target.value as TrackerStage)}
              >
                {TRACKER_STAGES.map((s) => (
                  <option key={s.id} value={s.id}>
                    {s.label}
                  </option>
                ))}
              </select>
            )}
          </Field>
        )}
        {error && (
          <p role="alert" className="field-error sm:col-span-2">
            {error}
          </p>
        )}
        <div className="sm:col-span-2">
          <Button type="submit" loading={adding}>
            Add external application
          </Button>
        </div>
      </form>
    </section>
  );
}

function ApplicationDetail({
  app,
  onApplicationChange,
}: {
  app: TrackerApplication;
  onApplicationChange: (updated: TrackerApplication) => void;
}) {
  const { push: toast } = useToast();
  const [detail, setDetail] = useState<TrackerDetail | null>(null);
  const [loading, setLoading] = useState(true);
  const [note, setNote] = useState('');
  const [reminderDue, setReminderDue] = useState('');
  const [reminderNote, setReminderNote] = useState('');
  const [busy, setBusy] = useState(false);

  const loadDetail = useCallback(async () => {
    setLoading(true);
    try {
      const d = await fetchTrackerDetail(app.application_id);
      setDetail(d);
      onApplicationChange(d.application);
    } catch {
      setDetail(null);
    } finally {
      setLoading(false);
    }
  }, [app.application_id, onApplicationChange]);

  useEffect(() => {
    void loadDetail();
  }, [loadDetail]);

  async function submitNote(e: FormEvent) {
    e.preventDefault();
    if (!note.trim()) return;
    setBusy(true);
    try {
      await addTrackerNote(app.application_id, note.trim());
      setNote('');
      await loadDetail();
      toast('Note saved.', 'success');
    } catch {
      toast('Could not save that note. Try again.', 'error');
    } finally {
      setBusy(false);
    }
  }

  async function removeNote(noteId: string) {
    setBusy(true);
    try {
      await deleteTrackerNote(app.application_id, noteId);
      await loadDetail();
    } catch {
      toast('Could not remove that note.', 'error');
    } finally {
      setBusy(false);
    }
  }

  async function submitReminder(e: FormEvent) {
    e.preventDefault();
    if (!reminderDue) return;
    setBusy(true);
    try {
      const due = new Date(reminderDue);
      await addTrackerReminder(app.application_id, {
        due_at: due.toISOString(),
        note: reminderNote.trim(),
      });
      setReminderDue('');
      setReminderNote('');
      await loadDetail();
      toast('Reminder saved.', 'success');
    } catch {
      toast('Could not save that reminder. Try again.', 'error');
    } finally {
      setBusy(false);
    }
  }

  async function updateReminder(reminderId: string, status: string) {
    setBusy(true);
    try {
      await updateTrackerReminder(app.application_id, reminderId, { status });
      await loadDetail();
    } catch {
      toast('Could not update that reminder.', 'error');
    } finally {
      setBusy(false);
    }
  }

  async function removeReminder(reminderId: string) {
    setBusy(true);
    try {
      await deleteTrackerReminder(app.application_id, reminderId);
      await loadDetail();
    } catch {
      toast('Could not remove that reminder.', 'error');
    } finally {
      setBusy(false);
    }
  }

  const current = detail?.application ?? app;

  return (
    <section
      className="mt-4 space-y-4 border-t border-muted pt-4 text-sm"
      data-testid="tracker-detail"
      aria-label={`Details for ${current.job_title}`}
    >
      <dl className="grid grid-cols-1 gap-2 sm:grid-cols-2">
        <div>
          <dt className="text-xs font-medium text-secondary">Source</dt>
          <dd className="text-main">
            {current.source_label}
            {current.source === 'stawi_hire' && current.source_ref
              ? ` · linked Stawi Hire application`
              : ''}
            {current.source === 'external' && current.job_source
              ? ` · found on ${current.job_source}`
              : ''}
          </dd>
        </div>
        <div>
          <dt className="text-xs font-medium text-secondary">Provenance</dt>
          <dd className="text-main">{provenanceLabel(current)}</dd>
        </div>
        <div>
          <dt className="text-xs font-medium text-secondary">Opened</dt>
          <dd className="text-main">{formatDate(current.opened_at)}</dd>
        </div>
        <div>
          <dt className="text-xs font-medium text-secondary">Last update</dt>
          <dd className="text-main">{formatDate(current.last_update_at)}</dd>
        </div>
      </dl>

      <div>
        <h4 className="text-sm font-semibold text-main">Timeline</h4>
        {loading ? (
          <p className="mt-1 text-xs text-secondary">Loading details…</p>
        ) : detail?.events?.length ? (
          <ul className="mt-2 space-y-1 text-xs text-secondary">
            {detail.events.map((ev) => (
              <li key={`${ev.event_id}-${ev.occurred_at}`}>
                {formatDate(ev.occurred_at)} · {ev.kind.replace(/_/g, ' ')}
                {ev.actor ? ` · ${ev.actor}` : ''}
              </li>
            ))}
          </ul>
        ) : (
          <p className="mt-1 text-xs text-secondary">No updates recorded yet.</p>
        )}
      </div>

      <div>
        <h4 className="text-sm font-semibold text-main">Notes</h4>
        {detail?.notes?.length ? (
          <ul className="mt-2 space-y-2">
            {detail.notes.map((n) => (
              <li key={n.note_id} className="rounded-md bg-surface-muted p-2">
                <p className="whitespace-pre-wrap text-main">{n.body}</p>
                <div className="mt-1 flex items-center justify-between gap-2 text-xs text-secondary">
                  <span>{formatDate(n.created_at)}</span>
                  <button
                    type="button"
                    className="text-xs font-medium text-brand-ink hover:underline"
                    onClick={() => void removeNote(n.note_id)}
                    disabled={busy}
                  >
                    Remove
                  </button>
                </div>
              </li>
            ))}
          </ul>
        ) : (
          <p className="mt-1 text-xs text-secondary">No notes yet.</p>
        )}
        <form className="mt-2 flex flex-col gap-2 sm:flex-row" onSubmit={(e) => void submitNote(e)}>
          <label className="sr-only" htmlFor={`note-${current.application_id}`}>
            Add a note
          </label>
          <textarea
            id={`note-${current.application_id}`}
            className="input min-h-[44px] flex-1"
            rows={2}
            maxLength={4000}
            placeholder="Add a note (e.g. who you spoke to)"
            value={note}
            onChange={(e) => setNote(e.target.value)}
          />
          <Button
            type="submit"
            variant="secondary"
            size="sm"
            loading={busy}
            disabled={!note.trim()}
          >
            Add note
          </Button>
        </form>
      </div>

      <div>
        <h4 className="text-sm font-semibold text-main">Reminders</h4>
        {!current.submission_confirmed ? (
          <p className="mt-1 text-xs text-secondary">
            Confirm you submitted this application before adding a follow-up reminder.
          </p>
        ) : (
          <>
            {detail?.reminders?.length ? (
              <ul className="mt-2 space-y-2">
                {detail.reminders.map((r) => (
                  <li key={r.reminder_id} className="rounded-md bg-surface-muted p-2">
                    <div className="flex flex-wrap items-center justify-between gap-2">
                      <span className="text-main">
                        {formatDate(r.due_at)}
                        {r.note ? ` — ${r.note}` : ''}
                      </span>
                      <span className="text-xs text-secondary capitalize">{r.status}</span>
                    </div>
                    <div className="mt-1 flex gap-3 text-xs">
                      {r.status === 'pending' && (
                        <button
                          type="button"
                          className="font-medium text-brand-ink hover:underline"
                          onClick={() => void updateReminder(r.reminder_id, 'done')}
                          disabled={busy}
                        >
                          Mark done
                        </button>
                      )}
                      <button
                        type="button"
                        className="font-medium text-brand-ink hover:underline"
                        onClick={() => void removeReminder(r.reminder_id)}
                        disabled={busy}
                      >
                        Remove
                      </button>
                    </div>
                  </li>
                ))}
              </ul>
            ) : (
              <p className="mt-1 text-xs text-secondary">No reminders yet.</p>
            )}
            <form
              className="mt-2 flex flex-col gap-2 sm:flex-row sm:items-end"
              onSubmit={(e) => void submitReminder(e)}
            >
              <div>
                <label className="field-label" htmlFor={`reminder-due-${current.application_id}`}>
                  Remind me on
                </label>
                <input
                  id={`reminder-due-${current.application_id}`}
                  type="datetime-local"
                  className="input min-h-[44px]"
                  value={reminderDue}
                  onChange={(e) => setReminderDue(e.target.value)}
                />
              </div>
              <div className="flex-1">
                <label className="field-label" htmlFor={`reminder-note-${current.application_id}`}>
                  Reminder note
                </label>
                <input
                  id={`reminder-note-${current.application_id}`}
                  className="input min-h-[44px]"
                  value={reminderNote}
                  onChange={(e) => setReminderNote(e.target.value)}
                  placeholder="Optional"
                />
              </div>
              <Button
                type="submit"
                variant="secondary"
                size="sm"
                loading={busy}
                disabled={!reminderDue}
              >
                Add reminder
              </Button>
            </form>
          </>
        )}
      </div>
    </section>
  );
}
