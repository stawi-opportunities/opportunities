import { useEffect, useState, type FormEvent } from 'react';
import {
  createTrackerInterview,
  generateInterviewPrep,
  generateOfferDraft,
  generateOfferGuidance,
  saveTrackerOffer,
  updateInterviewPrep,
  updateTrackerDraft,
  updateTrackerInterview,
  type TrackerApplication,
  type TrackerDraft,
  type TrackerInterview,
  type TrackerInterviewBrief,
  type TrackerInterviewPrep,
  type TrackerOffer,
  type TrackerOfferGuidance,
} from '@/api/applications';
import { Button } from '@/components/ui/Button';
import { Field } from '@/components/ui/Field';
import { useToast } from '@/hooks/useToast';
import { safeExternalUrl } from '@/utils/listing';

function formatDateTime(iso?: string): string {
  if (!iso) return '';
  const t = Date.parse(iso);
  if (!Number.isFinite(t)) return '';
  return new Date(t).toLocaleString('en-GB', {
    day: 'numeric',
    month: 'short',
    year: 'numeric',
    hour: '2-digit',
    minute: '2-digit',
  });
}

async function copyToClipboard(text: string): Promise<boolean> {
  try {
    if (navigator.clipboard?.writeText) {
      await navigator.clipboard.writeText(text);
      return true;
    }
  } catch {
    // fall through
  }
  return false;
}

/** Convert a datetime-local wall time in an IANA timezone to UTC RFC3339. */
function zonedWallTimeToUtc(local: string, timeZone: string): string {
  if (!local) return '';
  try {
    const [datePart = '', timePart = '00:00'] = local.split('T');
    const [y = 0, m = 1, d = 1] = datePart.split('-').map(Number);
    const [hh = 0, mm = 0] = timePart.split(':').map(Number);
    const guess = Date.UTC(y, m - 1, d, hh, mm);
    const dtf = new Intl.DateTimeFormat('en-US', {
      timeZone,
      hour12: false,
      year: 'numeric',
      month: '2-digit',
      day: '2-digit',
      hour: '2-digit',
      minute: '2-digit',
      second: '2-digit',
    });
    const parts = dtf.formatToParts(new Date(guess));
    const get = (type: string) => Number(parts.find((p) => p.type === type)?.value ?? 0);
    const asUTC = Date.UTC(
      get('year'),
      get('month') - 1,
      get('day'),
      get('hour') % 24,
      get('minute'),
      get('second')
    );
    const offset = asUTC - guess;
    return new Date(guess - offset).toISOString();
  } catch {
    return new Date(local).toISOString();
  }
}

