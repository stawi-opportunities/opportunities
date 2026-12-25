import type { ReactNode } from 'react';
import { useCallback, useEffect, useRef, useState } from 'react';
import {
  fetchMeCV,
  fetchProfileFields,
  updateProfileFields,
  uploadCV,
  uploadErrorMessage,
  waitForCVStructure,
  type MeCVDocument,
} from '@/api/profile';
import { purchaseATSReport } from '@/api/tools';
import { assertShownPrice, atShownPrice, shownCharge } from '@/utils/priceChanged';
import { priceNote, useProductPrice } from '@/utils/localPrice';
import { useCandidateProfile } from '@/hooks/useCandidateProfile';
import { useToast } from '@/hooks/useToast';
import { Button } from '@/components/ui/Button';
import { Spinner } from '@/components/ui/Spinner';
import { Panel } from '@/components/dashboard/Panel';
import { CVFixesPanel } from './CVFixesPanel';
import { usePreferenceChatOptional } from '@/components/preference-chat';
import {
  emptyEducation,
  emptyExperience,
  hydrateStructuredCV,
  structuredCVToPlainText,
  structuredCVToProfileFields,
  type CVEducation,
  type CVExperience,
  type StructuredCV,
} from '@/utils/structuredCV';

/**
 * Details tab: LinkedIn-style structured editor, upload at bottom,
 * paid ATS report (emailed vs matched jobs), optional chat assist.
 */
