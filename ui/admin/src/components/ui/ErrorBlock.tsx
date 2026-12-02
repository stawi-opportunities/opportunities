import { useState } from "react";

interface ErrorBlockProps {
  message: string;
  detail?: string;
  onRetry?: () => void;
}

export function ErrorBlock({ message, detail, onRetry }: ErrorBlockProps) {
  const [expanded, setExpanded] = useState(false);

  return (
    <div role="alert" className="rounded-lg bg-danger-soft px-4 py-3 text-sm text-danger-ink">
      <div className="flex flex-wrap items-center gap-2">
        <span className="flex-1 font-semibold">{message}</span>
        {onRetry && (
          <button type="button" onClick={onRetry} className="btn-secondary btn-sm !min-h-[36px]">
            Retry
          </button>
        )}
        {detail && (
          <button
            type="button"
            aria-expanded={expanded}
            onClick={() => setExpanded(!expanded)}
            className="min-h-[36px] font-semibold underline underline-offset-2"
          >
            {expanded ? "Hide details" : "Details"}
          </button>
        )}
      </div>
      {expanded && detail && (
        <pre className="mt-2 overflow-x-auto whitespace-pre-wrap rounded bg-surface p-2 text-xs text-main">
          {detail}
        </pre>
      )}
    </div>
  );
}