export function DraftCard({
  appId,
  draft,
  onSaved,
}: {
  appId: string;
  draft: TrackerDraft;
  onSaved: () => void;
}) {
  const { push: toast } = useToast();
  const [subject, setSubject] = useState(draft.subject);
  const [body, setBody] = useState(draft.body);
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    setSubject(draft.subject);
    setBody(draft.body);
  }, [draft.draft_id, draft.subject, draft.body]);

  async function save() {
    setBusy(true);
    try {
      await updateTrackerDraft(appId, draft.draft_id, { subject, body });
      toast('Draft saved.', 'success');
      onSaved();
    } catch {
      toast('Could not save that draft. Try again.', 'error');
    } finally {
      setBusy(false);
    }
  }

  async function copy() {
    const ok = await copyToClipboard(`${subject ? `${subject}\n\n` : ''}${body}`);
    toast(
      ok ? 'Draft copied.' : 'Could not copy automatically — select the text and copy it.',
      ok ? 'success' : 'error'
    );
  }

  const kindLabel =
    draft.kind === 'followup'
      ? 'Follow-up draft'
      : draft.kind === 'offer_accept'
        ? 'Offer acceptance draft'
        : draft.kind === 'offer_negotiate'
          ? 'Offer negotiation draft'
          : draft.kind === 'offer_decline'
            ? 'Offer decline draft'
            : 'Draft';

  return (
    <div
      className="rounded-md border border-muted bg-surface p-3"
      data-testid="tracker-draft"
      data-draft-kind={draft.kind}
    >
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h5 className="text-xs font-semibold text-main">{kindLabel}</h5>
        <span className="text-xs text-secondary">{formatDateTime(draft.updated_at)}</span>
      </div>
      <p className="mt-1 text-xs text-secondary">
        Edit and send it yourself — Stawi never sends messages for you.
      </p>
      <label className="field-label mt-2" htmlFor={`draft-subject-${draft.draft_id}`}>
        Subject
      </label>
      <input
        id={`draft-subject-${draft.draft_id}`}
        className="input min-h-[44px]"
        value={subject}
        maxLength={300}
        onChange={(e) => setSubject(e.target.value)}
      />
      <label className="field-label mt-2" htmlFor={`draft-body-${draft.draft_id}`}>
        Message
      </label>
      <textarea
        id={`draft-body-${draft.draft_id}`}
        className="input min-h-[140px]"
        value={body}
        maxLength={10000}
        onChange={(e) => setBody(e.target.value)}
      />
      {draft.facts?.length > 0 && (
        <details className="mt-2 text-xs text-secondary">
          <summary className="cursor-pointer font-medium text-main">
            Facts this draft uses ({draft.facts.length})
          </summary>
          <ul className="mt-1 list-disc space-y-1 pl-5">
            {draft.facts.map((f) => (
              <li key={f}>{f}</li>
            ))}
          </ul>
        </details>
      )}
      {draft.missing?.length > 0 && (
        <details className="mt-1 text-xs text-secondary">
          <summary className="cursor-pointer font-medium text-main">
            Not in your record ({draft.missing.length})
          </summary>
          <ul className="mt-1 list-disc space-y-1 pl-5">
            {draft.missing.map((m) => (
              <li key={m}>{m}</li>
            ))}
          </ul>
        </details>
      )}
      <div className="mt-2 flex flex-wrap gap-3">
        <Button
          type="button"
          variant="secondary"
          size="sm"
          onClick={() => void save()}
          loading={busy}
        >
          Save draft edits
        </Button>
        <Button
          type="button"
          variant="secondary"
          size="sm"
          onClick={() => void copy()}
          disabled={busy}
        >
          Copy draft
        </Button>
      </div>
    </div>
  );
}

function FactList({ facts }: { facts: { label: string; value: string; source: string }[] }) {
  if (!facts?.length) return null;
  return (
    <dl className="mt-2 space-y-1 text-xs">
      {facts.map((f, i) => (
        <div key={`${f.label}-${i}`}>
          <dt className="inline font-medium text-main">{f.label}: </dt>
          <dd className="inline text-secondary">
            {f.value}{' '}
            <span className="rounded bg-surface-muted px-1 py-0.5 text-[10px] uppercase tracking-wide">
              {f.source.replace(/_/g, ' ')}
            </span>
          </dd>
        </div>
      ))}
    </dl>
  );
}

