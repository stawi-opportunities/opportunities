import { useId, useState, type FormEvent } from 'react';
import type { OnboardingChatFields } from '@/api/candidates';
import { uploadCV, uploadErrorMessage } from '@/api/profile';
import { Button } from '@/components/ui/Button';
import { EXPERIENCE_LEVELS, ONBOARDING_COUNTRIES } from '@/constants/countries';
import { CvUploadZone, validateCvFile, type CvUploadState } from './CvUploadZone';

/** What "Where?" starts on: a returning remote-only user stays remote. */
export function initialWhere(f: OnboardingChatFields): string {
  const first = f.preferred_countries?.[0];
  if (first) return first;
  if (f.preferred_regions?.includes('remote')) return 'REMOTE';
  return f.country ?? '';
}

/**
 * Onboarding step 1: the few answers matching needs, on one screen. Role and
 * country are required; the CV uploads as soon as it is chosen and can be
 * added later. Everything else is refined from the dashboard.
 */
export function QuickProfile({
  initial,
  cvOnFile,
  busy,
  onContinue,
  onPreferChat,
}: {
  initial: OnboardingChatFields;
  cvOnFile: boolean;
  busy?: boolean;
  onContinue: (fields: OnboardingChatFields, cvUploaded: boolean) => void;
  onPreferChat?: () => void;
}) {
  const roleId = useId();
  const countryId = useId();
  const levelId = useId();
  const [role, setRole] = useState(initial.target_job_title ?? '');
  const [country, setCountry] = useState(() => initialWhere(initial));
  const [level, setLevel] = useState(initial.experience_level ?? '');
  const [cv, setCv] = useState<CvUploadState>(
    cvOnFile ? { kind: 'done', name: 'Your CV' } : { kind: 'idle' }
  );
  const [errors, setErrors] = useState<{ role?: string; country?: string }>({});

  async function onFile(file: File) {
    const invalid = validateCvFile(file);
    if (invalid) {
      setCv({ kind: 'error', message: invalid });
      return;
    }
    setCv({ kind: 'uploading', name: file.name });
    try {
      await uploadCV(file);
      setCv({ kind: 'done', name: file.name });
    } catch (e) {
      setCv({
        kind: 'error',
        message: `${file.name}: ${uploadErrorMessage(e).text} You can also add it later.`,
      });
    }
  }

  function submit(e: FormEvent) {
    e.preventDefault();
    const next = {
      role: role.trim() ? undefined : 'Tell us the job you want, for example "Accountant".',
      country: country ? undefined : 'Choose where you want to work.',
    };
    setErrors(next);
    if (next.role || next.country) {
      document.getElementById(next.role ? roleId : countryId)?.focus();
      return;
    }
    const remote = country === 'REMOTE';
    // "remote" is the one region this screen sets; picking a country clears it.
    const otherRegions = (initial.preferred_regions ?? []).filter((r) => r !== 'remote');
    onContinue(
      {
        ...initial,
        target_job_title: role.trim(),
        experience_level: level || initial.experience_level,
        preferred_countries: remote ? [] : [country],
        country: remote ? initial.country : country,
        preferred_regions: remote ? [...otherRegions, 'remote'] : otherRegions,
        job_search_status: initial.job_search_status ?? 'actively_looking',
      },
      cv.kind === 'done'
    );
  }

  const uploading = cv.kind === 'uploading';

  return (
    <form
      noValidate
      onSubmit={submit}
      className="flex flex-col gap-5"
      aria-label="About the job you want"
    >
      <div>
        <label htmlFor={roleId} className="field-label">
          What job do you want?
        </label>
        <input
          id={roleId}
          className="input-field"
          value={role}
          onChange={(e) => setRole(e.target.value)}
          placeholder="For example: accountant, nurse, driver"
          autoComplete="organization-title"
          aria-invalid={errors.role ? true : undefined}
          aria-describedby={errors.role ? `${roleId}-err` : undefined}
        />
        {errors.role && (
          <p id={`${roleId}-err`} className="field-error">
            {errors.role}
          </p>
        )}
      </div>

      <div className="grid gap-5 sm:grid-cols-2">
        <div>
          <label htmlFor={countryId} className="field-label">
            Where?
          </label>
          <select
            id={countryId}
            className="input-field"
            value={country}
            onChange={(e) => setCountry(e.target.value)}
            aria-invalid={errors.country ? true : undefined}
            aria-describedby={errors.country ? `${countryId}-err` : undefined}
          >
            <option value="">Choose a country</option>
            <option value="REMOTE">Anywhere (remote)</option>
            {ONBOARDING_COUNTRIES.map((c) => (
              <option key={c.code} value={c.code}>
                {c.name}
              </option>
            ))}
          </select>
          {errors.country && (
            <p id={`${countryId}-err`} className="field-error">
              {errors.country}
            </p>
          )}
        </div>
        <div>
          <label htmlFor={levelId} className="field-label">
            Experience <span className="font-normal text-secondary">(optional)</span>
          </label>
          <select
            id={levelId}
            className="input-field"
            value={level}
            onChange={(e) => setLevel(e.target.value)}
          >
            <option value="">Any level</option>
            {EXPERIENCE_LEVELS.map((l) => (
              <option key={l.value} value={l.value}>
                {l.label}
              </option>
            ))}
          </select>
        </div>
      </div>

      <CvUploadZone state={cv} onFile={(f) => void onFile(f)} optionalNote="you can add it later" />

      <div className="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
        <Button
          type="submit"
          size="lg"
          loading={busy}
          disabled={uploading}
          data-testid="profile-continue"
        >
          {uploading ? 'Uploading your CV…' : 'Continue'}
        </Button>
        {onPreferChat && (
          <button type="button" className="link text-sm" onClick={onPreferChat}>
            Prefer to answer in a chat?
          </button>
        )}
      </div>
    </form>
  );
}
