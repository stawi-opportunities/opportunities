import { useId, useRef, useState } from 'react';
import { Spinner } from '@/components/ui/Spinner';

const ALLOWED_EXTS = /\.(pdf|docx?|rtf|txt)$/i;
const MAX_SIZE = 10 * 1024 * 1024;

export type CvUploadState =
  | { kind: 'idle' }
  | { kind: 'uploading'; name: string }
  | { kind: 'done'; name: string }
  | { kind: 'error'; message: string };

/** Validates a CV file before upload. Returns an error message or null. */
export function validateCvFile(f: { name: string; size: number }): string | null {
  if (!ALLOWED_EXTS.test(f.name)) return 'Use a PDF, Word (.doc, .docx), RTF or text file.';
  if (f.size > MAX_SIZE) return 'That file is over 10 MB. Try a smaller copy.';
  if (f.size === 0) return 'That file is empty.';
  return null;
}

/**
 * CV picker that uploads as soon as a file is chosen, with real progress and
 * error states. A labelled file input does the work, so it is keyboard and
 * screen-reader friendly; the drop area is an enhancement.
 */
export function CvUploadZone({
  state,
  onFile,
  optionalNote,
}: {
  state: CvUploadState;
  onFile: (file: File) => void;
  optionalNote?: string;
}) {
  const id = useId();
  const inputRef = useRef<HTMLInputElement | null>(null);
  const [dragging, setDragging] = useState(false);
  const busy = state.kind === 'uploading';

  return (
    <div>
      <label htmlFor={id} className="field-label">
        Your CV{' '}
        {optionalNote && <span className="font-normal text-secondary">({optionalNote})</span>}
      </label>
      <div
        onDragOver={(e) => {
          e.preventDefault();
          setDragging(true);
        }}
        onDragLeave={() => setDragging(false)}
        onDrop={(e) => {
          e.preventDefault();
          setDragging(false);
          const f = e.dataTransfer.files?.[0];
          if (f && !busy) onFile(f);
        }}
        className={`flex flex-col items-start gap-3 rounded-xl border-[1.5px] border-dashed p-4 sm:flex-row sm:items-center sm:justify-between ${
          dragging
            ? 'border-brand bg-brand-soft'
            : state.kind === 'error'
              ? 'border-danger bg-danger-soft'
              : state.kind === 'done'
                ? 'border-brand bg-brand-soft'
                : 'border-muted-strong bg-surface-muted'
        }`}
      >
        <div className="min-w-0 text-sm" aria-live="polite">
          {state.kind === 'idle' && (
            <p className="text-main">
              PDF or Word, up to 10 MB. We read your skills so matches fit.
            </p>
          )}
          {state.kind === 'uploading' && (
            <p className="flex items-center gap-2 font-semibold text-main">
              <Spinner size={16} /> Reading {state.name}…
            </p>
          )}
          {state.kind === 'done' && (
            <p className="font-semibold text-brand-ink">✓ {state.name} added</p>
          )}
          {state.kind === 'error' && (
            <p className="font-semibold text-danger-ink" role="alert">
              {state.message}
            </p>
          )}
        </div>
        <button
          type="button"
          className="btn-secondary btn-sm shrink-0"
          disabled={busy}
          onClick={() => inputRef.current?.click()}
        >
          {state.kind === 'done'
            ? 'Replace file'
            : state.kind === 'error'
              ? 'Try another file'
              : 'Choose file'}
        </button>
      </div>
      <input
        ref={inputRef}
        id={id}
        type="file"
        accept=".pdf,.doc,.docx,.rtf,.txt"
        className="sr-only"
        disabled={busy}
        onChange={(e) => {
          const f = e.target.files?.[0];
          e.target.value = '';
          if (f) onFile(f);
        }}
      />
    </div>
  );
}