function InterviewBriefView({
  brief,
  prep,
  onFeedback,
}: {
  brief: TrackerInterviewBrief;
  prep: TrackerInterviewPrep;
  onFeedback: (patch: { user_feedback?: string; status?: string }) => void;
}) {
  const [open, setOpen] = useState(prep.status !== 'closed');
  if (!brief) return null;
  if (!open) {
    return (
      <div className="mt-2 rounded-md border border-muted bg-surface-muted p-3 text-xs text-secondary">
        Prep closed.{' '}
        <button
          type="button"
          className="font-medium text-brand-ink hover:underline"
          onClick={() => setOpen(true)}
        >
          Reopen brief
        </button>
      </div>
    );
  }
  return (
    <section
      className="mt-3 rounded-md border border-muted bg-surface p-3"
      data-testid="interview-prep-brief"
    >
      <div className="flex flex-wrap items-start justify-between gap-2">
        <div>
          <h5 className="text-sm font-semibold text-main">Interview brief</h5>
          <p className="text-xs text-secondary">
            Generated {formatDateTime(brief.generated_at)} from your application, job posting and
            CV/profile only.
          </p>
        </div>
        <div className="flex flex-wrap gap-2">
          <button
            type="button"
            className={`rounded-full px-2 py-1 text-xs font-medium ${
              prep.user_feedback === 'helpful'
                ? 'bg-brand text-on-brand'
                : 'bg-surface-muted text-secondary hover:bg-surface-hover'
            }`}
            onClick={() => onFeedback({ user_feedback: 'helpful' })}
          >
            Helpful
          </button>
          <button
            type="button"
            className={`rounded-full px-2 py-1 text-xs font-medium ${
              prep.user_feedback === 'not_helpful'
                ? 'bg-brand text-on-brand'
                : 'bg-surface-muted text-secondary hover:bg-surface-hover'
            }`}
            onClick={() => onFeedback({ user_feedback: 'not_helpful' })}
          >
            Not helpful
          </button>
          <button
            type="button"
            className="text-xs font-medium text-brand-ink hover:underline"
            onClick={() => {
              setOpen(false);
              onFeedback({ status: 'closed' });
            }}
          >
            Close prep
          </button>
        </div>
      </div>

      <p className="mt-2 text-sm text-main" data-testid="prep-role-summary">
        {brief.role_summary}
      </p>

      <div className="mt-3" data-testid="prep-facts">
        <h6 className="text-xs font-semibold uppercase tracking-wide text-secondary">
          Facts (from your records)
        </h6>
        <FactList facts={brief.facts} />
      </div>

      {brief.inferences?.length > 0 && (
        <div className="mt-3" data-testid="prep-inferences">
          <h6 className="text-xs font-semibold uppercase tracking-wide text-secondary">
            Likely focus (inference, not employer statements)
          </h6>
          <FactList facts={brief.inferences} />
        </div>
      )}

      <div className="mt-3">
        <h6 className="text-xs font-semibold uppercase tracking-wide text-secondary">
          Employer context
        </h6>
        <FactList facts={brief.company_context} />
        <p className="mt-1 text-xs text-secondary">{brief.company_context_note}</p>
      </div>

      {brief.missing_evidence?.length > 0 && (
        <div
          className="mt-3 rounded-md border border-warning/30 bg-warning-soft p-2 text-xs text-warning-ink"
          data-testid="prep-missing-evidence"
        >
          <h6 className="font-semibold">Gaps / missing evidence</h6>
          <ul className="mt-1 list-disc space-y-1 pl-4">
            {brief.missing_evidence.map((m) => (
              <li key={m}>{m}</li>
            ))}
          </ul>
        </div>
      )}

      <div className="mt-3" data-testid="prep-questions">
        <h6 className="text-xs font-semibold uppercase tracking-wide text-secondary">
          Likely questions and grounded STAR outlines
        </h6>
        <ol className="mt-2 space-y-3">
          {brief.likely_questions?.map((q, i) => (
            <li key={`${q.question}-${i}`} className="rounded-md bg-surface-muted p-2">
              <p className="text-sm font-medium text-main">{q.question}</p>
              <p className="mt-0.5 text-xs text-secondary">
                {q.likelihood} likelihood · {q.basis.replace(/_/g, ' ')}
                {q.evidence ? ` · ${q.evidence}` : ''}
              </p>
              {q.gap_note && (
                <p className="mt-1 rounded bg-warning-soft p-1.5 text-xs text-warning-ink">
                  Gap note: {q.gap_note}
                </p>
              )}
              <dl className="mt-2 grid grid-cols-1 gap-1 text-xs sm:grid-cols-2">
                <div>
                  <dt className="font-semibold text-main">Situation</dt>
                  <dd className="text-secondary">{q.answer_outline.situation}</dd>
                </div>
                <div>
                  <dt className="font-semibold text-main">Task</dt>
                  <dd className="text-secondary">{q.answer_outline.task}</dd>
                </div>
                <div>
                  <dt className="font-semibold text-main">Action</dt>
                  <dd className="text-secondary">{q.answer_outline.action}</dd>
                </div>
                <div>
                  <dt className="font-semibold text-main">Result</dt>
                  <dd className="text-secondary">{q.answer_outline.result}</dd>
                </div>
              </dl>
              {q.answer_outline.evidence?.length ? (
                <p className="mt-1 text-xs text-secondary">
                  From your CV/profile: {q.answer_outline.evidence.join('; ')}
                </p>
              ) : null}
              {q.answer_outline.missing && (
                <p className="mt-1 text-xs font-medium text-warning-ink">
                  Evidence missing — fill this in with a true example, not an invented one.
                </p>
              )}
            </li>
          ))}
        </ol>
      </div>

      {brief.questions_to_ask?.length > 0 && (
        <div className="mt-3" data-testid="prep-questions-to-ask">
          <h6 className="text-xs font-semibold uppercase tracking-wide text-secondary">
            Questions to ask the interviewer
          </h6>
          <ul className="mt-1 list-disc space-y-1 pl-4 text-xs text-secondary">
            {brief.questions_to_ask.map((q) => (
              <li key={q.question}>
                <span className="text-main">{q.question}</span> — {q.why}
              </li>
            ))}
          </ul>
        </div>
      )}

      <div className="mt-3 grid grid-cols-1 gap-3 sm:grid-cols-2">
        <div>
          <h6 className="text-xs font-semibold uppercase tracking-wide text-secondary">
            Logistics
          </h6>
          <ul className="mt-1 space-y-1 text-xs text-secondary">
            {brief.logistics?.local_time && (
              <li>
                Time: <span className="text-main">{brief.logistics.local_time}</span> (
                {brief.logistics.timezone})
              </li>
            )}
            {brief.logistics?.location && (
              <li>
                Location: <span className="text-main">{brief.logistics.location}</span>
              </li>
            )}
            {safeExternalUrl(brief.logistics?.meeting_link) && (
              <li>
                Link:{' '}
                <a
                  href={safeExternalUrl(brief.logistics?.meeting_link)}
                  target="_blank"
                  rel="noopener noreferrer"
                  className="font-medium text-brand-ink hover:underline"
                >
                  Open meeting link
                </a>
              </li>
            )}
            {brief.logistics?.missing?.map((m) => (
              <li key={m}>Missing: {m}</li>
            ))}
          </ul>
        </div>
        <div>
          <h6 className="text-xs font-semibold uppercase tracking-wide text-secondary">
            Checklist
          </h6>
          <ul className="mt-1 list-disc space-y-1 pl-4 text-xs text-secondary">
            {brief.checklist?.map((c) => (
              <li key={c}>{c}</li>
            ))}
          </ul>
        </div>
      </div>

      {brief.disclaimers?.length > 0 && (
        <ul className="mt-3 list-disc space-y-1 pl-4 text-[11px] text-secondary">
          {brief.disclaimers.map((d) => (
            <li key={d}>{d}</li>
          ))}
        </ul>
      )}
    </section>
  );
}

