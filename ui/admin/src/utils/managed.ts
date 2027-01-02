/** Formats an SLA age in seconds for the Managed workbench. */
export function formatSlaAge(seconds: number): string {
  const s = Math.max(0, Math.floor(seconds));
  if (s < 60) return `${s}s`;
  const minutes = Math.floor(s / 60);
  if (minutes < 60) return `${minutes}m`;
  const hours = Math.floor(minutes / 60);
  if (hours < 24) {
    const rem = minutes % 60;
    return rem ? `${hours}h ${rem}m` : `${hours}h`;
  }
  const days = Math.floor(hours / 24);
  const rem = hours % 24;
  return rem ? `${days}d ${rem}h` : `${days}d`;
}

/** Human label for a Managed subscriber's plan state. */
export function planStatusLabel(status: string): string {
  switch (status) {
    case "paid":
      return "Active (paid)";
    case "trial":
      return "Trial";
    case "active":
      return "Active";
    default:
      return status.replace(/_/g, " ");
  }
}

/** Human label for an application stage/outcome. */
export function outcomeLabel(value: string): string {
  switch (value) {
    case "applied":
      return "Applied";
    case "in_review":
      return "In review";
    case "interview":
      return "Interview";
    case "offer":
      return "Offer";
    case "hired":
      return "Hired";
    case "not_selected":
      return "Not selected";
    case "withdrawn":
      return "Withdrawn";
    default:
      return value.replace(/_/g, " ");
  }
}
