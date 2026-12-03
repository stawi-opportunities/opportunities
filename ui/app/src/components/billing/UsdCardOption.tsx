/**
 * "Pay by card in USD instead (US$10)": the secondary way to pay where the
 * local price takes no card (Kenya, Ghana, Uganda pay by mobile money).
 * `usd` is the USD price text; nothing renders without one. The caller
 * starts the same checkout with currency "USD".
 */
export function UsdCardOption({
  usd,
  onClick,
  disabled,
  className = '',
}: {
  usd: string;
  onClick: () => void;
  disabled?: boolean;
  className?: string;
}) {
  if (!usd) return null;
  return (
    <button
      type="button"
      className={`link text-sm disabled:cursor-not-allowed disabled:opacity-60 ${className}`}
      onClick={onClick}
      disabled={disabled}
      data-testid="pay-usd-card"
    >
      Pay by card in USD instead ({usd})
    </button>
  );
}
