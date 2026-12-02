/** "Step 1 of 2" with a bar. Plain text for screen readers; the bar is decoration. */
export function StepProgress({
  step,
  total,
  label,
}: {
  step: number;
  total: number;
  label: string;
}) {
  const pct = Math.round((step / total) * 100);
  return (
    <div>
      <p className="text-sm font-semibold text-brand-ink">
        Step {step} of {total}: {label}
      </p>
      <div className="mt-2 h-1.5 overflow-hidden rounded-full bg-surface-muted" aria-hidden="true">
        <div
          className="h-full rounded-full bg-brand transition-[width]"
          style={{ width: `${pct}%` }}
        />
      </div>
    </div>
  );
}
