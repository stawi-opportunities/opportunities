import { useRef, useState, type FormEvent } from 'react';
import {
  AUTO_APPLY_CONSENT_VERSION,
  fetchAutoApplyPreferences,
  planAutoApply,
  submitAutoApply,
  updateAutoApplyPreferences,
  type AutoApplyPlan,
  type AutoApplyPreferences,
  type AutoApplySubmission,
} from '@/api/applications';
import { safeExternalUrl } from '@/utils/listing';
import type { OpportunitySnapshot } from '@/types/snapshot';

function newAutoApplyKey(): string {
  const r =
    typeof crypto !== 'undefined' && 'randomUUID' in crypto
      ? crypto.randomUUID()
      : `${Date.now()}-${Math.random().toString(36).slice(2, 12)}`;
  return `auto_${r}`;
}

function modeLabel(mode: AutoApplyPlan['mode']): string {
  switch (mode) {
    case 'auto_submit':
      return 'Submit through Stawi CV';
    case 'assisted_prepare':
      return 'Prepare and continue on the employer site';
    case 'external_deeplink':
      return 'Prepare pack and open the employer page';
    default:
      return 'Not available';
  }
}

/**
 * Minimal consent-first auto-apply preview for a job page. Collapsed by
 * default; nothing is fetched or submitted until the seeker asks for a
 * preview and then explicitly confirms. External/ATS plans are honest about
 * not submitting server-side.
 */