export function CVDetailsTab() {
  const { push: toast } = useToast();
  const profileQ = useCandidateProfile();
  const preferenceChat = usePreferenceChatOptional();
  const fileRef = useRef<HTMLInputElement>(null);
  // Aborted on unmount: stops the sectioning poll and any toast after it.
  const pollAbort = useRef<AbortController | null>(null);
  useEffect(
    () => () => {
      pollAbort.current?.abort();
    },
    []
  );

  const [doc, setDoc] = useState<StructuredCV>(() => hydrateStructuredCV(null));
  const [cvMeta, setCvMeta] = useState<MeCVDocument | null>(null);
  /** Only the first load replaces the tab with "Loading CV…": a reload must
   *  keep the upload input mounted, or a file picked meanwhile is lost. */
  const [loaded, setLoaded] = useState(false);
  const [saving, setSaving] = useState(false);
  const [uploading, setUploading] = useState(false);
  const [uploadPhase, setUploadPhase] = useState<'idle' | 'uploading' | 'reading' | 'done'>('idle');
  const [lastFilled, setLastFilled] = useState<string[]>([]);
  const [dirty, setDirty] = useState(false);
  const [buyingReport, setBuyingReport] = useState(false);
  const reportPrice = useProductPrice('ats_report');
  // The poll outlives renders: read the latest dirty flag from a ref.
  const dirtyRef = useRef(dirty);
  dirtyRef.current = dirty;
  /** Background sectioning: a calm status while it runs, then the outcome. */
  const [reading, setReading] = useState<'idle' | 'processing' | 'failed' | 'slow'>('idle');
  /** A finished read held back because the editor has unsaved changes. */
  const [pendingFill, setPendingFill] = useState<MeCVDocument | null>(null);

  // Read at load time, not a dependency: the profile query resolving later
  // must not re-fetch the CV (the effect below fills the headline instead).
  const currentTitle = profileQ.data?.current_title;
  const currentTitleRef = useRef(currentTitle);
  currentTitleRef.current = currentTitle;

  const load = useCallback(async () => {
    try {
      const [pf, meCv] = await Promise.all([fetchProfileFields(), fetchMeCV()]);
      setCvMeta(meCv);
      // Back on the tab while a CV is still being read: keep waiting for it.
      if (meCv?.structure_status === 'processing' && meCv.structure_job_id) {
        void awaitStructure(meCv.structure_job_id);
      }
      // Contacts are only contact_ids server-side; UI contact fields start empty
      // unless the user edits them this session (CreateContact on save).
      const hydrated = hydrateStructuredCV(pf, { name: pf?.name });
      if (!hydrated.basics.headline && currentTitleRef.current) {
        hydrated.basics.headline = currentTitleRef.current;
      }
      setDoc(hydrated);
      setDirty(false);
    } finally {
      setLoaded(true);
    }
  }, []);

  useEffect(() => {
    void load();
  }, [load]);

  // The profile's current title arriving after the CV: fill an empty headline,
  // never one the person typed.
  useEffect(() => {
    if (!currentTitle) return;
    setDoc((d) =>
      d.basics.headline ? d : { ...d, basics: { ...d.basics, headline: currentTitle } }
    );
  }, [currentTitle]);

  function patch(next: StructuredCV) {
    setDoc({ ...next, source: 'manual', updated_at: new Date().toISOString() });
    setDirty(true);
  }

  async function saveDocument() {
    setSaving(true);
    try {
      const body = structuredCVToProfileFields(doc);
      await updateProfileFields(body);
      setDirty(false);
      toast('CV saved. Matching will use your updates shortly.', 'success');
    } catch (err) {
      toast(err instanceof Error ? err.message : 'Could not save CV.', 'error');
    } finally {
      setSaving(false);
    }
  }

  /** Show what a finished read filled in, replacing the editor's contents. */
  async function applyFilled(res: MeCVDocument) {
    setPendingFill(null);
    const filled = res.filled_fields ?? [];
    setLastFilled(filled);
    if (res.profile_fields) {
      const hydrated = hydrateStructuredCV(res.profile_fields, { name: res.profile_fields.name });
      hydrated.source = 'upload';
      hydrated.updated_at = new Date().toISOString();
      setDoc(hydrated);
      setDirty(false);
    } else {
      await load();
    }
    toast(
      filled.length > 0
        ? `Your CV is read. We filled ${filled.length} empty field${filled.length === 1 ? '' : 's'}.`
        : 'Your CV is read. Your profile already had these details.',
      'success'
    );
  }

  /**
   * Wait (in the background, one poller) for sectioning job jobId to finish:
   * main's waitForCVStructure with an AbortController. Unsaved edits are
   * never overwritten: the result waits behind "Load the filled fields".
   */
  async function awaitStructure(jobId: string) {
    pollAbort.current?.abort();
    const abort = new AbortController();
    pollAbort.current = abort;
    setReading('processing');
    const finished = await waitForCVStructure(jobId, { signal: abort.signal });
    if (abort.signal.aborted) return; // unmounted or replaced: no toasts
    if (!finished) {
      setReading('slow');
      return;
    }
    setCvMeta(finished);
    if (finished.structure_status === 'failed') {
      setReading('failed');
      return;
    }
    setReading('idle');
    if (dirtyRef.current) {
      setPendingFill(finished);
      toast('Your CV is read. Your unsaved edits are kept.', 'info');
      return;
    }
    await applyFilled(finished);
  }

  async function onUpload(file: File) {
    setUploading(true);
    setUploadPhase('uploading');
    setLastFilled([]);
    setPendingFill(null);
    try {
      const res = await uploadCV(file);
      setUploadPhase('idle');
      if (res.structure_status === 'processing' && res.structure_job_id) {
        // Stored; AI sectioning continues in the background.
        setCvMeta((m) => ({
          ...(m ?? { ok: true }),
          ok: true,
          present: true,
          cv_version: res.cv_version,
          cv_length: res.cv_length,
        }));
        setUploading(false);
        await awaitStructure(res.structure_job_id);
        return;
      }
      // Older backends section synchronously and answer with the result.
      if (!res.fully_processed) {
        toast(
          'CV was received but AI sectioning did not finish. Please try again — nothing was left half-done for you to fix manually.',
          'error'
        );
        return;
      }
      await applyFilled({ ...res, present: true });
    } catch (err) {
      setUploadPhase('idle');
      const m = uploadErrorMessage(err);
      toast(m.text, m.kind);
    } finally {
      setUploading(false);
    }
  }

  async function buyATSReport() {
    if (dirty) {
      toast('Save your CV first so the report uses the latest version.', 'info');
      return;
    }
    setBuyingReport(true);
    try {
      // In the currency on the button: the caller's preferred one, where offered.
      const charge = await shownCharge('ats_report', reportPrice.currency);
      const res = await atShownPrice('ats_report', () =>
        purchaseATSReport(charge.currency, charge.rate_id)
      );
      if (res.redirect_url) {
        await assertShownPrice('ats_report', res);
        toast(`Redirecting to secure checkout (${res.display || reportPrice.display})…`, 'success');
        window.location.href = res.redirect_url;
        return;
      }
      toast(
        res.message || 'Checkout started — complete payment to receive your report by email.',
        'info'
      );
    } catch (err) {
      const msg = err instanceof Error ? err.message : String(err);
      if (/cv_required/i.test(msg)) {
        toast('Upload or complete your CV before purchasing a report.', 'error');
      } else {
        toast(msg || 'Could not start ATS report checkout.', 'error');
      }
    } finally {
      setBuyingReport(false);
    }
  }

  const present = Boolean(
    cvMeta?.present || cvMeta?.extracted_text || structuredCVToPlainText(doc)
  );

  if (!loaded) {
    return <p className="text-sm text-secondary">Loading CV…</p>;
  }

  const uploadStatusLabel =
    uploadPhase === 'uploading'
      ? 'Uploading file…'
      : uploadPhase === 'reading'
        ? 'Reading your CV…'
        : uploading
          ? 'Working…'
          : present
            ? 'Replace CV file'
            : 'Upload CV — AI fills empty sections';

  return (
    <div className="relative space-y-6">
      {uploading && (
        <div
          className="fixed inset-0 z-40 flex items-center justify-center bg-black/40 backdrop-blur-[1px]"
          role="status"
          aria-live="polite"
          aria-busy="true"
        >
          <div className="mx-4 flex max-w-sm flex-col items-center gap-3 rounded-xl border border-muted bg-surface px-6 py-5 shadow-xl">
            <Spinner size={36} />
            <p className="text-center text-sm font-medium text-main">{uploadStatusLabel}</p>
            <p className="text-center text-xs text-secondary">Stay on this page for a moment.</p>
          </div>
        </div>
      )}

      {/* Primary CTA: upload first */}
      <Panel title="Start with your CV" id="cv-upload">
        <p className="text-sm text-secondary">
          Upload a PDF, Word or text CV. We read it and fill in the empty fields below: contacts,
          experience, skills and certifications. Anything you have already saved is never
          overwritten.
        </p>
        {pendingFill && (
          <div
            className="callout mt-3 flex flex-col gap-3 text-sm sm:flex-row sm:items-center sm:justify-between"
            role="status"
            data-testid="cv-pending-fill"
          >
            <p>
              Your CV is read. You have unsaved edits below, so we have not changed anything. Save
              them first, or load the fields from your CV now.
            </p>
            <Button
              type="button"
              variant="secondary"
              size="sm"
              className="shrink-0"
              onClick={() => void applyFilled(pendingFill)}
            >
              Load the filled fields
            </Button>
          </div>
        )}
        {reading === 'processing' && (
          <p
            className="callout mt-3 flex items-center gap-2 text-sm"
            role="status"
            data-testid="cv-reading"
          >
            <Spinner size={16} />
            Reading your CV… This takes about a minute. You can keep using the page.
          </p>
        )}
        {reading === 'slow' && (
          <p className="callout mt-3 text-sm" role="status" data-testid="cv-reading">
            Still reading your CV. It is taking longer than usual; check back in a few minutes.
          </p>
        )}
        {reading === 'failed' && (
          <p className="callout-warn mt-3 text-sm" role="status" data-testid="cv-reading">
            We could not read the sections of your CV. Your file is saved; upload it again, or fill
            in the fields below.
          </p>
        )}
        {present && (
          <p className="mt-2 text-sm">
            <span className="font-medium text-success-ink">CV on file</span>
            {cvMeta?.cv_version != null && (
              <span className="text-secondary"> · version {cvMeta.cv_version}</span>
            )}
            {cvMeta?.cv_length != null && cvMeta.cv_length > 0 && (
              <span className="text-secondary"> · {cvMeta.cv_length.toLocaleString()} chars</span>
            )}
          </p>
        )}
        {lastFilled.length > 0 && (
          <div className="mt-3 rounded-lg border border-brand/30 bg-success-soft px-3 py-2 text-sm text-success-ink">
            Auto-filled from last upload:{' '}
            <span className="font-medium">
              {lastFilled.map((k) => k.replace(/_/g, ' ')).join(', ')}
            </span>
          </div>
        )}
        <div className="mt-4 flex flex-wrap items-center gap-3">
          <input
            ref={fileRef}
            type="file"
            accept=".pdf,.doc,.docx,.txt,.rtf,application/pdf,application/msword,application/vnd.openxmlformats-officedocument.wordprocessingml.document,text/plain"
            className="hidden"
            onChange={(e) => {
              const f = e.target.files?.[0];
              if (f) void onUpload(f);
              e.target.value = '';
            }}
          />
          <Button
            type="button"
            variant="primary"
            size="sm"
            disabled={uploading || reading === 'processing'}
            onClick={() => fileRef.current?.click()}
          >
            {uploading ? (
              <span className="inline-flex items-center gap-2">
                <Spinner size={16} className="text-white" />
                {uploadStatusLabel}
              </span>
            ) : (
              uploadStatusLabel
            )}
          </Button>
          {uploading && (
            <span className="inline-flex items-center gap-2 text-xs text-secondary">
              <Spinner size={14} />
              Processing — please wait…
            </span>
          )}
        </div>
        <p className="mt-3 text-xs text-secondary">
          Tip: text-based PDFs and DOCX work best. Scanned image-only PDFs may not extract cleanly.
        </p>
      </Panel>

      {/* Only for a seeker with a CV: no CV, no CV advice. */}
      {present && <CVFixesPanel refreshKey={`${cvMeta?.cv_version ?? 0}:${reading}`} />}

      {/* Header / basics */}
      <Panel title="Profile header">
        <div className="grid gap-3 sm:grid-cols-2">
          <Field
            label="Full name"
            value={doc.basics.name}
            onChange={(v) => patch({ ...doc, basics: { ...doc.basics, name: v } })}
            placeholder="Your name"
          />
          <Field
            label="Headline"
            value={doc.basics.headline}
            onChange={(v) => patch({ ...doc, basics: { ...doc.basics, headline: v } })}
            placeholder="e.g. Senior Backend Engineer"
          />
          <Field
            label="Location"
            value={doc.basics.location ?? ''}
            onChange={(v) => patch({ ...doc, basics: { ...doc.basics, location: v } })}
            placeholder="City, country"
          />
        </div>
        <div className="mt-3 space-y-3">
          <ChipEditor
            label="Phone numbers"
            values={
              doc.basics.phones?.length
                ? doc.basics.phones
                : doc.basics.phone
                  ? [doc.basics.phone]
                  : []
            }
            onChange={(phones) =>
              patch({
                ...doc,
                basics: {
                  ...doc.basics,
                  phones,
                  phone: phones[0] || '',
                },
              })
            }
            placeholder="With the country code, then Enter"
          />
          <ChipEditor
            label="Emails (from CV)"
            values={
              doc.basics.emails?.length
                ? doc.basics.emails
                : doc.basics.email
                  ? [doc.basics.email]
                  : []
            }
            onChange={(emails) =>
              patch({
                ...doc,
                basics: {
                  ...doc.basics,
                  emails,
                  email: emails[0] || '',
                },
              })
            }
            placeholder="you@example.com then Enter"
          />
        </div>
      </Panel>

      <Panel title="About">
        <textarea
          aria-label="About you"
          value={doc.summary}
          onChange={(e) => patch({ ...doc, summary: e.target.value })}
          rows={10}
          placeholder="Full professional summary from your CV — paste or edit the complete About / Profile section."
          className="min-h-[12rem] w-full rounded-md border border-muted bg-surface px-3 py-2 text-sm text-main"
        />
      </Panel>

      <SectionList
        title="Experience"
        emptyLabel="Add a role"
        onAdd={() => patch({ ...doc, experience: [emptyExperience(), ...doc.experience] })}
      >
        {doc.experience.map((e, idx) => (
          <ExperienceCard
            key={e.id}
            entry={e}
            onChange={(next) => {
              const experience = [...doc.experience];
              experience[idx] = next;
              patch({ ...doc, experience });
            }}
            onRemove={() =>
              patch({ ...doc, experience: doc.experience.filter((x) => x.id !== e.id) })
            }
          />
        ))}
      </SectionList>

      <SectionList
        title="Education"
        emptyLabel="Add education"
        onAdd={() => patch({ ...doc, education: [...doc.education, emptyEducation()] })}
      >
        {doc.education.map((ed, idx) => (
          <EducationCard
            key={ed.id}
            entry={ed}
            onChange={(next) => {
              const education = [...doc.education];
              education[idx] = next;
              patch({ ...doc, education });
            }}
            onRemove={() =>
              patch({ ...doc, education: doc.education.filter((x) => x.id !== ed.id) })
            }
          />
        ))}
      </SectionList>

      <Panel title="Skills">
        <ChipEditor
          label="Strong skills"
          values={doc.skills.strong}
          onChange={(strong) => patch({ ...doc, skills: { ...doc.skills, strong } })}
        />
        <div className="mt-3">
          <ChipEditor
            label="Working knowledge"
            values={doc.skills.working}
            onChange={(working) => patch({ ...doc, skills: { ...doc.skills, working } })}
          />
        </div>
        <div className="mt-3">
          <ChipEditor
            label="Tools & frameworks"
            values={doc.skills.tools}
            onChange={(tools) => patch({ ...doc, skills: { ...doc.skills, tools } })}
          />
        </div>
      </Panel>

      <Panel title="Certifications & languages">
        <ChipEditor
          label="Certifications"
          values={doc.certifications}
          onChange={(certifications) => patch({ ...doc, certifications })}
        />
        <div className="mt-3">
          <ChipEditor
            label="Languages"
            values={doc.languages}
            onChange={(languages) => patch({ ...doc, languages })}
          />
        </div>
      </Panel>

      <div className="flex flex-wrap items-center gap-2">
        <Button
          type="button"
          variant="primary"
          disabled={saving || !dirty}
          onClick={() => void saveDocument()}
        >
          {saving ? 'Saving…' : dirty ? 'Save CV' : 'Saved'}
        </Button>
        {dirty && <span className="text-xs text-warning-ink">Unsaved changes</span>}
      </div>

      {/* Paid ATS report + optional chat assist */}
      <div className="grid gap-6 lg:grid-cols-5">
        <div className="lg:col-span-3">
          <Panel title="ATS report">
            <p className="text-sm text-secondary">
              Find out why your CV gets filtered out. For a one-time{' '}
              <strong>{reportPrice.display}</strong>, we email you a report on how employers and
              their software read your CV: a score out of 100 for its layout, the skills it shows
              for your job, your results, how it fits the job you want and how clearly it is
              written, what to change first and why, and how close it is to the jobs you are matched
              to.
            </p>
            <div className="mt-4 flex flex-wrap items-center gap-3">
              <Button
                type="button"
                variant="primary"
                disabled={buyingReport || !present}
                onClick={() => void buyATSReport()}
              >
                {buyingReport ? 'Starting checkout…' : `Get ATS report · ${reportPrice.display}`}
              </Button>
              {!present && <span className="text-xs text-warning-ink">Add CV content first</span>}
            </div>
            {priceNote(reportPrice) && (
              <p className="mt-2 text-sm text-secondary" data-testid="price-note">
                {priceNote(reportPrice)}
              </p>
            )}
            <p className="mt-3 text-xs text-secondary">
              Save your latest edits before purchasing. Delivery is by email after payment succeeds
              (usually within a few minutes).
            </p>
          </Panel>
        </div>

        <div className="lg:col-span-2">
          <Panel title="Improve with chat">
            <p className="text-sm text-secondary">
              Prefer to iterate in conversation? Open the assistant to refine bullets, then save
              your CV.
            </p>
            {preferenceChat ? (
              <button
                type="button"
                onClick={() => preferenceChat.openRefine()}
                className="mt-3 inline-flex items-center rounded-lg bg-brand px-3.5 py-2 text-sm font-medium text-white shadow-sm hover:bg-brand-deep"
              >
                Open CV assistant
              </button>
            ) : (
              <p className="mt-3 text-xs text-secondary">
                Chat assistant is unavailable on this page.
              </p>
            )}
          </Panel>
        </div>
      </div>

      <p className="text-xs text-secondary">
        After upload, empty sections are already saved for matching. Use{' '}
        <span className="font-medium text-main">Save CV</span> only for extra manual tweaks.
        Re-uploading only fills remaining empty fields.
      </p>
    </div>
  );
}