export function TrackerInterviewSection({
  app,
  interviews,
  prep,
  onReload,
}: {
  app: TrackerApplication;
  interviews: TrackerInterview[];
  prep?: TrackerInterviewPrep;
  onReload: () => Promise<void> | void;
}) {
  const { push: toast } = useToast();
  const [busy, setBusy] = useState(false);
  const [stageType, setStageType] = useState('technical');
  const [whenLocal, setWhenLocal] = useState('');
  const [timezone, setTimezone] = useState(() => {
    try {
      return Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC';
    } catch {
      return 'UTC';
    }
  });
  const [location, setLocation] = useState('');
  const [meetingLink, setMeetingLink] = useState('');
  const [notes, setNotes] = useState('');
  const [remind24, setRemind24] = useState(true);
  const [remind1, setRemind1] = useState(true);
  const [skippedNote, setSkippedNote] = useState('');

  async function saveInterview(e: FormEvent) {
    e.preventDefault();
    setBusy(true);
    setSkippedNote('');
    try {
      const offsets: number[] = [];
      if (remind24) offsets.push(24);
      if (remind1) offsets.push(1);
      const scheduled_at = whenLocal ? zonedWallTimeToUtc(whenLocal, timezone || 'UTC') : '';
      const res = await createTrackerInterview(app.application_id, {
        stage_type: stageType,
        ...(scheduled_at ? { scheduled_at } : {}),
        timezone: timezone.trim(),
        location: location.trim(),
        meeting_link: meetingLink.trim(),
        notes: notes.trim(),
        reminder_offsets_hours: offsets,
      });
      if (res.reminders_skipped === 'interview_reminders_opted_out') {
        setSkippedNote(
          'Interview added. Turn on “Interview reminders” above to schedule the pre-interview reminders.'
        );
      } else if (res.reminders_scheduled > 0) {
        toast(`Interview saved with ${res.reminders_scheduled} reminder(s).`, 'success');
      } else {
        toast('Interview saved.', 'success');
      }
      setWhenLocal('');
      setLocation('');
      setMeetingLink('');
      setNotes('');
      await onReload();
    } catch {
      toast('Could not save the interview details. Check the fields and try again.', 'error');
    } finally {
      setBusy(false);
    }
  }

  async function prepare(interviewId?: string) {
    setBusy(true);
    try {
      await generateInterviewPrep(app.application_id, interviewId);
      toast('Interview brief prepared from your records.', 'success');
      await onReload();
    } catch {
      toast('Could not prepare the interview brief. Try again.', 'error');
    } finally {
      setBusy(false);
    }
  }

  async function feedback(patch: { user_feedback?: string; status?: string }) {
    if (!prep) return;
    setBusy(true);
    try {
      await updateInterviewPrep(app.application_id, prep.prep_id, patch);
      await onReload();
    } catch {
      toast('Could not save that feedback.', 'error');
    } finally {
      setBusy(false);
    }
  }

  async function cancelInterview(interviewId: string) {
    setBusy(true);
    try {
      await updateTrackerInterview(app.application_id, interviewId, { status: 'cancelled' });
      toast('Interview marked cancelled; its reminders are stopped.', 'success');
      await onReload();
    } catch {
      toast('Could not update that interview.', 'error');
    } finally {
      setBusy(false);
    }
  }

  return (
    <div data-testid="tracker-interview-section">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h4 className="text-sm font-semibold text-main">Interview details &amp; prep</h4>
        <Button
          type="button"
          variant="secondary"
          size="sm"
          loading={busy}
          onClick={() => void prepare()}
        >
          Prepare for interview
        </Button>
      </div>
      <p className="mt-1 text-xs text-secondary">
        Prep is generated only when you ask. It separates facts from inference and never invents
        experience; edit and send any message yourself.
      </p>

      {interviews.length > 0 ? (
        <ul className="mt-2 space-y-2">
          {interviews.map((iv) => (
            <li key={iv.interview_id} className="rounded-md bg-surface-muted p-2">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <span className="text-sm text-main">
                  {iv.stage_type} interview · {iv.status}
                  {iv.scheduled_at ? ` · ${formatDateTime(iv.scheduled_at)}` : ''}
                  {iv.timezone ? ` (${iv.timezone})` : ''}
                </span>
                <div className="flex flex-wrap gap-2 text-xs">
                  {iv.status !== 'cancelled' && (
                    <>
                      <button
                        type="button"
                        className="font-medium text-brand-ink hover:underline"
                        onClick={() => void prepare(iv.interview_id)}
                        disabled={busy}
                      >
                        Prepare for this interview
                      </button>
                      <button
                        type="button"
                        className="font-medium text-secondary hover:underline"
                        onClick={() => void cancelInterview(iv.interview_id)}
                        disabled={busy}
                      >
                        Cancel interview
                      </button>
                    </>
                  )}
                </div>
              </div>
              <p className="mt-1 text-xs text-secondary">
                {iv.location ? `Location: ${iv.location}. ` : ''}
                {iv.meeting_link ? `Link: ${iv.meeting_link}. ` : ''}
                {iv.meeting_link && safeExternalUrl(iv.meeting_link) ? (
                  <a
                    href={safeExternalUrl(iv.meeting_link)}
                    target="_blank"
                    rel="noopener noreferrer"
                    className="font-medium text-brand-ink hover:underline"
                  >
                    Open link
                  </a>
                ) : null}
              </p>
              {iv.notes && <p className="mt-1 whitespace-pre-wrap text-xs text-main">{iv.notes}</p>}
            </li>
          ))}
        </ul>
      ) : (
        <p className="mt-2 text-xs text-secondary">No interview details recorded yet.</p>
      )}

      {skippedNote && (
        <p role="status" className="mt-2 text-xs text-secondary">
          {skippedNote}
        </p>
      )}

      <form
        className="mt-3 space-y-2 rounded-md border border-muted p-3"
        onSubmit={(e) => void saveInterview(e)}
      >
        <h5 className="text-xs font-semibold text-main">Record an interview</h5>
        <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
          <Field label="Interview stage">
            {(id) => (
              <select
                id={id}
                className="input min-h-[44px]"
                value={stageType}
                onChange={(e) => setStageType(e.target.value)}
              >
                <option value="screening">Screening</option>
                <option value="technical">Technical / task</option>
                <option value="final">Final</option>
                <option value="other">Other</option>
              </select>
            )}
          </Field>
          <Field label="Date and time (in the timezone below)">
            {(id) => (
              <input
                id={id}
                type="datetime-local"
                className="input min-h-[44px]"
                value={whenLocal}
                onChange={(e) => setWhenLocal(e.target.value)}
              />
            )}
          </Field>
          <Field label="Timezone (IANA)" hint="e.g. Africa/Nairobi or Europe/London">
            {(id) => (
              <input
                id={id}
                className="input min-h-[44px]"
                value={timezone}
                onChange={(e) => setTimezone(e.target.value)}
                placeholder="Africa/Nairobi"
                maxLength={64}
              />
            )}
          </Field>
          <Field label="Location">
            {(id) => (
              <input
                id={id}
                className="input min-h-[44px]"
                value={location}
                onChange={(e) => setLocation(e.target.value)}
                maxLength={300}
                placeholder="Office address, phone or online"
              />
            )}
          </Field>
          <Field label="Meeting link">
            {(id) => (
              <input
                id={id}
                type="url"
                className="input min-h-[44px]"
                value={meetingLink}
                onChange={(e) => setMeetingLink(e.target.value)}
                placeholder="https://"
              />
            )}
          </Field>
          <Field label="Notes">
            {(id) => (
              <input
                id={id}
                className="input min-h-[44px]"
                value={notes}
                onChange={(e) => setNotes(e.target.value)}
                maxLength={2000}
                placeholder="Interviewer name, panel, anything to remember"
              />
            )}
          </Field>
        </div>
        <fieldset className="text-xs text-secondary">
          <legend className="font-medium text-main">Pre-interview reminders (up to 2)</legend>
          <label className="mr-4 mt-1 inline-flex items-center gap-2">
            <input
              type="checkbox"
              checked={remind24}
              onChange={(e) => setRemind24(e.target.checked)}
            />
            24 hours before
          </label>
          <label className="mt-1 inline-flex items-center gap-2">
            <input
              type="checkbox"
              checked={remind1}
              onChange={(e) => setRemind1(e.target.checked)}
            />
            1 hour before
          </label>
        </fieldset>
        <Button type="submit" variant="secondary" size="sm" loading={busy}>
          Save interview
        </Button>
      </form>

      {prep?.brief && (
        <InterviewBriefView brief={prep.brief} prep={prep} onFeedback={(p) => void feedback(p)} />
      )}
    </div>
  );
}

