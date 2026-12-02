type BadgeVariant = "success" | "warning" | "error" | "info" | "neutral";

interface StatusBadgeProps {
  variant: BadgeVariant;
  label: string;
  dot?: boolean;
  size?: "sm" | "md";
}

const variantClass: Record<BadgeVariant, string> = {
  success: "bg-success-soft text-success-ink",
  warning: "bg-warning-soft text-warning-ink",
  error: "bg-danger-soft text-danger-ink",
  info: "bg-info-soft text-info-ink",
  neutral: "bg-surface-muted text-secondary",
};

/** Status label. Colour is never the only signal: the label says it. */
export function StatusBadge({ variant, label, dot = true, size = "md" }: StatusBadgeProps) {
  return (
    <span
      className={`inline-flex items-center gap-1.5 whitespace-nowrap rounded-full px-2.5 py-0.5 font-semibold ${
        size === "sm" ? "text-xs" : "text-sm"
      } ${variantClass[variant]}`}
    >
      {dot && <span aria-hidden="true" className="h-1.5 w-1.5 shrink-0 rounded-full bg-current" />}
      {label}
    </span>
  );
}