function Field({
  label,
  value,
  onChange,
  placeholder,
}: {
  label: string;
  value: string;
  onChange: (v: string) => void;
  placeholder?: string;
}) {
  return (
    <label className="block text-sm">
      <span className="font-medium text-main">{label}</span>
      <input
        value={value}
        onChange={(e) => onChange(e.target.value)}
        placeholder={placeholder}
        className="mt-1 w-full rounded-md border border-muted bg-surface px-3 py-2 text-sm text-main"
      />
    </label>
  );
}

function SectionList({
  title,
  children,
  onAdd,
  emptyLabel,
}: {
  title: string;
  children: ReactNode;
  onAdd: () => void;
  emptyLabel: string;
}) {
  return (
    <Panel title={title}>
      <div className="space-y-3">{children}</div>
      <Button type="button" size="sm" variant="secondary" className="mt-3" onClick={onAdd}>
        + {emptyLabel}
      </Button>
    </Panel>
  );
}

function ExperienceCard({
  entry,
  onChange,
  onRemove,
}: {
  entry: CVExperience;
  onChange: (e: CVExperience) => void;
  onRemove: () => void;
}) {
  return (
    <div className="rounded-lg border border-muted bg-surface-muted p-3 sm:p-4">
      <div className="grid gap-2 sm:grid-cols-2">
        <Field
          label="Title"
          value={entry.title}
          onChange={(title) => onChange({ ...entry, title })}
        />
        <Field
          label="Company"
          value={entry.company}
          onChange={(company) => onChange({ ...entry, company })}
        />
        <Field
          label="Start"
          value={entry.start}
          onChange={(start) => onChange({ ...entry, start })}
          placeholder="2021-01"
        />
        <Field
          label="End"
          value={entry.current ? 'Present' : (entry.end ?? '')}
          onChange={(end) => onChange({ ...entry, end, current: false })}
          placeholder="2024-06 or leave blank"
        />
      </div>
      <label className="mt-2 flex items-center gap-2 text-sm text-main">
        <input
          type="checkbox"
          checked={Boolean(entry.current)}
          onChange={(e) =>
            onChange({
              ...entry,
              current: e.target.checked,
              end: e.target.checked ? '' : entry.end,
            })
          }
        />
        I currently work here
      </label>
      <label className="mt-2 block text-sm">
        <span className="font-medium text-main">Description</span>
        <textarea
          value={entry.description}
          onChange={(e) => onChange({ ...entry, description: e.target.value })}
          rows={8}
          placeholder="Full role description — keep every bullet, outcome, metric, and stack from your CV."
          className="mt-1 min-h-[10rem] w-full rounded-md border border-muted bg-surface px-3 py-2 text-sm text-main"
        />
      </label>
      <div className="mt-2 flex justify-end">
        <Button type="button" size="sm" variant="ghost" onClick={onRemove}>
          Remove
        </Button>
      </div>
    </div>
  );
}

