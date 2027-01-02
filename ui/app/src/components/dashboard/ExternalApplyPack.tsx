import { useState } from 'react';
import { prepareExternalApplyPack, type ExternalApplyPack as Pack } from '@/api/applications';
import { Button } from '@/components/ui/Button';
import { useToast } from '@/hooks/useToast';

function sourceLabel(source: string): string {
  return source.replace(/_/g, ' ');
}

async function copyText(text: string): Promise<boolean> {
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

/**
 * Explicit candidate action for external jobs: prepare a grounded pack from
 * stored profile/CV and job details, copy or download it, and finish the
 * application on the employer's site. Nothing is submitted here.
 */
export function ExternalApplyPack({ applicationId }: { applicationId: string }) {
  const { push: toast } = useToast();
  const [pack, setPack] = useState<Pack | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');

  async function prepare() {
    setBusy(true);
    setError('');
    try {
      const prepared = await prepareExternalApplyPack(applicationId);
      setPack(prepared);
    } catch {
      setError('Could not prepare your application pack. Try again.');
    } finally {
      setBusy(false);
    }
  }

  async function copy() {
    if (!pack) return;
    const ok = await copyText(pack.text);
    toast(
      ok
        ? 'Application pack copied.'
        : 'Could not copy automatically — select the text and copy it.',
      ok ? 'success' : 'error'
    );
  }

  function download() {
    if (!pack || typeof document === 'undefined') return;
    const blob = new Blob([pack.text], { type: 'text/plain;charset=utf-8' });
    const url = URL.createObjectURL(blob);
    const a = document.createElement('a');
    a.href = url;
    a.download = 'application-pack.txt';
    a.click();
    URL.revokeObjectURL(url);
  }

  return (
    <section
      className="mt-4 rounded-md border border-muted bg-surface p-3"
      data-testid="external-apply-pack"
      aria-label="External application pack"
    >
      <h4 className="text-sm font-semibold text-main">Application pack</h4>
      <p className="mt-1 text-xs text-secondary">
        Prepare a checklist and copyable pack from your stored profile/CV and this job&apos;s
        details. Stawi CV does not submit external applications; you finish and send it yourself on
        the employer&apos;s site.
      </p>
      {!pack && (
        <Button
          type="button"
          variant="secondary"
          size="sm"
          className="mt-2"
          loading={busy}
          onClick={() => void prepare()}
          data-testid="prepare-apply-pack"
        >
          Prepare application pack
        </Button>
      )}
      {error && (
        <p className="field-error mt-2" role="alert" data-testid="apply-pack-error">
          {error}
        </p>
      )}
      {pack && (
        <div className="mt-3 space-y-3 text-xs" data-testid="apply-pack-result">
          <p className="text-secondary" data-testid="apply-pack-notice">
            {pack.notice}
          </p>
          {pack.deadline && (
            <p className="text-secondary" data-testid="apply-pack-deadline">
              Deadline: {new Date(pack.deadline).toLocaleString('en-GB')}
            </p>
          )}
          <div>
            <h5 className="font-semibold text-main">Facts used</h5>
            {pack.facts.length ? (
              <ul className="mt-1 space-y-1 text-secondary" data-testid="apply-pack-facts">
                {pack.facts.map((fact) => (
                  <li key={`${fact.label}-${fact.value}`}>
                    <span className="font-medium text-main">{fact.label}:</span> {fact.value}{' '}
                    <span className="rounded bg-surface-muted px-1 py-0.5 text-[10px] uppercase tracking-wide">
                      {sourceLabel(fact.source)}
                    </span>
                  </li>
                ))}
              </ul>
            ) : (
              <p className="mt-1 text-secondary">No stored facts yet — add them before applying.</p>
            )}
          </div>
          <div>
            <h5 className="font-semibold text-main">Checklist</h5>
            <ul
              className="mt-1 list-disc space-y-1 pl-5 text-secondary"
              data-testid="apply-pack-checklist"
            >
              {pack.checklist.map((item) => (
                <li key={item}>{item}</li>
              ))}
            </ul>
          </div>
          {pack.missing.length > 0 && (
            <div data-testid="apply-pack-missing">
              <h5 className="font-semibold text-main">Not in your record yet</h5>
              <ul className="mt-1 list-disc space-y-1 pl-5 text-secondary">
                {pack.missing.map((item) => (
                  <li key={item}>{item}</li>
                ))}
              </ul>
            </div>
          )}
          {pack.warnings.map((warning) => (
            <p key={warning} className="text-secondary" data-testid="apply-pack-warning">
              {warning}
            </p>
          ))}
          <label className="field-label" htmlFor={`apply-pack-text-${applicationId}`}>
            Copyable pack
          </label>
          <textarea
            id={`apply-pack-text-${applicationId}`}
            className="input min-h-[140px]"
            readOnly
            value={pack.text}
            data-testid="apply-pack-text"
          />
          <div className="flex flex-wrap gap-3">
            <Button
              type="button"
              variant="secondary"
              size="sm"
              onClick={() => void copy()}
              data-testid="copy-apply-pack"
            >
              Copy pack
            </Button>
            <Button
              type="button"
              variant="secondary"
              size="sm"
              onClick={download}
              data-testid="download-apply-pack"
            >
              Download .txt
            </Button>
            <Button
              type="button"
              variant="ghost"
              size="sm"
              loading={busy}
              onClick={() => void prepare()}
              data-testid="refresh-apply-pack"
            >
              Refresh pack
            </Button>
          </div>
        </div>
      )}
    </section>
  );
}