function OfferGuidanceView({ guidance }: { guidance: TrackerOfferGuidance }) {
  const { push: toast } = useToast();
  async function copyScript() {
    const ok = await copyToClipboard(guidance.script);
    toast(
      ok ? 'Script copied.' : 'Could not copy automatically — select the text and copy it.',
      ok ? 'success' : 'error'
    );
  }
  return (
    <div
      className="mt-3 rounded-md border border-muted bg-surface p-3"
      data-testid="offer-guidance"
    >
      <p className="rounded bg-warning-soft p-2 text-xs text-warning-ink">{guidance.disclaimer}</p>
      <p className="mt-2 text-xs text-secondary">{guidance.market_data_note}</p>
      {guidance.facts?.length > 0 && (
        <div className="mt-2">
          <h6 className="text-xs font-semibold uppercase tracking-wide text-secondary">
            Facts you entered
          </h6>
          <FactList facts={guidance.facts} />
        </div>
      )}
      {guidance.missing?.length > 0 && (
        <p className="mt-2 text-xs text-secondary">Not entered: {guidance.missing.join(' ')}</p>
      )}
      <div className="mt-3 grid grid-cols-1 gap-3 sm:grid-cols-2">
        <div>
          <h6 className="text-xs font-semibold uppercase tracking-wide text-secondary">
            Typically negotiable
          </h6>
          <ul className="mt-1 list-disc space-y-1 pl-4 text-xs text-secondary">
            {guidance.typically_negotiable?.map((x) => (
              <li key={x}>{x}</li>
            ))}
          </ul>
        </div>
        <div>
          <h6 className="text-xs font-semibold uppercase tracking-wide text-secondary">
            Usually fixed
          </h6>
          <ul className="mt-1 list-disc space-y-1 pl-4 text-xs text-secondary">
            {guidance.usually_fixed?.map((x) => (
              <li key={x}>{x}</li>
            ))}
          </ul>
        </div>
      </div>
      {guidance.questions_to_ask?.length > 0 && (
        <div className="mt-3">
          <h6 className="text-xs font-semibold uppercase tracking-wide text-secondary">
            Questions to ask
          </h6>
          <ul className="mt-1 list-disc space-y-1 pl-4 text-xs text-secondary">
            {guidance.questions_to_ask.map((q) => (
              <li key={q.question}>
                <span className="text-main">{q.question}</span> — {q.why}
              </li>
            ))}
          </ul>
        </div>
      )}
      <div className="mt-3">
        <h6 className="text-xs font-semibold uppercase tracking-wide text-secondary">
          Short negotiation script
        </h6>
        <p className="mt-1 whitespace-pre-wrap rounded bg-surface-muted p-2 text-xs text-main">
          {guidance.script}
        </p>
        <Button
          type="button"
          variant="secondary"
          size="sm"
          className="mt-2"
          onClick={() => void copyScript()}
        >
          Copy script
        </Button>
      </div>
    </div>
  );
}