function EducationCard({
  entry,
  onChange,
  onRemove,
}: {
  entry: CVEducation;
  onChange: (e: CVEducation) => void;
  onRemove: () => void;
}) {
  return (
    <div className="rounded-lg border border-muted bg-surface-muted p-3 sm:p-4">
      <div className="grid gap-2 sm:grid-cols-2">
        <Field
          label="School"
          value={entry.school}
          onChange={(school) => onChange({ ...entry, school })}
        />
        <Field
          label="Degree"
          value={entry.degree ?? ''}
          onChange={(degree) => onChange({ ...entry, degree })}
        />
        <Field
          label="Field"
          value={entry.field ?? ''}
          onChange={(field) => onChange({ ...entry, field })}
        />
        <Field
          label="Years"
          value={[entry.start, entry.end].filter(Boolean).join(' – ')}
          onChange={(v) => {
            const [start, end] = v.split(/[–-]/).map((s) => s.trim());
            onChange({ ...entry, start: start ?? '', end: end ?? '' });
          }}
          placeholder="2015 – 2019"
        />
      </div>
      <div className="mt-2">
        <Field
          label="Notes (GPA, honors, thesis)"
          value={entry.notes ?? ''}
          onChange={(notes) => onChange({ ...entry, notes })}
          placeholder="First Class Honours · GPA 3.8"
        />
      </div>
      <div className="mt-2 flex justify-end">
        <Button type="button" size="sm" variant="ghost" onClick={onRemove}>
          Remove
        </Button>
      </div>
    </div>
  );
}

