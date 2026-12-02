import {
  createContext,
  useCallback,
  useContext,
  useRef,
  useState,
  type ReactNode,
} from "react";

type ToastType = "success" | "error" | "info" | "warning";

interface ToastItem {
  id: number;
  message: string;
  type: ToastType;
  leaving?: boolean;
}

interface ToastContextValue {
  toast: (
    message: string,
    opts?: { type?: ToastType; duration?: number },
  ) => void;
}

const ToastContext = createContext<ToastContextValue | null>(null);

let nextId = 1;
const MAX_VISIBLE = 5;

const typeClass: Record<ToastType, string> = {
  success: "bg-success-soft text-success-ink",
  error: "bg-danger-soft text-danger-ink",
  info: "bg-info-soft text-info-ink",
  warning: "bg-warning-soft text-warning-ink",
};

export function ToastProvider({ children }: { children: ReactNode }) {
  const [items, setItems] = useState<ToastItem[]>([]);
  const timersRef = useRef<Map<number, ReturnType<typeof setTimeout>>>(
    new Map(),
  );

  const remove = useCallback((id: number) => {
    setItems((prev) =>
      prev.map((t) => (t.id === id ? { ...t, leaving: true } : t)),
    );
    const existing = timersRef.current.get(id);
    if (existing) clearTimeout(existing);
    const timer = setTimeout(() => {
      setItems((prev) => prev.filter((t) => t.id !== id));
      timersRef.current.delete(id);
    }, 200);
    timersRef.current.set(id, timer);
  }, []);

  const toast = useCallback(
    (message: string, opts?: { type?: ToastType; duration?: number }) => {
      const id = nextId++;
      const type = opts?.type ?? "info";
      const duration = opts?.duration ?? 4000;
      setItems((prev) => {
        const next = [...prev, { id, message, type }];
        return next.length > MAX_VISIBLE
          ? next.slice(next.length - MAX_VISIBLE)
          : next;
      });
      const timer = setTimeout(() => remove(id), duration);
      timersRef.current.set(id, timer);
    },
    [remove],
  );

  return (
    <ToastContext.Provider value={{ toast }}>
      {children}
      <div
        aria-live="polite"
        aria-relevant="additions"
        className="fixed bottom-3 right-3 z-[2000] flex max-w-sm flex-col gap-2 sm:bottom-auto sm:top-3"
      >
        {items.map((item) => (
          <div
            key={item.id}
            role={item.type === "error" ? "alert" : "status"}
            className={`flex items-center gap-3 rounded-lg px-4 py-3 text-sm font-medium shadow-pop ${typeClass[item.type]}`}
            style={{
              animation: item.leaving ? "toast-out 0.2s ease-in forwards" : "toast-in 0.2s ease-out",
            }}
          >
            <span className="flex-1">{item.message}</span>
            <button
              type="button"
              aria-label="Dismiss"
              className="-m-1 grid h-8 w-8 place-items-center rounded-full hover:bg-black/5"
              onClick={() => remove(item.id)}
            >
              <span aria-hidden="true">×</span>
            </button>
          </div>
        ))}
      </div>
    </ToastContext.Provider>
  );
}

export function useToast(): ToastContextValue {
  const ctx = useContext(ToastContext);
  if (!ctx) throw new Error("useToast must be used within <ToastProvider>");
  return ctx;
}
