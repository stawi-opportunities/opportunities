import { useEffect, useId, useState, type ReactNode } from "react";
import { ConfirmDialog } from "@/components/ui";

interface ReasonDialogProps {
  open: boolean;
  title: string;
  message: string;
  confirmLabel: string;
  variant?: "danger" | "primary";
  busy?: boolean;
  /** Extra detail above the reason field. */
  children?: ReactNode;
  onConfirm: (reason: string) => void;
  onCancel: () => void;
}

/**
 * A confirmation for a dangerous action, with an optional reason that is
 * stored in the audit log next to the change.
 */
export function ReasonDialog({ open, title, message, confirmLabel, variant = "danger", busy, children, onConfirm, onCancel }: ReasonDialogProps) {
  const [reason, setReason] = useState("");
  const id = useId();
  useEffect(() => {
    if (open) setReason("");
  }, [open]);
  return (
    <ConfirmDialog
      open={open}
      title={title}
      message={message}
      confirmLabel={confirmLabel}
      variant={variant}
      busy={busy}
      onConfirm={() => onConfirm(reason.trim())}
      onCancel={onCancel}
    >
      {children}
      <label htmlFor={id} className="field-label">
        Reason <span className="font-normal text-secondary">(optional, kept in the audit log)</span>
      </label>
      <input
        id={id}
        className="input-field"
        value={reason}
        maxLength={500}
        onChange={(e) => setReason(e.target.value)}
        onKeyDown={(e) => {
          if (e.key === "Enter" && !busy) {
            e.preventDefault();
            onConfirm(reason.trim());
          }
        }}
      />
    </ConfirmDialog>
  );
}