function ChipEditor({
  label,
  values,
  onChange,
  placeholder = 'Type and press Enter',
}: {
  label: string;
  values: string[];
  onChange: (v: string[]) => void;
  placeholder?: string;
}) {
  const [draft, setDraft] = useState('');
  function add() {
    const t = draft.trim();
    if (!t) return;
    if (values.some((v) => v.toLowerCase() === t.toLowerCase())) {
      setDraft('');
      return;
    }
    onChange([...values, t]);
    setDraft('');
  }
  return (
    <div>
      <p className="text-sm font-medium text-main">{label}</p>
      <div className="mt-1.5 flex flex-wrap gap-1.5">
        {values.map((v) => (
          <button
            key={v}
            type="button"
            onClick={() => onChange(values.filter((x) => x !== v))}
            className="inline-flex items-center gap-1 rounded-full bg-surface-muted px-2.5 py-0.5 text-xs text-main hover:bg-danger-soft"
            title="Remove"
          >
            {v}
            <span aria-hidden>×</span>
          </button>
        ))}
      </div>
      <div className="mt-2 flex gap-2">
        <input
          value={draft}
          onChange={(e) => setDraft(e.target.value)}
          onKeyDown={(e) => {
            if (e.key === 'Enter') {
              e.preventDefault();
              add();
            }
          }}
          placeholder={placeholder}
          className="min-w-0 flex-1 rounded-md border border-muted bg-surface px-3 py-1.5 text-sm text-main"
        />
        <Button type="button" size="sm" variant="secondary" onClick={add}>
          Add
        </Button>
      </div>
    </div>
  );
}
