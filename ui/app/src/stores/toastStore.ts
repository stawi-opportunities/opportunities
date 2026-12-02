import { create } from 'zustand';

export type ToastVariant = 'success' | 'error' | 'info' | 'warning';

export interface ToastAction {
  label: string;
  onAction: () => void;
}

export interface ToastOptions {
  /** One button in the toast (e.g. Undo); pressing it closes the toast. */
  action?: ToastAction;
  /** How long the toast stays (ms); default 4 s, 8 s with an action. */
  durationMs?: number;
}

export interface Toast {
  id: string;
  message: string;
  variant: ToastVariant;
  action?: ToastAction;
  durationMs?: number;
}

interface ToastState {
  toasts: Toast[];
  push: (message: string, variant?: ToastVariant, opts?: ToastOptions) => string;
  dismiss: (id: string) => void;
}

export const useToastStore = create<ToastState>((set) => ({
  toasts: [],
  push: (message, variant = 'info', opts = {}) => {
    const id = crypto.randomUUID();
    set((s) => ({
      toasts: [
        ...s.toasts,
        { id, message, variant, action: opts.action, durationMs: opts.durationMs },
      ],
    }));
    return id;
  },
  dismiss: (id) => set((s) => ({ toasts: s.toasts.filter((t) => t.id !== id) })),
}));