export function AutoApplyAssist({ snap }: { snap: OpportunitySnapshot }) {
  const [plan, setPlan] = useState<AutoApplyPlan | null>(null);
  const [prefs, setPrefs] = useState<AutoApplyPreferences | null>(null);
  const [loading, setLoading] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const [confirm, setConfirm] = useState(false);
  const [coverNote, setCoverNote] = useState('');
  const [submitted, setSubmitted] = useState<AutoApplySubmission | null>(null);
  const key = useRef(newAutoApplyKey());

  const loadPlan = async () => {
    setLoading(true);
    setError('');
    try {
      const [p, pref] = await Promise.all([planAutoApply(snap.id), fetchAutoApplyPreferences()]);
      setPlan(p);
      setPrefs(pref);
    } catch {
      setError('Could not load the application preview. Try again.');
    } finally {
      setLoading(false);
    }
  };

  const enableConsent = async () => {
    setBusy(true);
    setError('');
    try {
      const updated = await updateAutoApplyPreferences({
        enabled: true,
        accept: true,
        consent_version: AUTO_APPLY_CONSENT_VERSION,
      });
      setPrefs(updated);
      setPlan(await planAutoApply(snap.id));
    } catch {
      setError('Could not save your consent. Try again.');
    } finally {
      setBusy(false);
    }
  };

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    if (!plan || !confirm) {
      setError('Confirm you have reviewed this application before continuing.');
      return;
    }
    setBusy(true);
    setError('');
    try {
      const res = await submitAutoApply({
        opportunity_id: snap.id,
        confirmed: true,
        consent: true,
        ...(coverNote.trim() ? { cover_note: coverNote.trim() } : {}),
        idempotency_key: key.current,
      });
      key.current = newAutoApplyKey();
      setSubmitted(res);
    } catch {
      setError('Could not complete that request. Check your connection and try again.');
    } finally {
      setBusy(false);
    }
  };

  const externalUrl = safeExternalUrl(plan?.apply_url ?? '');

  return (
    <details
      className="mt-4 rounded-lg border border-muted bg-surface p-4 text-sm"
      data-testid="auto-apply-assist"
    >
      <summary className="cursor-pointer font-medium text-main">
        Auto-apply preview (optional, consent-first)
      </summary>
      <p className="mt-2 text-secondary">
        Review what Stawi CV would send and what is missing. Nothing is submitted until you confirm,
        and external applications are never submitted by Stawi CV.
      </p>
      {!plan && !loading && (
        <button
          type="button"
          className="btn-secondary btn-sm mt-3"
          onClick={() => void loadPlan()}
          data-testid="auto-apply-preview"
        >
          Preview application plan
        </button>
      )}
      {loading && (
        <p className="mt-3 text-secondary" data-testid="auto-apply-loading">
          Loading preview…
        </p>
      )}
      {error && (
        <p className="field-error mt-3" role="alert" data-testid="auto-apply-error">
          {error}
        </p>
      )}
      {plan && (
        <div className="mt-3 space-y-3" data-testid="auto-apply-plan">
          <p className="text-main">
            <span className="font-semibold">Approach:</span> {modeLabel(plan.mode)}
          </p>
          {plan.warnings.map((w) => (
            <p key={w} className="text-secondary" data-testid="auto-apply-warning">
              {w}
            </p>
          ))}
          {plan.missing.length > 0 && (
            <div data-testid="auto-apply-missing">
              <p className="font-medium text-main">Still missing</p>
              <ul className="mt-1 list-disc pl-5 text-secondary">
                {plan.missing.map((m) => (
                  <li key={m}>{m}</li>
                ))}
              </ul>
            </div>
          )}
          {plan.required_info.length > 0 && (
            <div>
              <p className="font-medium text-main">What you are confirming</p>
              <ul className="mt-1 list-disc pl-5 text-secondary">
                {plan.required_info.map((r) => (
                  <li key={r}>{r}</li>
                ))}
              </ul>
            </div>
          )}
          {plan.pack && (
            <p className="text-secondary" data-testid="auto-apply-pack">
              Pack: {plan.pack.name || 'Your profile'} · {plan.pack.headline || 'Profile headline'}
              {plan.pack.skills?.length ? ` · ${plan.pack.skills.slice(0, 5).join(', ')}` : ''}
            </p>
          )}
          {plan.instructions && <p className="text-secondary">{plan.instructions}</p>}

          {!plan.opted_in && !prefs?.enabled && (
            <button
              type="button"
              className="btn-secondary btn-sm"
              disabled={busy}
              onClick={() => void enableConsent()}
              data-testid="auto-apply-enable"
            >
              Turn on auto-apply consent
            </button>
          )}

          {plan.opted_in && !submitted && (
            <form onSubmit={(e) => void submit(e)} className="space-y-3">
              {plan.mode === 'auto_submit' && (
                <div>
                  <label htmlFor="auto-apply-note" className="field-label">
                    Cover note (optional)
                  </label>
                  <textarea
                    id="auto-apply-note"
                    className="input-field min-h-[4rem]"
                    value={coverNote}
                    maxLength={4000}
                    rows={2}
                    onChange={(e) => setCoverNote(e.target.value)}
                    data-testid="auto-apply-note"
                  />
                </div>
              )}
              <label className="flex items-start gap-2 text-main">
                <input
                  type="checkbox"
                  className="mt-0.5 h-4 w-4 shrink-0 accent-brand"
                  checked={confirm}
                  onChange={(e) => setConfirm(e.target.checked)}
                  data-testid="auto-apply-confirm"
                />
                <span>
                  {plan.mode === 'auto_submit'
                    ? 'I have reviewed this application and confirm Stawi CV should submit it.'
                    : 'I have reviewed this pack and understand Stawi CV will not submit on the employer site.'}
                </span>
              </label>
              <button
                type="submit"
                className="btn-primary btn-sm"
                disabled={busy || !confirm}
                aria-busy={busy || undefined}
                data-testid="auto-apply-submit"
              >
                {busy
                  ? 'Working…'
                  : plan.mode === 'auto_submit'
                    ? 'Confirm and submit application'
                    : 'Prepare and continue'}
              </button>
            </form>
          )}

          {submitted && (
            <div data-testid="auto-apply-done" data-status={submitted.status}>
              {submitted.status === 'submitted' || submitted.status === 'already_applied' ? (
                <>
                  <p className="font-semibold text-main">
                    {submitted.status === 'already_applied'
                      ? 'You already applied to this job.'
                      : 'Application submitted.'}
                  </p>
                  <a
                    href="/dashboard/#applications"
                    className="btn-secondary btn-sm mt-2"
                    data-testid="auto-apply-tracker-link"
                  >
                    See my applications
                  </a>
                </>
              ) : (
                <>
                  <p className="font-semibold text-main">
                    {submitted.result?.message || 'Your pack is ready on the employer site.'}
                  </p>
                  {safeExternalUrl(submitted.result?.apply_url ?? '') && (
                    <a
                      href={safeExternalUrl(submitted.result?.apply_url ?? '')}
                      target="_blank"
                      rel="noopener noreferrer"
                      className="btn-secondary btn-sm mt-2"
                      data-testid="auto-apply-external-link"
                    >
                      Open employer application page
                    </a>
                  )}
                </>
              )}
            </div>
          )}
          {plan.mode !== 'auto_submit' &&
            plan.mode !== 'unsupported' &&
            externalUrl &&
            !submitted && (
              <p className="text-xs text-secondary">
                Official link:{' '}
                <a href={externalUrl} target="_blank" rel="noopener noreferrer" className="link">
                  {externalUrl}
                </a>
              </p>
            )}
        </div>
      )}
    </details>
  );
}