export function TrackerOfferSection({
  app,
  offer,
  onReload,
}: {
  app: TrackerApplication;
  offer?: TrackerOffer;
  onReload: () => Promise<void> | void;
}) {
  const { push: toast } = useToast();
  const [busy, setBusy] = useState(false);
  const [currentOffer, setCurrentOffer] = useState<TrackerOffer | undefined>(offer);
  const [baseSalary, setBaseSalary] = useState(offer?.base_salary ?? '');
  const [bonus, setBonus] = useState(offer?.bonus ?? '');
  const [equity, setEquity] = useState(offer?.equity ?? '');
  const [benefits, setBenefits] = useState(offer?.benefits ?? '');
  const [location, setLocation] = useState(offer?.location ?? '');
  const [startDate, setStartDate] = useState(offer?.start_date ?? '');
  const [currency, setCurrency] = useState(offer?.currency ?? '');
  const [notes, setNotes] = useState(offer?.notes ?? '');

  useEffect(() => {
    setCurrentOffer(offer);
    setBaseSalary(offer?.base_salary ?? '');
    setBonus(offer?.bonus ?? '');
    setEquity(offer?.equity ?? '');
    setBenefits(offer?.benefits ?? '');
    setLocation(offer?.location ?? '');
    setStartDate(offer?.start_date ?? '');
    setCurrency(offer?.currency ?? '');
    setNotes(offer?.notes ?? '');
  }, [offer?.offer_id, offer?.updated_at]);

  if (app.stage !== 'offer' && !currentOffer) {
    return (
      <div data-testid="tracker-offer-section">
        <h4 className="text-sm font-semibold text-main">Offer &amp; negotiation</h4>
        <p className="mt-1 text-xs text-secondary">
          Mark this application as Offer to record offer details and get negotiation guidance.
        </p>
      </div>
    );
  }

  async function saveOffer(e: FormEvent) {
    e.preventDefault();
    setBusy(true);
    try {
      const saved = await saveTrackerOffer(app.application_id, {
        base_salary: baseSalary.trim(),
        bonus: bonus.trim(),
        equity: equity.trim(),
        benefits: benefits.trim(),
        location: location.trim(),
        start_date: startDate.trim(),
        currency: currency.trim(),
        notes: notes.trim(),
      });
      setCurrentOffer(saved);
      toast('Offer details saved.', 'success');
      await onReload();
    } catch {
      toast('Could not save the offer details. Try again.', 'error');
    } finally {
      setBusy(false);
    }
  }

  async function guidance() {
    setBusy(true);
    try {
      const updated = await generateOfferGuidance(app.application_id);
      setCurrentOffer(updated);
      toast('Negotiation guidance prepared.', 'success');
      await onReload();
    } catch {
      toast('Save the offer details first, then try the guidance again.', 'error');
    } finally {
      setBusy(false);
    }
  }

  async function draft(kind: 'accept' | 'negotiate' | 'decline') {
    setBusy(true);
    try {
      await generateOfferDraft(app.application_id, kind);
      toast('Draft saved below — edit and send it yourself.', 'success');
      await onReload();
    } catch {
      toast('Could not create that draft. Try again.', 'error');
    } finally {
      setBusy(false);
    }
  }

  return (
    <div data-testid="tracker-offer-section">
      <h4 className="text-sm font-semibold text-main">Offer &amp; negotiation</h4>
      <p className="mt-1 text-xs text-secondary">
        Record the offer components you were given. Guidance is general information, not legal or
        financial advice, and uses only what you enter.
      </p>
      <form
        className="mt-2 space-y-2 rounded-md border border-muted p-3"
        onSubmit={(e) => void saveOffer(e)}
      >
        <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
          <Field label="Base salary">
            {(id) => (
              <input
                id={id}
                className="input min-h-[44px]"
                value={baseSalary}
                onChange={(e) => setBaseSalary(e.target.value)}
                maxLength={120}
                placeholder="e.g. 180000"
              />
            )}
          </Field>
          <Field label="Currency">
            {(id) => (
              <input
                id={id}
                className="input min-h-[44px]"
                value={currency}
                onChange={(e) => setCurrency(e.target.value)}
                maxLength={20}
                placeholder="e.g. KES"
              />
            )}
          </Field>
          <Field label="Bonus">
            {(id) => (
              <input
                id={id}
                className="input min-h-[44px]"
                value={bonus}
                onChange={(e) => setBonus(e.target.value)}
                maxLength={200}
              />
            )}
          </Field>
          <Field label="Equity">
            {(id) => (
              <input
                id={id}
                className="input min-h-[44px]"
                value={equity}
                onChange={(e) => setEquity(e.target.value)}
                maxLength={200}
              />
            )}
          </Field>
          <Field label="Start date">
            {(id) => (
              <input
                id={id}
                className="input min-h-[44px]"
                value={startDate}
                onChange={(e) => setStartDate(e.target.value)}
                maxLength={100}
                placeholder="e.g. 1 March 2027"
              />
            )}
          </Field>
          <Field label="Location">
            {(id) => (
              <input
                id={id}
                className="input min-h-[44px]"
                value={location}
                onChange={(e) => setLocation(e.target.value)}
                maxLength={300}
              />
            )}
          </Field>
          <Field label="Benefits">
            {(id) => (
              <input
                id={id}
                className="input min-h-[44px]"
                value={benefits}
                onChange={(e) => setBenefits(e.target.value)}
                maxLength={1000}
              />
            )}
          </Field>
          <Field label="Notes">
            {(id) => (
              <input
                id={id}
                className="input min-h-[44px]"
                value={notes}
                onChange={(e) => setNotes(e.target.value)}
                maxLength={2000}
              />
            )}
          </Field>
        </div>
        <div className="flex flex-wrap gap-2">
          <Button type="submit" variant="secondary" size="sm" loading={busy}>
            Save offer details
          </Button>
          <Button
            type="button"
            variant="secondary"
            size="sm"
            loading={busy}
            onClick={() => void guidance()}
          >
            Get negotiation guidance
          </Button>
        </div>
      </form>

      <div className="mt-2 flex flex-wrap gap-2">
        <Button
          type="button"
          variant="secondary"
          size="sm"
          loading={busy}
          onClick={() => void draft('accept')}
        >
          Draft acceptance
        </Button>
        <Button
          type="button"
          variant="secondary"
          size="sm"
          loading={busy}
          onClick={() => void draft('negotiate')}
        >
          Draft negotiation
        </Button>
        <Button
          type="button"
          variant="secondary"
          size="sm"
          loading={busy}
          onClick={() => void draft('decline')}
        >
          Draft decline
        </Button>
      </div>

      {currentOffer?.guidance && <OfferGuidanceView guidance={currentOffer.guidance} />}
    </div>
  );
}
