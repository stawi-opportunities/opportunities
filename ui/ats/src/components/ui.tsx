import { createContext, useCallback, useContext, useRef, useState, type ReactNode } from "react";

/* ── Toasts: one live region, success and error ─────────────────── */
type Toast = { id: number; text: string; kind: "ok" | "error" };
const ToastCtx = createContext<(text: string, kind?: Toast["kind"]) => void>(() => {});

export function ToastProvider({ children }: { children: ReactNode }) {
  const [items, setItems] = useState<Toast[]>([]);
  const next = useRef(1);
  const push = useCallback((text: string, kind: Toast["kind"] = "ok") => {
    const id = next.current++;
    setItems((xs) => [...xs.slice(-2), { id, text, kind }]);
    window.setTimeout(() => setItems((xs) => xs.filter((x) => x.id !== id)), 6000);
  }, []);
  return (
    <ToastCtx.Provider value={push}>
      {children}
      <div
        role="status"
        aria-live="polite"
        className="pointer-events-none fixed inset-x-3 bottom-24 z-[60] flex flex-col items-center gap-2 lg:bottom-6"
      >
        {items.map((t) => (
          <p
            key={t.id}
            className={`pointer-events-auto rounded-full px-5 py-3 text-sm font-semibold shadow-pop ${
              t.kind === "error" ? "bg-danger-soft text-danger-ink" : "bg-inverse text-inverse-on"
            }`}
          >
            {t.text}
          </p>
        ))}
      </div>
    </ToastCtx.Provider>
  );
}

export const useToast = () => useContext(ToastCtx);

/* ── States ─────────────────────────────────────────────────────── */
export function EmptyState({ title, children, action }: { title: string; children?: ReactNode; action?: ReactNode }) {
  return (
    <div className="well flex flex-col items-start gap-2">
      <h3 className="text-lg">{title}</h3>
      {children && <div className="text-secondary">{children}</div>}
      {action && <div className="mt-2 flex flex-wrap gap-2">{action}</div>}
    </div>
  );
}

export function ErrorState({ message, onRetry }: { message: string; onRetry?: () => void }) {
  return (
    <div role="alert" className="flex flex-wrap items-center justify-between gap-3 rounded-xl bg-danger-soft px-5 py-4 text-danger-ink">
      <p className="font-semibold">{message}</p>
      {onRetry && (
        <button type="button" className="btn-secondary btn-sm" onClick={onRetry}>
          Try again
        </button>
      )}
    </div>
  );
}

export function SkeletonList({ rows = 3, label = "Loading" }: { rows?: number; label?: string }) {
  return (
    <ul className="flex flex-col gap-3" aria-busy="true" aria-label={label}>
      {Array.from({ length: rows }, (_, i) => (
        <li key={i} className="flex flex-col gap-2.5 rounded-xl border border-muted bg-surface p-5" aria-hidden="true">
          <span className="skeleton h-4 w-1/2" />
          <span className="skeleton h-3.5 w-1/3" />
        </li>
      ))}
    </ul>
  );
}

export function PageHeader({ title, intro, action }: { title: string; intro?: ReactNode; action?: ReactNode }) {
  return (
    <div className="mb-6 flex flex-wrap items-end justify-between gap-4">
      <div>
        <h1 className="text-3xl">{title}</h1>
        {intro && <p className="mt-2 max-w-2xl text-secondary">{intro}</p>}
      </div>
      {action}
    </div>
  );
}
